package cutover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/shiftclose"
)

// Port of M:cutover/cutover.repository.ts, SQL in db/queries/cutover.sql. A missing row is nil.

type (
	dbtx       = dbgen.DBTX
	tripRow    = dbgen.CutoverTripForUpdateRow
	sessionRow = dbgen.CutoverSessionForUpdateRow
	stateRow   = dbgen.CutoverStatesInRangeRow
)

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("cutover: %s: %w", what, err)
}

func one[T any](what string, v T, err error) (*T, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no row (old undefined)
	}
	return &v, wrap(what, err)
}

// ms cuts a database time to milliseconds, the precision of a JS Date.
func ms(t time.Time) time.Time { return time.UnixMilli(t.UnixMilli()).UTC() }

func msPtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	v := jsjson.Time(*t)
	return &v
}

// ---- reads ----

// accountNames is listAccountNames on the pool of the core account: app_user of a site has only the accounts with access
// to it, not the central admin.
func accountNames(ctx context.Context, core dbtx) (map[string]string, error) {
	rows, err := dbgen.New(core).ActivityAccounts(ctx)
	if err != nil {
		return nil, wrap("account names", err)
	}
	names := make(map[string]string, len(rows))
	for _, r := range rows {
		names[r.ID] = r.Name
	}
	return names, nil
}

type closeRow struct {
	at time.Time
	by string
}

func closesSince(ctx context.Context, db dbtx, date string) (map[shiftclose.Key]closeRow, error) {
	rows, err := dbgen.New(db).CutoverClosesSince(ctx, date)
	if err != nil {
		return nil, wrap("closes", err)
	}
	out := make(map[shiftclose.Key]closeRow, len(rows))
	for _, r := range rows {
		out[shiftclose.Key{Date: string(r.ShiftDate), Code: r.ShiftCode}] = closeRow{r.ClosedAt, r.ClosedBy}
	}
	return out, nil
}

// unitsOf lists the active units with their fuel; the status seconds are added by the service.
func unitsOf(ctx context.Context, db dbtx, s shift.Info) ([]CutoverUnitDTO, error) {
	rows, err := dbgen.New(db).CutoverUnitFuel(ctx, dbgen.CutoverUnitFuelParams{FromAt: s.Start, ToAt: s.End})
	if err != nil {
		return nil, wrap("units", err)
	}
	out := make([]CutoverUnitDTO, len(rows))
	for i, r := range rows {
		out[i] = CutoverUnitDTO{UnitID: r.UnitID, Cls: r.Cls, FuelL: jsjson.Num(r.FuelL)}
	}
	return out, nil
}

func tripsOf(ctx context.Context, db dbtx, k shiftclose.Key, unitID *string) ([]CutoverTripDTO, error) {
	rows, err := dbgen.New(db).CutoverTrips(ctx, dbgen.CutoverTripsParams{ShiftDate: k.Date, ShiftCode: k.Code, UnitID: unitID})
	if err != nil {
		return nil, wrap("trips", err)
	}
	out := make([]CutoverTripDTO, len(rows))
	for i, r := range rows {
		out[i] = CutoverTripDTO{
			ID: r.ID, UnitID: r.UnitID, OperatorID: r.OperatorID, OperatorName: r.OperatorName,
			DumpEndAt: jsjson.Time(r.DumpEndAt), Payload: jsjson.Num(r.Payload),
			MaterialCode: r.MaterialCode, MaterialName: r.MaterialName, MaterialUnit: r.MaterialUnit,
			LoadGeofenceID: r.LoadGeofenceID, LoadName: r.LoadName, DumpGeofenceID: r.DumpGeofenceID, DumpName: r.DumpName,
			Status: r.Status, SuspectReason: r.SuspectReason,
		}
	}
	return out, nil
}

func sessionsOf(ctx context.Context, db dbtx, k shiftclose.Key) ([]CutoverSessionDTO, error) {
	rows, err := dbgen.New(db).CutoverSessions(ctx, dbgen.CutoverSessionsParams{ShiftDate: k.Date, ShiftCode: k.Code})
	if err != nil {
		return nil, wrap("sessions", err)
	}
	out := make([]CutoverSessionDTO, len(rows))
	for i, r := range rows {
		out[i] = CutoverSessionDTO{
			ID: r.ID, UnitID: r.UnitID, OperatorID: r.OperatorID, OperatorName: r.OperatorName,
			LoginAt: jsjson.Time(r.LoginAt), LogoutAt: msPtr(r.LogoutAt), HmLogin: numPtr(r.HmLogin), HmLogout: numPtr(r.HmLogout),
		}
	}
	return out, nil
}

func historyOf(ctx context.Context, db dbtx, k shiftclose.Key) ([]CutoverHistoryDTO, error) {
	rows, err := dbgen.New(db).CutoverHistory(ctx, entityID(k))
	if err != nil {
		return nil, wrap("history", err)
	}
	out := make([]CutoverHistoryDTO, len(rows))
	for i, r := range rows {
		out[i] = CutoverHistoryDTO{ID: r.ID, At: jsjson.Time(r.At), Actor: r.Actor, Action: r.Action, Data: r.Data}
	}
	return out, nil
}

