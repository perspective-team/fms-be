package tablet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
)

// Port of M:tablet/tablet.repository.ts: one function per old function, SQL in db/queries/tablet.sql. Row types are
// aliases of the generated rows so the service never imports dbgen; a missing row is nil (old `r ?? null`).

// DBTX is a pool, connection or transaction.
type DBTX = dbgen.DBTX

// queryTimeout bounds one query.
const queryTimeout = 10 * time.Second

// Row types of the repository (field names are the old camelCase keys).
type (
	UnitRow             = dbgen.TabletUnitsRow
	RosterRow           = dbgen.TabletRosterRow
	ElsewhereRow        = dbgen.TabletCrewOperatorsElsewhereRow
	LoginOperator       = dbgen.TabletOperatorForLoginRow
	SessionInfo         = dbgen.TabletSessionInfoRow
	ContextUnit         = dbgen.TabletContextUnitRow
	ContextOperator     = dbgen.TabletContextOperatorRow
	ContextFleet        = dbgen.TabletContextFleetRow
	DelayCode           = dbgen.TabletDelayCodesRow
	ActiveOrderRouteRow = dbgen.TabletActiveOrderRouteRow
)

func one[T any](v T, err error) (*T, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("tablet: %s: %w", what, err)
}

// lockLogin locks the unit, then the operator, until the login transaction ends: concurrent logins on the same
// unit or operator queue, so no two sessions stay open. Always unit first so two logins never wait on each other.
func lockLogin(ctx context.Context, db DBTX, unitID, operatorID string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	if err := q.TabletLockLogin(ctx, "tablet_unit:"+unitID); err != nil {
		return wrap("lock unit "+unitID, err)
	}
	return wrap("lock operator "+operatorID, q.TabletLockLogin(ctx, "tablet_operator:"+operatorID))
}

func tabletUnits(ctx context.Context, db DBTX) ([]UnitRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).TabletUnits(ctx)
	return rows, wrap("units", err)
}

func unitHasTablet(ctx context.Context, db DBTX, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletUnitHasTablet(ctx, id))
	return r != nil, wrap("tablet of "+id, err)
}

// roster is the crew's operators who may log in (one crew, or two in the early login window): the unit's roster
// first, then the spares.
func roster(ctx context.Context, db DBTX, unitID string, crews []string) ([]RosterRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).TabletRoster(ctx, dbgen.TabletRosterParams{UnitID: unitID, Crews: crews})
	return rows, wrap("roster of "+unitID, err)
}

// rosterOperator is one active operator as a roster row, of any crew; nil when unknown or inactive.
func rosterOperator(ctx context.Context, db DBTX, id string) (*RosterRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletRosterOperator(ctx, id))
	return (*RosterRow)(r), wrap("expected operator "+id, err)
}

// crewOperatorsElsewhere is the crew's operators rostered on another active unit (the "Operator lain crew ini"
// search), by name. Called before login: only the list columns, never the PIN or sim_profile.
func crewOperatorsElsewhere(ctx context.Context, db DBTX, unitID string, crews []string) ([]ElsewhereRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).TabletCrewOperatorsElsewhere(ctx,
		dbgen.TabletCrewOperatorsElsewhereParams{Crews: crews, UnitID: unitID})
	return rows, wrap("crew elsewhere of "+unitID, err)
}

func operatorForLogin(ctx context.Context, db DBTX, id string) (*LoginOperator, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletOperatorForLogin(ctx, id))
	return r, wrap("operator "+id, err)
}

// openSessionParams is the old openSession parameter object.
type openSessionParams struct {
	UnitID, OperatorID, ShiftDate, ShiftCode string
	At                                       time.Time
}

// openSession opens a new session; the old ones of the unit and operator must be closed first. hm_login stays
// empty: P2H fills it (there is no HM sensor).
func openSession(ctx context.Context, db DBTX, p openSessionParams) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).TabletOpenSession(ctx, dbgen.TabletOpenSessionParams{
		UnitID: p.UnitID, OperatorID: p.OperatorID, ShiftDate: pgnum.Date(p.ShiftDate), ShiftCode: p.ShiftCode,
		LoginAt: p.At,
	})
	return id, wrap("open session of "+p.UnitID, err)
}

// sessionInfo is the session for the tablet screen: its shift, login time, HM start and whether the unit was
// Operating since the login.
func sessionInfo(ctx context.Context, db DBTX, id int64) (*SessionInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletSessionInfo(ctx, id))
	return r, wrap("session info", err)
}

// saveP2h stores the P2H (p2h is its JSON) and the HM start (nil keeps the stored one); false when the session already
// has a P2H (resend, double tap): only one request wins.
func saveP2h(ctx context.Context, db DBTX, id int64, p2h []byte, hm *float64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := dbgen.New(db).TabletSaveP2h(ctx, dbgen.TabletSaveP2hParams{P2h: p2h, Hm: hm, ID: id})
	return len(ids) > 0, wrap("save p2h", err)
}

// P2HInfo is the old p2hInfo result: Failed and Warnings are the raw JSON arrays of the stored P2H.
type P2HInfo struct {
	Done     bool
	Failed   json.RawMessage
	Warnings json.RawMessage
	PrevHm   *float64
}

