package tablet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// PIN rules (tablet.service.ts:169): a wrong PIN never locks for good (Abel, 8 Nov: an operator must not stay out of
// the unit for long), but 5 wrong PINs per operator give a 30 s pause so a 4-digit PIN cannot be guessed by a script.
const (
	PinMaxFails  = 5
	PinCooldownS = 30
	// pinRedisTimeout bounds each PIN counter call: a Redis that is down or slow skips the counter (old readyRedis()
	// returned null when Redis was not ready).
	pinRedisTimeout = 300 * time.Millisecond
	// redisTimeout bounds the other Redis reads (live unit, tablet seen).
	redisTimeout = 5 * time.Second
)

// End reasons the tablet writes (S:session.ts SESSION_END_REASONS); the worker ones live in opsession.
const (
	reasonLogout   = "logout"
	reasonRepaired = "repaired"
)

// opsOperatorSession is the ops event type of a session change.
const opsOperatorSession = "operator_session"

// Service is the tablet session logic (M:tablet/tablet.service.ts). Safe for concurrent use.
type Service struct {
	pool       *pgxpool.Pool
	rdb        redis.Cmdable
	store      *auth.Store
	breakdowns *breakdown.Service
	photos     *operator.Service
	roads      *road.GraphCache
	flow       flowDeps                     // work flow siblings (service_flow.go)
	comparePin func(hash, pin []byte) error // bcrypt.CompareHashAndPassword; tests count the calls
}

// NewService builds the tablet service on the api's pool, Redis, session store, sibling services and the process's
// road graph cache.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, store *auth.Store, bd *breakdown.Service, photos *operator.Service,
	roads *road.GraphCache,
) *Service {
	return &Service{
		pool: pool, rdb: rdb, store: store, breakdowns: bd, photos: photos, roads: roads,
		flow: newFlowDeps(pool, rdb, bd), comparePin: bcrypt.CompareHashAndPassword,
	}
}

func (s *Service) openBreakdown(ctx context.Context, unitID string) (*int64, error) {
	return s.breakdowns.OpenForUnit(ctx, unitID)
}

// UnitLive is live:unit:<id> as the tablet code reads it: Raw is the stored JSON (sent unchanged as `state.live`),
// the other fields are the ones the services use.
type UnitLive struct {
	Raw json.RawMessage `json:"-"`
	St  string          `json:"st"`
	Spd float64         `json:"spd"`
	HM  *float64        `json:"hm"`
	Loc *string         `json:"loc"`
	Lon *float64        `json:"lon"`
	Lat *float64        `json:"lat"`
}

// hm is `u?.hm ?? null`.
func (u *UnitLive) hm() *float64 {
	if u == nil {
		return nil
	}
	return u.HM
}

