package breakdown

// The control room side of breakdowns: board, update and suggestion (M:breakdowns/breakdowns.service.ts). Create, Get and
// OpenForUnit are in api_service.go.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Update actions (updateBreakdownSchema, M:breakdowns/breakdowns.schema.ts:15).
const (
	ActionAcknowledge  = "acknowledge"
	ActionDispatch     = "dispatch"
	ActionStartRepair  = "start_repair"
	ActionResolve      = "resolve"
	ActionSetETA       = "set_eta"
	ActionSetCategory  = "set_category"
	ActionSetHM        = "set_hm"
	statusReported     = "reported"
	statusAcknowledged = "acknowledged"
	statusDispatched   = "mechanic_dispatched"
	statusInRepair     = "in_repair"
	statusResolved     = "resolved"
)

const (
	// boardWindow is how long a resolved breakdown stays on the board (`now - 24 h`).
	boardWindow = 24 * time.Hour
	// maxETA is ETA_MAX_MS: the ready estimate is at most 7 days away.
	maxETA = 7 * 24 * time.Hour
	// suggestionAssignee is the one light vehicle the old suggestion always names.
	suggestionAssignee = "LV-02"
	// Meters per degree of longitude and latitude of mechanicSuggestion.
	metersPerLonDeg = 111_320
	metersPerLatDeg = 110_574
	// Simulator commands and UI event names.
	simGoTo           = "go_to"
	simRepair         = "repair"
	workshopNode      = "WS"
	onArriveStandby   = "standby"
	uiBreakdownUpdate = "breakdown_updated"
	uiAlertUpdate     = "alert_updated"
	kindETA           = "eta"
	kindCategory      = "category"
	kindHM            = "hm"
	hmSourceManual    = "manual"
	alertActionAck    = "acknowledged"
	alertActionAssign = "assigned"
)

// stageOrder is STAGE_ORDER: a stage can only move forward.
var stageOrder = []string{statusReported, statusAcknowledged, statusDispatched, statusInRepair, statusResolved}

// lightVehicleRe is /^LV-\d{2}$/: an assignee that is a light vehicle the simulator can send.
var lightVehicleRe = regexp.MustCompile(`^LV-\d{2}$`)

// ListFilter is the argument of listBoard.
type ListFilter struct {
	// Since keeps breakdowns resolved at or after it; the open ones are always listed.
	Since time.Time
}

// List is listBoard(since): the open breakdowns and those resolved since f.Since, newest report first, at most 200.
func (s *Service) List(ctx context.Context, f ListFilter) ([]BreakdownDTO, error) {
	return listBoard(ctx, s.pool, f.Since)
}

// BreakdownBoardDTO is `board()`: `{ items, categories, now }`.
type BreakdownBoardDTO struct {
	Items      []BreakdownDTO         `json:"items"`
	Categories []BreakdownCategoryDTO `json:"categories"`
	Now        jsjson.Time            `json:"now"`
}

// Board is board(): the breakdowns of the last 24 hours with the category list and the site's now.
func (s *Service) Board(ctx context.Context) (BreakdownBoardDTO, error) {
	now := siteclock.Now(ctx, s.rdb)
	items, err := s.List(ctx, ListFilter{Since: now.Add(-boardWindow)})
	if err != nil {
		return BreakdownBoardDTO{}, err
	}
	cats, err := categories(ctx, s.pool)
	if err != nil {
		return BreakdownBoardDTO{}, err
	}
	return BreakdownBoardDTO{Items: items, Categories: cats, Now: jsjson.Time(now)}, nil
}

// OptNum is a JSON number that can be missing, null or set: the old `number | null | undefined` of hmAtResolve.
type OptNum struct {
	Set bool     // the key was in the body
	Val *float64 // nil is null
}

// UpdateInput is UpdateBreakdownInput. Only the fields of Action are read: Assignee for dispatch, ETAAt for set_eta,
// CategoryCode for set_category, HMAtReport and HMAtResolve for set_hm. (A resolve note is validated by the route and
// ignored by the service, like the old one.)
type UpdateInput struct {
	Action       string
	Assignee     string
	ETAAt        time.Time
	CategoryCode string
	HMAtReport   *float64
	HMAtResolve  OptNum
}