// p2hInfo is whether this session sent its P2H, and the unit's last HM from the other sessions (the largest HM
// start or end of every other tablet session: HM never goes down; an HM the control room set is the new start).
func p2hInfo(ctx context.Context, db DBTX, sessionID int64, unitID string) (P2HInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	out := P2HInfo{Failed: json.RawMessage("[]"), Warnings: json.RawMessage("[]")}
	cur, err := one(q.TabletP2hState(ctx, sessionID))
	if err != nil {
		return out, wrap("p2h state", err)
	}
	if cur != nil {
		out.Done, out.Failed, out.Warnings = cur.Done, cur.Failed, cur.Warnings
	}
	m, err := one(q.TabletUnitMaxHm(ctx, dbgen.TabletUnitMaxHmParams{UnitID: unitID, ExcludeSessionID: sessionID}))
	if err != nil {
		return out, wrap("unit max hm", err)
	}
	if m != nil && !m.NoHm {
		out.PrevHm = &m.Hm
	}
	return out, nil
}

func fitCheckDone(ctx context.Context, db DBTX, sessionID int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletFitCheckDone(ctx, sessionID))
	return r != nil, wrap("fit check done", err)
}

// FitAnswers is the old FitAnswers (A:lib/fit-check.ts).
type FitAnswers struct {
	Slept6h, Medication, Problem, Ready bool
}

// fitCheckParams is the old saveFitCheck parameter object.
type fitCheckParams struct {
	SessionID          int64
	OperatorID, UnitID string
	Answers            FitAnswers
	Risks              []string
	At                 time.Time
}

// saveFitCheck stores the fit-to-work form; false when the session already sent one.
func saveFitCheck(ctx context.Context, db DBTX, p fitCheckParams) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := p.Answers
	ids, err := dbgen.New(db).TabletSaveFitCheck(ctx, dbgen.TabletSaveFitCheckParams{
		SessionID: p.SessionID, OperatorID: p.OperatorID, UnitID: p.UnitID, Slept6h: a.Slept6h,
		OnMedication: a.Medication, HasProblem: a.Problem, Ready: a.Ready, Risks: p.Risks, SubmittedAt: p.At,
	})
	return len(ids) > 0, wrap("save fit check", err)
}

// TabletContext is the old tabletContext result; each part is nil when its row is missing.
type TabletContext struct {
	Unit     *ContextUnit
	Operator *ContextOperator
	Fleet    *ContextFleet
}

func tabletContext(ctx context.Context, db DBTX, unitID, operatorID string) (TabletContext, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	var out TabletContext
	var err error
	if out.Unit, err = one(q.TabletContextUnit(ctx, unitID)); err != nil {
		return out, wrap("context unit", err)
	}
	if out.Operator, err = one(q.TabletContextOperator(ctx, operatorID)); err != nil {
		return out, wrap("context operator", err)
	}
	if out.Unit != nil && out.Unit.FleetID != nil {
		if out.Fleet, err = one(q.TabletContextFleet(ctx, dbgen.TabletContextFleetParams{UnitID: unitID, FleetID: *out.Unit.FleetID})); err != nil {
			return out, wrap("context fleet", err)
		}
	}
	return out, nil
}

// delayCodesForTablet is the active codes of the event sheet with `uses` = how often the reason was logged on the
// unit in [since, until) (the "most used" order; `pinned` stays on top).
// shortcut: counts unit_state_log rows, so an interval cut by an activity or shift change counts more than once;
// fine for an order, count episodes instead if the number is ever shown (old comment).
func delayCodesForTablet(ctx context.Context, db DBTX, unitID string, since, until time.Time) ([]DelayCode, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).TabletDelayCodes(ctx, dbgen.TabletDelayCodesParams{UnitID: unitID, Since: since, Until: until})
	return rows, wrap("delay codes", err)
}

// reasonCategory is the category of a delay code, nil when the code does not exist.
func reasonCategory(ctx context.Context, db DBTX, code string) (*string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletReasonCategory(ctx, code))
	return r, wrap("reason category", err)
}

// P2HTemplateRow is a P2H template with its items (JSON array of {key, sectionCode, sectionTitle, sort, label, pic,
// dangerCode}) and danger codes ({"AA": {"action", "label"}}) as stored.
type P2HTemplateRow = dbgen.TabletP2hTemplatesForClassRow

// p2hTemplateForUnit is the P2H form of the unit (the first active template of its class), nil when the class has
// none (a fixed plant: HM start only) or the unit does not exist (old p2hTemplateForUnit, DB:p2h.ts).
func p2hTemplateForUnit(ctx context.Context, db DBTX, unitID string) (*P2HTemplateRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	cls, err := one(q.TabletUnitClass(ctx, unitID))
	if err != nil || cls == nil {
		return nil, wrap("unit class", err)
	}
	rows, err := q.TabletP2hTemplatesForClass(ctx, *cls)
	if err != nil || len(rows) == 0 {
		return nil, wrap("p2h template", err)
	}
	return &rows[0], nil
}

// activeOrderRoute is the route of the `follow_route` order in force: the last order the unit accepted is a
// follow_route, not done, and accepted within 12 hours of now (the site clock, the clock acknowledged_at is written
// with). nil when none.
func activeOrderRoute(ctx context.Context, db DBTX, unitID string, now time.Time) (*ActiveOrderRouteRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletActiveOrderRoute(ctx, dbgen.TabletActiveOrderRouteParams{UnitID: unitID, Now: now}))
	return r, wrap("active order route", err)
}