// Live is the old live(unitId): nil when the worker has not written the key.
func (s *Service) Live(ctx context.Context, unitID string) (*UnitLive, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	raw, err := s.rdb.Get(ctx, realtime.KeyLiveUnit(unitID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil //nolint:nilnil // no live state (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("tablet: live %s: %w", unitID, err)
	}
	u := &UnitLive{Raw: raw}
	if err := json.Unmarshal(raw, u); err != nil {
		return nil, fmt.Errorf("tablet: live %s: %w", unitID, err)
	}
	return u, nil
}

// LastSeen is the old lastSeen: when the tablet of the session was last active; nil when never recorded, broken or
// in the old format (a plain number).
func (s *Service) LastSeen(ctx context.Context, sessionID int64) (*opsession.TabletSeen, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	raw, err := s.rdb.Get(ctx, realtime.KeyTabletSeen(sessionID)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil //nolint:nilnil // never seen (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("tablet: tablet seen of session %d: %w", sessionID, err)
	}
	return opsession.ParseTabletSeen(&raw), nil
}

// CloseInput is the old closeWithSummary parameter object.
type CloseInput struct {
	Session  opsession.OpenSession
	At       time.Time
	Reason   string
	HM       *float64
	HMSource *string // "operator", "system" or nil
}

// CloseWithSummary closes one session with its summary; the work window uses the tablet's last activity from Redis
// (old closeWithSummary). db may be a transaction.
func (s *Service) CloseWithSummary(ctx context.Context, db opsession.DBTX, p CloseInput) (closed bool, summary opsession.Summary, err error) {
	seen, err := s.LastSeen(ctx, p.Session.ID)
	if err != nil {
		return false, summary, err
	}
	var lastSeen *time.Time
	if seen != nil {
		lastSeen = seen.Sim
	}
	return opsession.CloseWithSummary(ctx, db, opsession.CloseParams{
		Session: p.Session, At: p.At, Reason: p.Reason, HM: p.HM, HMSource: p.HMSource, LastSeenAt: lastSeen,
	})
}

// OpenSessionOf is the session row of this tablet while it is still open; closed (by another login, for example) is
// the 401 of requireTablet (old openSessionOf).
func (s *Service) OpenSessionOf(ctx context.Context, t auth.TabletSession) (opsession.OpenSession, error) {
	rows, err := opsession.OpenSessions(ctx, s.pool, opsession.Filter{UnitID: t.UnitID})
	if err != nil {
		return opsession.OpenSession{}, err
	}
	if i := slices.IndexFunc(rows, func(r opsession.OpenSession) bool { return r.ID == t.SessionID }); i >= 0 {
		return rows[i], nil
	}
	return opsession.OpenSession{}, auth.TabletLoginRequired(ctx)
}

// Units lists the active units that carry a tablet (old units()).
func (s *Service) Units(ctx context.Context) ([]UnitRow, error) {
	return tabletUnits(ctx, s.pool)
}

func tabletNotFound(ctx context.Context, unitID string) error {
	return apperr.NotFound(ctx, i18n.Tr(ctx, "Tablet unit {0}", unitID))
}

// Roster is the old rosterFor result.
type Roster struct {
	ShiftName string
	Crew      shift.Crew
	Expected  *string // the operator the control room picked: first in Operators, selected on the login screen
	Operators []RosterRow
	Others    []ElsewhereRow
	TimeZone  string // zone of the site (IANA): the login screen has no session yet but shows the time
}

// RosterFor is the login list of a unit: the crew of the current shift, both crews 60 minutes before the next shift
// (their session counts for that shift). 404 when the unit has no tablet.
func (s *Service) RosterFor(ctx context.Context, cal shift.Calendar, unitID string) (Roster, error) {
	ok, err := unitHasTablet(ctx, s.pool, unitID)
	if err != nil {
		return Roster{}, err
	}
	if !ok {
		return Roster{}, tabletNotFound(ctx, unitID)
	}
	now := siteclock.Now(ctx, s.rdb)
	sh := cal.At(now)
	crew := shift.CrewOf(sh.Code)
	crews := []string{string(crew)}
	if cal.InEarlyLoginWindow(now) {
		crews = []string{string(shift.CrewA), string(shift.CrewB)}
	}
	operators, err := roster(ctx, s.pool, unitID, crews)
	if err != nil {
		return Roster{}, err
	}
	others, err := crewOperatorsElsewhere(ctx, s.pool, unitID, crews)
	if err != nil {
		return Roster{}, err
	}
	out := Roster{ShiftName: sh.Name, Crew: crew, Operators: operators, Others: others, TimeZone: cal.Loc.String()}
	if id := s.expectedOperator(ctx, unitID); id != "" {
		expected, err := rosterOperator(ctx, s.pool, id)
		if err != nil {
			return Roster{}, err
		}
		if expected != nil {
			rest := slices.DeleteFunc(operators, func(o RosterRow) bool { return o.ID == expected.ID })
			out.Expected, out.Operators = &expected.ID, append([]RosterRow{*expected}, rest...)
		}
	}
	return out, nil
}

// expectedOperator is the operator the control room picked for the unit who did not log in on its tablet yet, "" when
// there is none or Redis does not answer (the login must work without it).
func (s *Service) expectedOperator(ctx context.Context, unitID string) string {
	id, _ := redisx.Race(ctx, pinRedisTimeout, func(ctx context.Context) (string, error) {
		return s.rdb.Get(ctx, realtime.KeyTabletExpected(unitID)).Result()
	})
	return id
}

// RosterPhoto is the photo of the login list (no session yet): only an operator on this unit's list, so a tablet
// cannot fetch the photo of any operator on the site.
func (s *Service) RosterPhoto(ctx context.Context, cal shift.Calendar, unitID, operatorID string) (*operator.Photo, error) {
	r, err := s.RosterFor(ctx, cal, unitID)
	if err != nil {
		return nil, err
	}
	listed := slices.ContainsFunc(r.Operators, func(o RosterRow) bool { return o.ID == operatorID }) ||
		slices.ContainsFunc(r.Others, func(o ElsewhereRow) bool { return o.ID == operatorID })
	if !listed {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Foto operator {0}", operatorID))
	}
	return s.photos.Photo(ctx, operatorID)
}

// Photo is the photo of the session's own operator (GET /api/tablet/photo).
func (s *Service) Photo(ctx context.Context, operatorID string) (*operator.Photo, error) {
	return s.photos.Photo(ctx, operatorID)
}

func pinCooldown(ctx context.Context, seconds int64) error {
	return apperr.New(apperr.CodePinCooldown, i18n.Tr(ctx,
		"PIN salah {0} kali. Tunggu {1} detik lalu coba lagi, atau hubungi pengawas.",
		strconv.Itoa(PinMaxFails), strconv.FormatInt(seconds, 10)), nil)
}

// pinFails is Number(await r.get(failKey).catch(() => 0)); ok false when Redis did not answer (no counter at all).
// A value that is not a number is NaN in JS, which is never >= 5: here it is 0.
func (s *Service) pinFails(ctx context.Context, key string) (n float64, ok bool) {
	v, err := redisx.Race(ctx, pinRedisTimeout, func(ctx context.Context) (string, error) {
		return s.rdb.Get(ctx, key).Result()
	})
	if errors.Is(err, redis.Nil) {
		return 0, true
	}
	if err != nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, true
	}
	return f, true
}

