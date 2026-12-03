package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
)

// queryTimeout bounds one query.
const queryTimeout = 10 * time.Second

type (
	cycleRow     = dbgen.WorkerInsertCycleParams
	overspeedRow = dbgen.WorkerInsertOverspeedParams
	ritaseRow    = dbgen.WorkerShiftRitaseRow
	refuelRow    = dbgen.WorkerInsertRefuelParams
	categoryRow  = dbgen.WorkerBreakdownCategoryRow
)

// breakdownCategory is nil when the code does not exist (old undefined row).
func breakdownCategory(ctx context.Context, db dbgen.DBTX, code string) (*categoryRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, err := dbgen.New(db).WorkerBreakdownCategory(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // unknown category (old undefined row)
	}
	if err != nil {
		return nil, fmt.Errorf("worker: breakdown category %s: %w", code, err)
	}
	return &c, nil
}

func breakdownStage(ctx context.Context, db dbgen.DBTX, id int64, status string, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).WorkerBreakdownStage(ctx, dbgen.WorkerBreakdownStageParams{Status: status, At: at, ID: id}); err != nil {
		return fmt.Errorf("worker: breakdown %d stage %s: %w", id, status, err)
	}
	return nil
}

// insertRefuel: ok false when the refuel already exists (replayed batch).
func insertRefuel(ctx context.Context, db dbgen.DBTX, arg refuelRow) (id int64, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err = dbgen.New(db).WorkerInsertRefuel(ctx, arg)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("worker: refuel of %s: %w", arg.UnitID, err)
	}
	return id, true, nil
}

// changeWeather closes the open weather interval and opens the new one.
func changeWeather(ctx context.Context, db dbgen.DBTX, at time.Time, condition string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	if err := q.WorkerEndWeather(ctx, at); err != nil {
		return fmt.Errorf("worker: end weather: %w", err)
	}
	if err := q.WorkerInsertWeather(ctx, dbgen.WorkerInsertWeatherParams{StartedAt: at, Condition: condition}); err != nil {
		return fmt.Errorf("worker: insert weather: %w", err)
	}
	return nil
}

type simSession struct{ UnitID, OperatorID string }

// openSimSessions are the open simulated sessions (old openSessions(sql, {source: 'sim'})).
func openSimSessions(ctx context.Context, db dbgen.DBTX) ([]simSession, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).OpsessionOpenBySource(ctx, opsession.SourceSim)
	if err != nil {
		return nil, fmt.Errorf("worker: open sim sessions: %w", err)
	}
	out := make([]simSession, len(rows))
	for i, r := range rows {
		out[i] = simSession{r.UnitID, r.OperatorID}
	}
	return out, nil
}

// operatorFullName is nil when the operator does not exist.
func operatorFullName(ctx context.Context, db dbgen.DBTX, id string) (*string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	name, err := dbgen.New(db).OpsessionOperatorName(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no such operator (old undefined row)
	}
	if err != nil {
		return nil, fmt.Errorf("worker: operator %s: %w", id, err)
	}
	return &name, nil
}

func insertGeofenceEvent(ctx context.Context, db dbgen.DBTX, unitID, geofenceID string, enteredAt, exitedAt int64,
	dwellS int32, maxSpeed float64,
) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).WorkerInsertGeofenceEvent(ctx, dbgen.WorkerInsertGeofenceEventParams{
		UnitID: unitID, GeofenceID: geofenceID, EnteredAt: time.UnixMilli(enteredAt), ExitedAt: ptr(time.UnixMilli(exitedAt)),
		DwellS: &dwellS, MaxSpeedKmh: jsNumber(maxSpeed),
	})
	if err != nil {
		return fmt.Errorf("worker: geofence event of %s: %w", unitID, err)
	}
	return nil
}

// insertCycle: ok false when the cycle already exists (replayed batch).
func insertCycle(ctx context.Context, db dbgen.DBTX, arg cycleRow) (id int64, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err = dbgen.New(db).WorkerInsertCycle(ctx, arg)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("worker: cycle of %s: %w", arg.UnitID, err)
	}
	return id, true, nil
}

func closeCycle(ctx context.Context, db dbgen.DBTX, id int64, end time.Time, returnS, totalS, distanceEmptyM int32) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).WorkerCloseCycle(ctx, dbgen.WorkerCloseCycleParams{
		CycleEndAt: end, ReturnS: returnS, TotalS: totalS, DistanceEmptyM: distanceEmptyM, ID: id,
	})
	if err != nil {
		return fmt.Errorf("worker: close cycle %d: %w", id, err)
	}
	return nil
}

// insertOverspeed: ok false when the event already exists (replayed batch).
func insertOverspeed(ctx context.Context, db dbgen.DBTX, arg overspeedRow) (id int64, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err = dbgen.New(db).WorkerInsertOverspeed(ctx, arg)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("worker: overspeed of %s: %w", arg.UnitID, err)
	}
	return id, true, nil
}

func breakdownEngine(ctx context.Context, db dbgen.DBTX, unitID string, secs int32) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).WorkerBreakdownEngine(ctx, dbgen.WorkerBreakdownEngineParams{EngineSeconds: secs, UnitID: unitID}); err != nil {
		return fmt.Errorf("worker: breakdown engine seconds of %s: %w", unitID, err)
	}
	return nil
}

func shiftRitase(ctx context.Context, db dbgen.DBTX, shiftDate, shiftCode string) ([]ritaseRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).WorkerShiftRitase(ctx, dbgen.WorkerShiftRitaseParams{
		ShiftDate: pgnum.Date(shiftDate), ShiftCode: shiftCode,
	})
	if err != nil {
		return nil, fmt.Errorf("worker: ritase %s %s: %w", shiftDate, shiftCode, err)
	}
	return rows, nil
}

// dbtx lets the files outside repository.go take a connection without importing dbgen.
type dbtx = dbgen.DBTX

// shiftScheduleRows are the schedule versions not cancelled, in order (W:shift-schedule.ts).
func shiftScheduleRows(ctx context.Context, db dbgen.DBTX) ([]dbgen.WorkerShiftScheduleRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).WorkerShiftSchedule(ctx)
	if err != nil {
		return nil, fmt.Errorf("worker: jadwal shift: %w", err)
	}
	return rows, nil
}

// auditSiteProfile writes the audit_log row of a site profile switch.
func auditSiteProfile(ctx context.Context, db dbgen.DBTX, actor, profile string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return dbgen.New(db).WorkerAuditSiteProfile(ctx, dbgen.WorkerAuditSiteProfileParams{
		Actor: &actor, EntityID: &profile, Data: data,
	})
}