// BreakdownHMResult is what set_hm adds to the result: the values as sent (not rounded to the column).
type BreakdownHMResult struct {
	HMAtReport  *jsjson.Num `json:"hmAtReport"`
	HMAtResolve *jsjson.Num `json:"hmAtResolve"`
	HMSource    string      `json:"hmSource"`
}

// BreakdownUpdateResultDTO is what update returns: `{ id, status }`, plus categoryCode (set_category), readyEtaAt (set_eta) or the
// HM values (set_hm). The fields are in the order of the old objects.
type BreakdownUpdateResultDTO struct {
	ID           int64        `json:"id"`
	Status       string       `json:"status"`
	CategoryCode *string      `json:"categoryCode,omitempty"`
	ReadyEtaAt   *jsjson.Time `json:"readyEtaAt,omitempty"`
	*BreakdownHMResult
}

// uiStage is the data of the breakdown_updated event of a stage change; uiKind the one of an edit that keeps the stage
// (no `status`, so a tablet shows no news of it).
type (
	uiStage struct {
		ID     int64  `json:"id"`
		UnitID string `json:"unitId"`
		Status string `json:"status"`
	}
	uiKind struct {
		ID     int64  `json:"id"`
		UnitID string `json:"unitId"`
		Kind   string `json:"kind"`
	}
	// simGoToNode is `go_to` to a road node, simGoToPoint to a free point (the breakdown): key order of simCommandSchema.
	simGoToNode struct {
		Cmd      string `json:"cmd"`
		UnitID   string `json:"unitId"`
		NodeID   string `json:"nodeId"`
		OnArrive string `json:"onArrive"`
	}
	simGoToPoint struct {
		Cmd         string     `json:"cmd"`
		UnitID      string     `json:"unitId"`
		Lon         jsjson.Num `json:"lon"`
		Lat         jsjson.Num `json:"lat"`
		BreakdownID int64      `json:"breakdownId"`
		OnArrive    string     `json:"onArrive"`
	}
	simRepairCmd struct {
		Cmd    string `json:"cmd"`
		UnitID string `json:"unitId"`
	}
)

// Update is update(id, input, actor): the dispatcher or mechanic moves a breakdown along its stages, sets the ready
// estimate, the category or the HM. ErrNotFound becomes the 404, a stage that is wrong or already taken the 409.
func (s *Service) Update(ctx context.Context, id int64, in UpdateInput, actor string) (BreakdownUpdateResultDTO, error) {
	b, err := get(ctx, s.pool, id)
	if errors.Is(err, ErrNotFound) {
		return BreakdownUpdateResultDTO{}, apperr.NotFound(ctx, "Breakdown")
	}
	if err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	switch in.Action {
	case ActionSetCategory:
		return s.setCategory(ctx, b, in.CategoryCode)
	case ActionSetHM:
		return s.setHM(ctx, b, in, actor)
	}
	if b.Status == statusResolved {
		return BreakdownUpdateResultDTO{}, apperr.Conflict(i18n.Tr(ctx, "Breakdown ini sudah selesai."))
	}
	at := siteclock.Now(ctx, s.rdb)
	if in.Action == ActionSetETA {
		return s.setETA(ctx, b, in.ETAAt, actor, at)
	}
	next := nextStage(in.Action)
	reassignFrom, err := checkStage(ctx, b, in, next)
	if err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	if next == statusResolved {
		return s.resolve(ctx, b, at, actor)
	}
	if err := s.advance(ctx, b, in, next, reassignFrom, at, actor); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	return BreakdownUpdateResultDTO{ID: id, Status: next}, nil
}