// pinTTL is `ttl > 0 ? ttl : 30` with the failed read as 30.
func (s *Service) pinTTL(ctx context.Context, key string) int64 {
	d, err := redisx.Race(ctx, pinRedisTimeout, func(ctx context.Context) (time.Duration, error) {
		return s.rdb.TTL(ctx, key).Result()
	})
	if err != nil || d <= 0 {
		return PinCooldownS
	}
	return int64(d / time.Second)
}

// pinFail counts one wrong PIN (INCR plus EXPIRE 30 in one MULTI) and returns the new count, 0 when Redis failed.
func (s *Service) pinFail(ctx context.Context, key string) int64 {
	n, err := redisx.Race(ctx, pinRedisTimeout, func(ctx context.Context) (int64, error) {
		var incr *redis.IntCmd
		_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
			incr = p.Incr(ctx, key)
			p.Expire(ctx, key, PinCooldownS*time.Second)
			return nil
		})
		if err != nil {
			return 0, err
		}
		return incr.Val(), nil
	})
	if err != nil {
		return 0
	}
	return n
}

// checkPin is the PIN half of the old login: the cooldown before bcrypt, then the counter on a wrong PIN. It returns
// the operator when the PIN is right; with Redis unavailable there is no limit.
//
// B-15 (fixed old bug): the old code counted the fail after bcrypt, so parallel requests all read a count below 5 and
// all got a bcrypt check. Here the fail is counted (INCR plus EXPIRE, the same MULTI) before bcrypt, as a reservation:
// a wrong PIN keeps it as its fail, a right PIN deletes the key as before, and a request whose reservation lands past
// PinMaxFails is refused with the cooldown without bcrypt. Sequential requests see the same counts and messages.
func (s *Service) checkPin(ctx context.Context, operatorID, pin string) (*LoginOperator, error) {
	key := realtime.KeyTabletPinFails(operatorID)
	fails, ready := s.pinFails(ctx, key)
	if ready && fails >= PinMaxFails {
		return nil, pinCooldown(ctx, s.pinTTL(ctx, key))
	}
	op, err := operatorForLogin(ctx, s.pool, operatorID)
	if err != nil {
		return nil, err
	}
	var n int64
	if ready {
		n = s.pinFail(ctx, key)
	}
	if n > PinMaxFails { // another request took the last attempt meanwhile
		return nil, pinCooldown(ctx, PinCooldownS)
	}
	valid := op != nil && op.PinHash != nil && s.comparePin([]byte(*op.PinHash), []byte(pin)) == nil
	if op == nil || !op.IsActive || !valid {
		if n >= PinMaxFails {
			return nil, pinCooldown(ctx, PinCooldownS)
		}
		msg := i18n.Tr(ctx, "PIN salah. Coba lagi, atau hubungi pengawas kalau lupa PIN.")
		if n > 0 {
			msg = i18n.Tr(ctx, "PIN salah, sisa {0} kali.", strconv.FormatInt(PinMaxFails-n, 10))
		}
		return nil, apperr.New(apperr.CodeInvalidPin, msg, nil)
	}
	if ready {
		_, _ = redisx.Race(ctx, pinRedisTimeout, func(ctx context.Context) (int64, error) {
			return s.rdb.Del(ctx, key).Result() // old .catch(() => {})
		})
	}
	return op, nil
}

