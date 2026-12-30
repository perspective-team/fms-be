package breakdown

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Sources the API writes (the table also allows telematics and backfill).
const (
	SourceTablet     = "tablet"
	SourceDispatcher = "dispatcher"
)

const (
	// redisTimeout bounds one Redis call (the old code had none: a stuck Redis held the request).
	redisTimeout = 5 * time.Second
	// maxNoteLen is `note: z.string().max(500)` of the breakdown_reported event (S:events.ts); zod counts code points.
	maxNoteLen = 500
	// statusBreakdown is the unit status the status_set event confirms.
	statusBreakdown = "breakdown"
	// opsTypeBreakdownReported and opsTypeStatusSet are the evt:ops discriminators.
	opsTypeBreakdownReported = "breakdown_reported"
	opsTypeBreakdownUpdated  = "breakdown_updated"
	opsTypeStatusSet         = "status_set"
	// simCmdBreakdown is the cmd:sim discriminator that stops the unit.
	simCmdBreakdown = "breakdown"
	// sameReport: a waiting report of the same operator and category this close to the open breakdown is that breakdown,
	// sent again because its answer got lost.
	sameReport = 2 * time.Minute
)

// CreateInput is CreateBreakdownInput (M:breakdowns/breakdowns.schema.ts:6). The caller has checked the unit id and the
// category code pattern and trimmed the note; a nil Note is "no note".
type CreateInput struct {
	UnitID       string
	CategoryCode string
	Note         *string
	// QueuedAt is when the operator reported, for a tablet report that waited for the network. nil: now.
	// shortcut: position and HM are still those of the moment it arrives, take them from the telemetry track if they must be exact.
	QueuedAt *time.Time
}

// EnsureInput is `CreateBreakdownInput & { note: string }`.
type EnsureInput struct {
	UnitID       string
	CategoryCode string
	Note         string
}

// BreakdownDTO is BreakdownDto (M:breakdowns/breakdowns.repository.ts:4). Field order is the order of the keys of the old
// object: the SELECT columns in order (toDto spreads the row, then overwrites the dates in place), with mttrMin, which
// toDto adds, last.
type BreakdownDTO struct {
	ID                   int64        `json:"id"`
	UnitID               string       `json:"unitId"`
	UnitModel            string       `json:"unitModel"`
	OperatorID           *string      `json:"operatorId"`
	OperatorName         *string      `json:"operatorName"`
	CategoryCode         string       `json:"categoryCode"`
	CategoryName         string       `json:"categoryName"`
	CategoryIcon         *string      `json:"categoryIcon"`
	Description          *string      `json:"description"`
	Source               string       `json:"source"`
	Status               string       `json:"status"`
	LocationLabel        *string      `json:"locationLabel"`
	Lon                  *jsjson.Num  `json:"lon"`
	Lat                  *jsjson.Num  `json:"lat"`
	ReportedAt           jsjson.Time  `json:"reportedAt"`
	AcknowledgedAt       *jsjson.Time `json:"acknowledgedAt"`
	MechanicDispatchedAt *jsjson.Time `json:"mechanicDispatchedAt"`
	MechanicArrivedAt    *jsjson.Time `json:"mechanicArrivedAt"`
	ResolvedAt           *jsjson.Time `json:"resolvedAt"`
	AssignedTo           *string      `json:"assignedTo"`
	UnitClass            string       `json:"unitClass"`
	HMAtReport           *jsjson.Num  `json:"hmAtReport"`
	HMAtResolve          *jsjson.Num  `json:"hmAtResolve"`
	EngineSeconds        *int32       `json:"engineSeconds"`
	HMSource             string       `json:"hmSource"`
	ReadyEtaAt           *jsjson.Time `json:"readyEtaAt"`
	ReadyEtaByName       *string      `json:"readyEtaByName"`
	ReplacementUnitID    *string      `json:"replacementUnitId"`
	ReturnFleetID        *string      `json:"returnFleetId"`
	// MttrMin is [lower, upper - 1] of the category's range, null without one.
	MttrMin *[2]int32 `json:"mttrMin"`
}

// simBreakdown is the cmd:sim command that stops a unit (simCommandSchema `breakdown`, S:events.ts:133).
type simBreakdown struct {
	Cmd          string `json:"cmd"`
	UnitID       string `json:"unitId"`
	CategoryCode string `json:"categoryCode"`
}