// checkStage refuses a move the breakdown cannot make (409): no replacement during the repair, no step back, not the
// same mechanic again. It returns the mechanic being replaced (nil unless a dispatch replaces the one on the way).
func checkStage(ctx context.Context, b BreakdownDTO, in UpdateInput, next string) (*string, error) {
	dispatch := in.Action == ActionDispatch
	if dispatch && b.Status == statusInRepair {
		who := i18n.Tr(ctx, "Mekanik")
		if b.AssignedTo != nil {
			who = *b.AssignedTo
		}
		return nil, apperr.Conflict(i18n.Tr(ctx,
			"{0} sudah mulai memperbaiki {1}. Mekanik tidak bisa diganti selama perbaikan berjalan.", who, b.UnitID))
	}
	if slices.Index(stageOrder, next) < slices.Index(stageOrder, b.Status) {
		return nil, apperr.Conflict(i18n.Tr(ctx, "Tahap ini sudah lewat. Muat ulang papan untuk melihat status terbaru."))
	}
	// replace the mechanic while he is still on the way (before the repair starts)
	var reassignFrom *string
	if dispatch && b.Status == statusDispatched {
		reassignFrom = b.AssignedTo
	}
	if dispatch && reassignFrom != nil && *reassignFrom == in.Assignee {
		return nil, apperr.Conflict(i18n.Tr(ctx, "{0} sudah ditugaskan ke breakdown ini. Pilih mekanik lain.", in.Assignee))
	}
	return reassignFrom, nil
}

// nextStage is the stage an action leads to; anything but the three stage actions resolves (the old ternary).
func nextStage(action string) string {
	switch action {
	case ActionAcknowledge:
		return statusAcknowledged
	case ActionDispatch:
		return statusDispatched
	case ActionStartRepair:
		return statusInRepair
	default:
		return statusResolved
	}
}

// resolve ends the unit's tablet sessions first (the operator logs in again with a P2H after the repair; it must happen
// before the event, the worker reads the session status), then tells the worker, which closes the breakdown and its
// alert, and the simulator, which moves the unit again. The row itself is closed by the worker, not here.
func (s *Service) resolve(ctx context.Context, b BreakdownDTO, at time.Time, actor string) (BreakdownUpdateResultDTO, error) {
	if s.endSessions == nil {
		return BreakdownUpdateResultDTO{}, errors.New("breakdown: resolve needs WithEndSessions")
	}
	if _, err := s.endSessions(ctx, b.UnitID, at, actor); err != nil {
		return BreakdownUpdateResultDTO{}, fmt.Errorf("breakdown: end sessions of %s: %w", b.UnitID, err)
	}
	id := b.ID
	ev := realtime.OpsBreakdownUpdated{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsTypeBreakdownUpdated},
		UnitID:  b.UnitID, BreakdownID: &id, Status: statusResolved,
	}
	if err := s.ops(ctx, ev); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	if err := s.sim(ctx, simRepairCmd{Cmd: simRepair, UnitID: b.UnitID}); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	if b.AssignedTo != nil && lightVehicleRe.MatchString(*b.AssignedTo) {
		if err := s.sim(ctx, simGoToNode{Cmd: simGoTo, UnitID: *b.AssignedTo, NodeID: workshopNode, OnArrive: onArriveStandby}); err != nil {
			return BreakdownUpdateResultDTO{}, err
		}
	}
	return BreakdownUpdateResultDTO{ID: id, Status: statusResolved}, nil
}

// advance writes the new stage (first one wins: the loser gets a 409 before any simulator command), sends the mechanic,
// tells the boards and moves the breakdown's alert along.
func (s *Service) advance(ctx context.Context, b BreakdownDTO, in UpdateInput, next string, reassignFrom *string, at time.Time, actor string) error {
	dispatch := in.Action == ActionDispatch
	w := statusWrite{
		ID: b.ID, Status: next, At: at, AcknowledgedBy: actor, ExpectStatus: b.Status, ExpectAssignedTo: b.AssignedTo,
	}
	if dispatch {
		w.AssignedTo = &in.Assignee
	}
	written, err := setStatus(ctx, s.pool, w)
	if err != nil {
		return err
	}
	if !written {
		return apperr.Conflict(i18n.Tr(ctx, "Breakdown ini baru saja diubah. Muat ulang papan untuk melihat status terbaru."))
	}
	if dispatch && lightVehicleRe.MatchString(in.Assignee) && b.Lon != nil && b.Lat != nil {
		err := s.sim(ctx, simGoToPoint{
			Cmd: simGoTo, UnitID: in.Assignee, Lon: *b.Lon, Lat: *b.Lat, BreakdownID: b.ID, OnArrive: onArriveStandby,
		})
		if err != nil {
			return err
		}
	}
	// the mechanic who was replaced goes back to the workshop
	if reassignFrom != nil && lightVehicleRe.MatchString(*reassignFrom) {
		if err := s.sim(ctx, simGoToNode{Cmd: simGoTo, UnitID: *reassignFrom, NodeID: workshopNode, OnArrive: onArriveStandby}); err != nil {
			return err
		}
	}
	if err := s.ui(ctx, uiBreakdownUpdate, uiStage{ID: b.ID, UnitID: b.UnitID, Status: next}, b.UnitID); err != nil {
		return err
	}
	return s.advanceAlert(ctx, b.ID, in, reassignFrom, at, actor)
}