// LoginResult is the old login result plus the token of the new session (cookie or, for Android, the body).
type LoginResult struct {
	UnitID       string
	OperatorID   string
	OperatorName string
	SessionID    int64
	Token        string
}

// Login is the old login: unit has a tablet (404), PIN with the counter, then in one transaction the unit and
// operator locks and the replace loop (old sessions of the unit or the operator closed `replaced` with a summary)
// and the new session; then the tablet is seen, the units the operator left are held (tablet) or released (sim),
// the token is issued, and the unit goes to Standby S04 "Ganti shift & P2H" unless it is in breakdown.
func (s *Service) Login(ctx context.Context, cal shift.Calendar, unitID, operatorID, pin string) (LoginResult, error) {
	ok, err := unitHasTablet(ctx, s.pool, unitID)
	if err != nil {
		return LoginResult{}, err
	}
	if !ok {
		return LoginResult{}, tabletNotFound(ctx, unitID)
	}
	op, err := s.checkPin(ctx, operatorID, pin)
	if err != nil {
		return LoginResult{}, err
	}
	at := siteclock.Now(ctx, s.rdb)
	sh := cal.SessionShiftFor(at, shift.Crew(op.Crew), nil)
	sessionID, replaced, err := s.replaceSessions(ctx, unitID, operatorID, sh, at)
	if err != nil {
		return LoginResult{}, err
	}
	if err := s.store.TouchTablet(ctx, sessionID); err != nil {
		return LoginResult{}, err
	}
	_, _ = redisx.Race(ctx, pinRedisTimeout, func(ctx context.Context) (int64, error) { // the pick is used; old .catch(() => 0)
		return s.rdb.Del(ctx, realtime.KeyTabletExpected(unitID)).Result()
	})
	if err := s.releaseOtherUnits(ctx, unitID, operatorID, replaced, at); err != nil {
		return LoginResult{}, err
	}
	// old s.save() of the cookie: here the session token
	token, err := s.store.IssueTablet(ctx, unitID, operatorID, sessionID)
	if err != nil {
		return LoginResult{}, err
	}
	if err := s.attach(ctx, unitID, op, sessionID, at); err != nil {
		return LoginResult{}, err
	}
	return LoginResult{UnitID: unitID, OperatorID: op.ID, OperatorName: op.Name, SessionID: sessionID, Token: token}, nil
}