// EndSessionsFunc is tablet.Service.EndSessionsAfterRepair: it closes the unit's tablet sessions `repaired`. The tablet
// package imports this one, so the resolve path of Update gets it injected (the old code imported it dynamically for
// the same circular import).
type EndSessionsFunc func(ctx context.Context, unitID string, at time.Time, actor string) (bool, error)

// Option configures a Service.
type Option func(*Service)

// WithEndSessions injects the tablet's EndSessionsAfterRepair. Without it a resolve through Update fails.
func WithEndSessions(fn EndSessionsFunc) Option { return func(s *Service) { s.endSessions = fn } }

// Service is the breakdown part of the API: the tablet's report, the P2H breakdown and the control room board (list,
// create, update, suggestion).
type Service struct {
	pool        *pgxpool.Pool
	rdb         redis.Cmdable
	alerts      *alert.APIService
	endSessions EndSessionsFunc
}

// NewService returns a Service on the pool and Redis.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, opts ...Option) *Service {
	s := &Service{pool: pool, rdb: rdb, alerts: alert.NewAPIService(pool)}
	for _, o := range opts {
		o(s)
	}
	return s
}

// position is the part of UnitLive that a breakdown copies (livePosition, breakdowns.service.ts:31).
type position struct {
	Lon *float64 `json:"lon"`
	Lat *float64 `json:"lat"`
	Loc *string  `json:"loc"`
	HM  *float64 `json:"hm"`
}

// livePosition reads live:unit:<id>; nil when the worker has not written one.
func (s *Service) livePosition(ctx context.Context, unitID string) (*position, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	raw, err := s.rdb.Get(ctx, realtime.KeyLiveUnit(unitID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("breakdown: live %s: %w", unitID, err)
	}
	var p position
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("breakdown: live %s: %w", unitID, err)
	}
	return &p, nil
}

// OpenForUnit is openBreakdownForUnit: the id of the unit's open breakdown, nil when there is none.
func (s *Service) OpenForUnit(ctx context.Context, unitID string) (*int64, error) {
	return LatestOpenID(ctx, s.pool, unitID)
}

// Get is getBreakdown(id), ErrNotFound when there is no such breakdown.
func (s *Service) Get(ctx context.Context, id int64) (BreakdownDTO, error) {
	return get(ctx, s.pool, id)
}

// Create reports a breakdown for a unit (create, breakdowns.service.ts:44). source is SourceTablet or SourceDispatcher;
// an empty operatorID stores no operator. Order, like the old code: category check, open check, live position, insert,
// evt:ops breakdown_reported, cmd:sim breakdown, then the DTO read back. The worker creates the alert and sets the status.
func (s *Service) Create(ctx context.Context, in CreateInput, actor, source, operatorID string) (BreakdownDTO, error) {
	known, err := categoryExists(ctx, s.pool, in.CategoryCode)
	if err != nil {
		return BreakdownDTO{}, err
	}
	if !known {
		return BreakdownDTO{}, apperr.BadRequest(i18n.Tr(ctx, "Kategori breakdown tidak dikenal."))
	}
	open, err := LatestOpenID(ctx, s.pool, in.UnitID)
	if err != nil {
		return BreakdownDTO{}, err
	}
	if open != nil {
		return s.reportAgain(ctx, *open, in, actor, operatorID)
	}
	pos, err := s.livePosition(ctx, in.UnitID)
	if err != nil {
		return BreakdownDTO{}, err
	}
	at := siteclock.Now(ctx, s.rdb)
	if in.QueuedAt != nil {
		at = *in.QueuedAt
	}
	b := New{UnitID: in.UnitID, CategoryCode: in.CategoryCode, Description: in.Note, Source: source, ReportedAt: at}
	if operatorID != "" {
		b.OperatorID = &operatorID
	}
	if pos != nil {
		b.LocationLabel, b.Lon, b.Lat, b.HM = pos.Loc, pos.Lon, pos.Lat, pos.HM
	}
	id, err := Insert(ctx, s.pool, b)
	if err != nil {
		return BreakdownDTO{}, err
	}
	if id == nil { // another report for this unit came in between the check and the insert
		return BreakdownDTO{}, stillOpen(ctx, in.UnitID)
	}
	if err := checkNote(ctx, in.Note); err != nil {
		return BreakdownDTO{}, err
	}
	if err := s.announce(ctx, *id, at, in, actor, pos); err != nil {
		return BreakdownDTO{}, err
	}
	return get(ctx, s.pool, *id)
}