// advanceAlert moves the breakdown's alert along: accepted, or handled.
func (s *Service) advanceAlert(ctx context.Context, id int64, in UpdateInput, reassignFrom *string, at time.Time, actor string) error {
	alertID, err := alertIDFor(ctx, s.pool, id)
	if err != nil || alertID == nil {
		return err
	}
	var note *string
	if in.Action == ActionDispatch {
		text := fmt.Sprintf("Mekanik %s ditugaskan", in.Assignee)
		if reassignFrom != nil && *reassignFrom != "" {
			text = fmt.Sprintf("Mekanik diganti dari %s ke %s", *reassignFrom, in.Assignee)
		}
		note = &text
	}
	status, action := alert.NextInProgress, alertActionAssign
	if in.Action == ActionAcknowledge {
		status, action = alert.NextAcknowledged, alertActionAck
	}
	updated, err := s.alerts.UpdateStatus(ctx, *alertID, status, action, actor, at, note)
	if err != nil || updated == nil {
		return err
	}
	return s.ui(ctx, uiAlertUpdate, updated, "")
}

// setETA saves the ready estimate the dispatcher gives after the mechanic's report (setEta, service :186). The stage
// does not change; the other control rooms see it through breakdown_updated without `status`.
func (s *Service) setETA(ctx context.Context, b BreakdownDTO, eta time.Time, actor string, at time.Time) (BreakdownUpdateResultDTO, error) {
	switch {
	case eta.UnixMilli() <= at.UnixMilli():
		return BreakdownUpdateResultDTO{}, apperr.BadRequest(i18n.Tr(ctx, "Estimasi ready harus setelah jam sekarang. Pilih jam lain."))
	case eta.UnixMilli()-at.UnixMilli() > maxETA.Milliseconds():
		return BreakdownUpdateResultDTO{}, apperr.BadRequest(i18n.Tr(ctx, "Estimasi ready paling lama 7 hari dari sekarang."))
	}
	if err := setReadyEta(ctx, s.pool, b.ID, eta, actor, at); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	if err := s.ui(ctx, uiBreakdownUpdate, uiKind{ID: b.ID, UnitID: b.UnitID, Kind: kindETA}, b.UnitID); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	t := jsjson.Time(eta)
	return BreakdownUpdateResultDTO{ID: b.ID, Status: b.Status, ReadyEtaAt: &t}, nil
}

// setCategory picks or corrects the category (setCategory, service :210): reports from the tablet arrive as B09, and a
// correction after the repair keeps the pareto per category right.
func (s *Service) setCategory(ctx context.Context, b BreakdownDTO, code string) (BreakdownUpdateResultDTO, error) {
	known, err := categoryExists(ctx, s.pool, code)
	if err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	if !known {
		return BreakdownUpdateResultDTO{}, apperr.BadRequest(i18n.Tr(ctx, "Kategori breakdown tidak dikenal."))
	}
	if err := setCategoryCode(ctx, s.pool, b.ID, code); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	if err := s.ui(ctx, uiBreakdownUpdate, uiKind{ID: b.ID, UnitID: b.UnitID, Kind: kindCategory}, b.UnitID); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	return BreakdownUpdateResultDTO{ID: b.ID, Status: b.Status, CategoryCode: &code}, nil
}