// replaceSessions is the login transaction: one open session per unit and per operator.
func (s *Service) replaceSessions(ctx context.Context, unitID, operatorID string, sh shift.Info, at time.Time,
) (sessionID int64, replaced []opsession.OpenSession, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockLogin(ctx, tx, unitID, operatorID); err != nil {
			return err
		}
		stale, err := opsession.OpenSessions(ctx, tx, opsession.Filter{UnitID: unitID, OperatorID: operatorID})
		if err != nil {
			return err
		}
		for _, old := range stale {
			closed, _, err := s.CloseWithSummary(ctx, tx, CloseInput{Session: old, At: at, Reason: opsession.ReasonReplaced})
			if err != nil {
				return err
			}
			if closed {
				replaced = append(replaced, old)
			}
		}
		sessionID, err = openSession(ctx, tx, openSessionParams{
			UnitID: unitID, OperatorID: operatorID, ShiftDate: sh.ShiftDate, ShiftCode: string(sh.Code), At: at,
		})
		return err
	})
	return sessionID, replaced, err
}

// releaseOtherUnits handles the units the operator left: a unit held by the closed tablet session is held like Shift
// end (on this unit the new login holds it); a sim session on another unit is only closed, the simulator keeps
// running that unit, so the worker is told without hold.
func (s *Service) releaseOtherUnits(ctx context.Context, unitID, operatorID string, replaced []opsession.OpenSession, at time.Time) error {
	var held, sim []string // Set insertion order
	for _, r := range replaced {
		if r.UnitID != unitID && r.Source == opsession.SourceTablet && !slices.Contains(held, r.UnitID) {
			held = append(held, r.UnitID)
		}
	}
	for _, r := range replaced {
		if r.UnitID != unitID && r.Source == opsession.SourceSim && !slices.Contains(held, r.UnitID) &&
			!slices.Contains(sim, r.UnitID) {
			sim = append(sim, r.UnitID)
		}
	}
	for _, other := range held {
		if err := unitops.HoldUnit(ctx, s.rdb, s.openBreakdown, unitops.HoldParams{UnitID: other, Actor: operatorID, At: at}); err != nil {
			return err
		}
	}
	for _, other := range sim {
		if err := s.publishSession(ctx, operatorID, other, nil, nil, at, nil); err != nil {
			return err
		}
		if err := unitops.NotifyOperatorChanged(ctx, s.rdb, unitops.OperatorChange{UnitID: other, At: at}); err != nil {
			return err
		}
	}
	return nil
}

// attach publishes the new session: ops operator_session, the simulator stops its fake operator, Standby S04 unless
// breakdown (the truck waits while the operator fills the P2H), then the Dispatch board and the control room.
func (s *Service) attach(ctx context.Context, unitID string, op *LoginOperator, sessionID int64, at time.Time) error {
	if err := s.publishSession(ctx, op.ID, unitID, &op.ID, &sessionID, at, nil); err != nil {
		return err
	}
	if err := unitops.SendSimTablet(ctx, s.rdb, unitID, true, nil); err != nil {
		return err
	}
	open, err := s.openBreakdown(ctx, unitID)
	if err != nil {
		return err
	}
	if open == nil {
		reason := mining.ShiftChangeReason
		err := unitops.PublishTabletStatus(ctx, s.rdb, unitops.StatusChange{
			UnitID: unitID, Actor: op.ID, At: at,
			StatusPair: mining.StatusPair{Status: mining.StatusStandby, ReasonCode: &reason},
		})
		if err != nil {
			return err
		}
	}
	if err := unitops.NotifyAssignmentChanged(ctx, s.rdb, unitID); err != nil {
		return err
	}
	return unitops.NotifyOperatorChanged(ctx, s.rdb, unitops.OperatorChange{
		UnitID: unitID, At: at, OperatorID: &op.ID, OperatorName: &op.Name, SessionID: &sessionID,
	})
}