func statesOf(ctx context.Context, db dbtx, k shiftclose.Key, unitID string) ([]CutoverStateDTO, error) {
	rows, err := dbgen.New(db).CutoverStates(ctx, dbgen.CutoverStatesParams{UnitID: unitID, ShiftDate: k.Date, ShiftCode: k.Code})
	if err != nil {
		return nil, wrap("states", err)
	}
	out := make([]CutoverStateDTO, len(rows))
	for i, r := range rows {
		out[i] = CutoverStateDTO{
			ID: r.ID, Status: r.Status, ReasonCode: r.ReasonCode, StartedAt: jsjson.Time(r.StartedAt), EndedAt: msPtr(r.EndedAt),
			Source: r.Source, OperatorName: r.OperatorName,
		}
	}
	return out, nil
}

// ---- corrections (in the transaction) ----

func tripForUpdate(ctx context.Context, tx dbtx, k shiftclose.Key, id int64) (*tripRow, error) {
	r, err := dbgen.New(tx).CutoverTripForUpdate(ctx, dbgen.CutoverTripForUpdateParams{ID: id, ShiftDate: k.Date, ShiftCode: k.Code})
	return one("trip", r, err)
}

func tripLoader(ctx context.Context, tx dbtx, id int64) (*string, error) {
	r, err := dbgen.New(tx).CutoverTripLoader(ctx, id)
	return r, wrap("trip loader", err)
}

func updateTrip(ctx context.Context, tx dbtx, id int64, t tripValues) error {
	return wrap("update trip", dbgen.New(tx).CutoverUpdateTrip(ctx, dbgen.CutoverUpdateTripParams{
		OperatorID: t.OperatorID, MaterialCode: t.MaterialCode, Payload: t.Payload,
		LoadGeofenceID: t.LoadGeofenceID, DumpGeofenceID: t.DumpGeofenceID, ID: id,
	}))
}

func insertTrip(ctx context.Context, tx dbtx, c correction, at time.Time) (int64, error) {
	id, err := dbgen.New(tx).CutoverInsertTrip(ctx, dbgen.CutoverInsertTripParams{
		UnitID: c.UnitID, OperatorID: c.Trip.OperatorID, MaterialCode: c.Trip.MaterialCode,
		LoadGeofenceID: c.Trip.LoadGeofenceID, DumpGeofenceID: c.Trip.DumpGeofenceID,
		ShiftDate: c.Date, ShiftCode: c.Code, At: at, Payload: c.Trip.Payload,
	})
	return id, wrap("insert trip", err)
}

func setTripStatus(ctx context.Context, tx dbtx, id int64, status string, reason *string) error {
	return wrap("trip status", dbgen.New(tx).CutoverSetTripStatus(ctx, dbgen.CutoverSetTripStatusParams{
		Status: status, SuspectReason: reason, ID: id,
	}))
}