// setHM fills or corrects the HM by hand (setHm, service :229). The resolve HM only after the breakdown is resolved (until
// then the worker fills it from telemetry), and never below the report HM.
func (s *Service) setHM(ctx context.Context, b BreakdownDTO, in UpdateInput, actor string) (BreakdownUpdateResultDTO, error) {
	if in.HMAtResolve.Val != nil && b.Status != statusResolved {
		return BreakdownUpdateResultDTO{}, apperr.BadRequest(i18n.Tr(ctx, "HM selesai bisa diisi setelah breakdown diselesaikan."))
	}
	var end *float64
	switch {
	case in.HMAtResolve.Set:
		end = in.HMAtResolve.Val
	case b.HMAtResolve != nil:
		v := float64(*b.HMAtResolve)
		end = &v
	}
	if in.HMAtReport != nil && end != nil && *end < *in.HMAtReport {
		return BreakdownUpdateResultDTO{}, apperr.BadRequest(i18n.Tr(ctx, "HM selesai tidak boleh lebih kecil dari HM lapor. Periksa lagi angkanya."))
	}
	edit := hmEdit{Report: in.HMAtReport, ResolveSet: in.HMAtResolve.Set, Resolve: in.HMAtResolve.Val}
	if err := setHmManual(ctx, s.pool, b.ID, edit, actor, siteclock.Now(ctx, s.rdb)); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	if err := s.ui(ctx, uiBreakdownUpdate, uiKind{ID: b.ID, UnitID: b.UnitID, Kind: kindHM}, b.UnitID); err != nil {
		return BreakdownUpdateResultDTO{}, err
	}
	return BreakdownUpdateResultDTO{ID: b.ID, Status: b.Status, BreakdownHMResult: &BreakdownHMResult{
		HMAtReport: numPtr(in.HMAtReport), HMAtResolve: numPtr(end), HMSource: hmSourceManual,
	}}, nil
}

// BreakdownSuggestionDTO is `{ assignee, distanceM }`: the light vehicle to send and how far it is (null: its position is unknown).
type BreakdownSuggestionDTO struct {
	Assignee  string      `json:"assignee"`
	DistanceM *jsjson.Num `json:"distanceM"`
}

// Suggestion is mechanicSuggestion(id): the nearest mechanic vehicle, which is always LV-02. nil (the route answers
// `data: null`) when the breakdown does not exist or has no position.
func (s *Service) Suggestion(ctx context.Context, id int64) (*BreakdownSuggestionDTO, error) {
	b, err := get(ctx, s.pool, id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if b.Lon == nil || b.Lat == nil {
		return nil, nil
	}
	lv, err := s.livePosition(ctx, suggestionAssignee)
	if err != nil {
		return nil, err
	}
	if lv == nil {
		return &BreakdownSuggestionDTO{Assignee: suggestionAssignee}, nil
	}
	// a position without lon or lat is undefined in the old code: NaN, which rounds to NaN and is null in JSON
	lon, lat := math.NaN(), math.NaN()
	if lv.Lon != nil {
		lon = *lv.Lon
	}
	if lv.Lat != nil {
		lat = *lv.Lat
	}
	d := jsmath.Hypot(float64((lon-float64(*b.Lon))*metersPerLonDeg), float64((lat-float64(*b.Lat))*metersPerLatDeg))
	n := jsjson.Num(jsmath.Round(d))
	return &BreakdownSuggestionDTO{Assignee: suggestionAssignee, DistanceM: &n}, nil
}

// Publishing helpers: each call has its own timeout (the old code had none) and wraps the cause.

func (s *Service) ops(ctx context.Context, ev realtime.Ops) error {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := realtime.PublishOps(ctx, s.rdb, ev); err != nil {
		return fmt.Errorf("breakdown: evt:ops: %w", err)
	}
	return nil
}

func (s *Service) sim(ctx context.Context, cmd any) error {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := realtime.PublishSim(ctx, s.rdb, cmd); err != nil {
		return fmt.Errorf("breakdown: cmd:sim: %w", err)
	}
	return nil
}

// ui is publishUi: ui:events, and ui:unit:<unitID> too when unitID is set.
func (s *Service) ui(ctx context.Context, typ string, data any, unitID string) error {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := realtime.Publish(ctx, s.rdb, realtime.Event{Type: typ, Data: data}, unitID); err != nil {
		return fmt.Errorf("breakdown: ui:events %s: %w", typ, err)
	}
	return nil
}