// publishSession is the ops `operator_session` event; nil operator and session release the unit.
func (s *Service) publishSession(ctx context.Context, actor, unitID string, operatorID *string, sessionID *int64,
	at time.Time, hold *bool,
) error {
	err := unitops.PublishOps(ctx, s.rdb, realtime.OpsOperatorSession{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsOperatorSession},
		UnitID:  unitID, OperatorID: operatorID, SessionID: sessionID, Hold: hold,
	})
	if err != nil {
		return fmt.Errorf("tablet: operator_session of %s: %w", unitID, err)
	}
	return nil
}

// Logout is the technical logout (not Shift end): the session of the token, if still open, is closed `logout`
// without HM end and the unit is held like Shift end; then the token is revoked. owned false: the token is not one of this
// site (or no longer valid), nothing is touched and the cookie must stay, it may log the tablet in on another site.
func (s *Service) Logout(ctx context.Context, token string) (owned bool, err error) {
	t, err := s.store.TabletOwner(ctx, token)
	if err != nil || t == nil {
		return false, err
	}
	if err := s.closeForLogout(ctx, *t); err != nil {
		return true, err
	}
	return true, s.store.Revoke(ctx, token)
}

func (s *Service) closeForLogout(ctx context.Context, t auth.TabletSession) error {
	rows, err := opsession.OpenSessions(ctx, s.pool, opsession.Filter{UnitID: t.UnitID})
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rows, func(r opsession.OpenSession) bool { return r.ID == t.SessionID })
	if i < 0 {
		return nil
	}
	row := rows[i]
	at := siteclock.Now(ctx, s.rdb)
	closed, _, err := s.CloseWithSummary(ctx, s.pool, CloseInput{Session: row, At: at, Reason: reasonLogout})
	if err != nil || !closed {
		return err
	}
	return unitops.HoldUnit(ctx, s.rdb, s.openBreakdown, unitops.HoldParams{UnitID: row.UnitID, Actor: t.OperatorID, At: at})
}

// EndSessionsAfterRepair closes the unit's tablet sessions `repaired` when its breakdown is resolved, so the
// operator logs in again and fills the P2H from the start (decision 11 Nov, docs/14 T-5). The unit is held without
// an operator; its status (Standby S14) is set by the worker when it processes the resolved `breakdown_updated`, so
// this must run BEFORE that event is sent. HM end stays empty: the next login's HM start fills it.
func (s *Service) EndSessionsAfterRepair(ctx context.Context, unitID string, at time.Time, actor string) (bool, error) {
	rows, err := opsession.OpenSessions(ctx, s.pool, opsession.Filter{UnitID: unitID})
	if err != nil {
		return false, err
	}
	closed := false
	for _, row := range rows {
		if row.Source != opsession.SourceTablet {
			continue
		}
		ok, _, err := s.CloseWithSummary(ctx, s.pool, CloseInput{Session: row, At: at, Reason: reasonRepaired})
		if err != nil {
			return false, err
		}
		closed = closed || ok
	}
	if !closed {
		return false, nil
	}
	hold := true
	if err := s.publishSession(ctx, actor, unitID, nil, nil, at, &hold); err != nil {
		return false, err
	}
	if err := unitops.SendSimTablet(ctx, s.rdb, unitID, false, &hold); err != nil {
		return false, err
	}
	if err := unitops.NotifyAssignmentChanged(ctx, s.rdb, unitID); err != nil {
		return false, err
	}
	return true, unitops.NotifyOperatorChanged(ctx, s.rdb, unitops.OperatorChange{UnitID: unitID, At: at})
}