// unitClass is "" for an unknown unit.
func unitClass(ctx context.Context, tx dbtx, id string) (string, error) {
	cls, err := dbgen.New(tx).UnitClass(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return cls, wrap("unit class", err)
}

func fuelTotal(ctx context.Context, tx dbtx, unitID string, s shift.Info) (float64, error) {
	l, err := dbgen.New(tx).CutoverFuelTotal(ctx, dbgen.CutoverFuelTotalParams{UnitID: unitID, FromAt: s.Start, ToAt: s.End})
	return l, wrap("fuel total", err)
}

// scaleFuel spreads the new total over the hours in the old proportion; a shift without fuel use gets it in its first
// whole hour.
func scaleFuel(ctx context.Context, tx dbtx, unitID string, s shift.Info, from, to float64) error {
	q := dbgen.New(tx)
	if from > 0 {
		return wrap("scale fuel", q.CutoverScaleFuel(ctx, dbgen.CutoverScaleFuelParams{K: to / from, UnitID: unitID, FromAt: s.Start, ToAt: s.End}))
	}
	hour := s.Start.Add(time.Hour - time.Second).Truncate(time.Hour)
	return wrap("set fuel", q.CutoverSetFuel(ctx, dbgen.CutoverSetFuelParams{UnitID: unitID, HourStart: hour, Liters: to}))
}

func sessionForUpdate(ctx context.Context, tx dbtx, k shiftclose.Key, id int64) (*sessionRow, error) {
	r, err := dbgen.New(tx).CutoverSessionForUpdate(ctx, dbgen.CutoverSessionForUpdateParams{ID: id, ShiftDate: k.Date, ShiftCode: k.Code})
	return one("session", r, err)
}

func updateSessionHM(ctx context.Context, tx dbtx, id int64, login, logout *float64) error {
	return wrap("session hm", dbgen.New(tx).CutoverUpdateSessionHm(ctx, dbgen.CutoverUpdateSessionHmParams{HmLogin: login, HmLogout: logout, ID: id}))
}

// delayCategory is the category of an active delay code, "" when there is none.
func delayCategory(ctx context.Context, tx dbtx, code string) (string, error) {
	r, err := dbgen.New(tx).UnitControlDelayCode(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return r.Category, wrap("delay code", err)
}

func statesInRange(ctx context.Context, tx dbtx, unitID string, from, to time.Time) ([]stateRow, error) {
	rows, err := dbgen.New(tx).CutoverStatesInRange(ctx, dbgen.CutoverStatesInRangeParams{UnitID: unitID, FromAt: from, ToAt: to})
	for i := range rows {
		rows[i].StartedAt = ms(rows[i].StartedAt)
		if e := rows[i].EndedAt; e != nil {
			*e = ms(*e)
		}
	}
	return rows, wrap("states in range", err)
}

// clearStates takes [from, to) out of the rows (all closed): what sticks out on either side stays.
func clearStates(ctx context.Context, tx dbtx, rows []stateRow, from, to time.Time) error {
	q := dbgen.New(tx)
	for _, r := range rows {
		before, after := r.StartedAt.Before(from), r.EndedAt.After(to)
		var err error
		if before && after {
			err = q.CutoverSplitState(ctx, dbgen.CutoverSplitStateParams{StartAt: to, ID: r.ID})
		}
		switch {
		case err != nil:
		case before:
			err = q.CutoverEndState(ctx, dbgen.CutoverEndStateParams{At: from, ID: r.ID})
		case after:
			err = q.CutoverStartState(ctx, dbgen.CutoverStartStateParams{At: to, ID: r.ID})
		default:
			err = q.CutoverDeleteState(ctx, r.ID)
		}
		if err != nil {
			return wrap("clear states", err)
		}
	}
	return nil
}

func insertState(ctx context.Context, tx dbtx, c correction, operatorID *string, from, to time.Time) error {
	return wrap("insert state", dbgen.New(tx).CutoverInsertState(ctx, dbgen.CutoverInsertStateParams{
		UnitID: c.UnitID, Status: c.Status, ReasonCode: c.ReasonCode, StartAt: from, EndAt: to, OperatorID: operatorID,
		ShiftDate: c.Date, ShiftCode: c.Code,
	}))
}

// refreshSummaries counts the stored Shift end summaries of the unit in this shift again: they hold trips and status
// seconds.
func refreshSummaries(ctx context.Context, tx dbtx, k shiftclose.Key, unitID string) error {
	q := dbgen.New(tx)
	rows, err := q.CutoverSummarizedSessions(ctx, dbgen.CutoverSummarizedSessionsParams{UnitID: unitID, ShiftDate: k.Date, ShiftCode: k.Code})
	if err != nil {
		return wrap("summarized sessions", err)
	}
	for _, r := range rows {
		login := ms(r.LoginAt)
		sum, err := opsession.SessionSummary(ctx, tx, opsession.SummaryParams{
			UnitID: unitID, From: login, To: login.Add(time.Duration(r.WorkSeconds * float64(time.Second))),
			HmStart: r.HmLogin, HmEnd: r.HmLogout,
		})
		if err != nil {
			return wrap("session summary", err)
		}
		b, err := jsjson.Marshal(sum)
		if err != nil {
			return wrap("session summary", err)
		}
		if err := q.CutoverSaveSummary(ctx, dbgen.CutoverSaveSummaryParams{Summary: b, ID: r.ID}); err != nil {
			return wrap("save summary", err)
		}
	}
	return nil
}

// ---- close and reopen ----

func openTabletUnits(ctx context.Context, tx dbtx, k shiftclose.Key) ([]string, error) {
	ids, err := dbgen.New(tx).CutoverOpenTabletUnits(ctx, dbgen.CutoverOpenTabletUnitsParams{ShiftDate: k.Date, ShiftCode: k.Code})
	return ids, wrap("open tablet units", err)
}

func insertClose(ctx context.Context, tx dbtx, k shiftclose.Key, actor string, at time.Time) error {
	return wrap("insert close", dbgen.New(tx).CutoverInsertClose(ctx, dbgen.CutoverInsertCloseParams{ShiftDate: k.Date, ShiftCode: k.Code, Actor: actor, At: at}))
}

func deleteClose(ctx context.Context, tx dbtx, k shiftclose.Key) (bool, error) {
	n, err := dbgen.New(tx).CutoverDeleteClose(ctx, dbgen.CutoverDeleteCloseParams{ShiftDate: k.Date, ShiftCode: k.Code})
	return n > 0, wrap("delete close", err)
}

func audit(ctx context.Context, tx dbtx, k shiftclose.Key, actor, action string, data any) error {
	b, err := jsjson.Marshal(data)
	if err != nil {
		return wrap("audit "+action, err)
	}
	entity, id := "shift", entityID(k)
	return wrap("audit "+action, dbgen.New(tx).MasterAdminAudit(ctx, dbgen.MasterAdminAuditParams{
		Actor: &actor, Action: action, Entity: &entity, EntityID: &id, Data: json.RawMessage(b),
	}))
}