// announce tells the worker, which makes the alert and sets the unit status, and the simulator, which stops the unit.
func (s *Service) announce(ctx context.Context, id int64, at time.Time, in CreateInput, actor string, pos *position) error {
	ev := realtime.OpsBreakdownReported{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsTypeBreakdownReported},
		UnitID:  in.UnitID, BreakdownID: &id, CategoryCode: in.CategoryCode, Note: in.Note,
	}
	if pos != nil {
		ev.Lon, ev.Lat = pos.Lon, pos.Lat
	}
	return s.publish(ctx, ev, in.UnitID, in.CategoryCode)
}

// reportAgain is a report for a unit whose breakdown is still open: refused, unless it is the report that opened it, sent
// again from the tablet queue. The row is there then, but its event may never have left: it goes out once more (the
// worker drops a double).
func (s *Service) reportAgain(ctx context.Context, openID int64, in CreateInput, actor, operatorID string) (BreakdownDTO, error) {
	if in.QueuedAt == nil {
		return BreakdownDTO{}, stillOpen(ctx, in.UnitID)
	}
	open, err := get(ctx, s.pool, openID)
	if errors.Is(err, ErrNotFound) {
		return BreakdownDTO{}, stillOpen(ctx, in.UnitID)
	}
	if err != nil {
		return BreakdownDTO{}, err
	}
	reported := time.Time(open.ReportedAt)
	if open.OperatorID == nil || *open.OperatorID != operatorID || open.CategoryCode != in.CategoryCode ||
		reported.Sub(*in.QueuedAt).Abs() >= sameReport {
		return BreakdownDTO{}, stillOpen(ctx, in.UnitID)
	}
	pos := &position{Lon: (*float64)(open.Lon), Lat: (*float64)(open.Lat)}
	return open, s.announce(ctx, open.ID, reported, in, actor, pos)
}

// EnsureForUnit makes sure the unit is in breakdown with the note (ensureForUnit, breakdowns.service.ts:94): none open
// creates one like Create; an open one gets the note appended and its status confirmed to the worker and simulator
// (the unit status can have been overwritten, for example when the simulator restores an old state). It returns the id.
func (s *Service) EnsureForUnit(ctx context.Context, in EnsureInput, actor, source, operatorID string) (int64, error) {
	open, err := s.OpenForUnit(ctx, in.UnitID)
	if err != nil {
		return 0, err
	}
	if open == nil {
		dto, err := s.Create(ctx, CreateInput{UnitID: in.UnitID, CategoryCode: in.CategoryCode, Note: &in.Note}, actor, source, operatorID)
		return dto.ID, err
	}
	if err := appendDescription(ctx, s.pool, *open, in.Note); err != nil {
		return 0, err
	}
	statusSource := SourceTablet
	if source == SourceDispatcher {
		statusSource = SourceDispatcher
	}
	ev := realtime.OpsStatusSet{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, s.rdb)), Actor: actor, Type: opsTypeStatusSet},
		UnitID:  in.UnitID, Status: statusBreakdown, Source: statusSource,
	}
	if err := s.publish(ctx, ev, in.UnitID, in.CategoryCode); err != nil {
		return 0, err
	}
	return *open, nil
}

// publish sends the ops event, then the simulator command that stops the unit.
func (s *Service) publish(ctx context.Context, ev any, unitID, categoryCode string) error {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := realtime.PublishOps(ctx, s.rdb, ev); err != nil {
		return fmt.Errorf("breakdown: evt:ops: %w", err)
	}
	if err := realtime.PublishSim(ctx, s.rdb, simBreakdown{Cmd: simCmdBreakdown, UnitID: unitID, CategoryCode: categoryCode}); err != nil {
		return fmt.Errorf("breakdown: cmd:sim: %w", err)
	}
	return nil
}

func stillOpen(ctx context.Context, unitID string) *apperr.Error {
	return apperr.Conflict(i18n.Tr(ctx, "{0} masih punya breakdown yang belum selesai. Perbarui laporan yang ada.", unitID))
}

// checkNote rejects what the evt:ops schema would: the old publishOps ran opsEventSchema.parse, whose ZodError the
// error handler turned into this 400 VALIDATION (after the row was saved; the P2H note is cut at 1000 characters).
func checkNote(ctx context.Context, note *string) error {
	if note == nil || utf8.RuneCountInString(*note) <= maxNoteLen {
		return nil
	}
	return apperr.New(apperr.CodeValidation, i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", " (note)",
		i18n.Tr(ctx, "Terlalu besar: diharapkan string memiliki <=500 karakter")), nil)
}
