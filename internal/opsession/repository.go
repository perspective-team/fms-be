package opsession

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
)

// DBTX is a pool, connection or transaction (the dbwriter runs jobs inside its pgx.Tx).
type DBTX = dbgen.DBTX

// queryTimeout bounds one query or one Redis read.
const queryTimeout = 10 * time.Second

func toOpenSession(r dbgen.OpsessionOpenBySourceRow) OpenSession {
	return OpenSession{
		ID:         r.ID,
		UnitID:     r.UnitID,
		OperatorID: r.OperatorID,
		ShiftDate:  string(r.ShiftDate),
		ShiftCode:  shift.Code(r.ShiftCode),
		LoginAt:    r.LoginAt.Truncate(time.Millisecond).UTC(), // JS Date
		HmLogin:    r.HmLogin,
		Source:     r.Source,
	}
}

func openBySource(ctx context.Context, db dbgen.DBTX, source string) ([]OpenSession, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).OpsessionOpenBySource(ctx, source)
	if err != nil {
		return nil, fmt.Errorf("opsession: open %s sessions: %w", source, err)
	}
	out := make([]OpenSession, len(rows))
	for i, r := range rows {
		out[i] = toOpenSession(r)
	}
	return out, nil
}

func openOfUnitOrOperator(ctx context.Context, db dbgen.DBTX, unitID, operatorID string) ([]OpenSession, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).OpsessionOpenOfUnitOrOperator(ctx,
		dbgen.OpsessionOpenOfUnitOrOperatorParams{UnitID: unitID, OperatorID: operatorID})
	if err != nil {
		return nil, fmt.Errorf("opsession: open sessions of %s or %s: %w", unitID, operatorID, err)
	}
	out := make([]OpenSession, len(rows))
	for i, r := range rows {
		out[i] = toOpenSession(dbgen.OpsessionOpenBySourceRow(r))
	}
	return out, nil
}

// operatorName is the operator's full name; ok false when the operator does not exist.
func operatorName(ctx context.Context, db dbgen.DBTX, id string) (name string, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	name, err = dbgen.New(db).OpsessionOperatorName(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("opsession: operator %s: %w", id, err)
	}
	return name, true, nil
}

func sameSim(ctx context.Context, db dbgen.DBTX, p OpenSimParams) (id int64, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err = dbgen.New(db).OpsessionSameSim(ctx, dbgen.OpsessionSameSimParams{
		UnitID: p.UnitID, OperatorID: p.OperatorID, LoginAt: p.At,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("opsession: sim session of %s: %w", p.UnitID, err)
	}
	return id, true, nil
}

func insertSim(ctx context.Context, db dbgen.DBTX, p OpenSimParams, p2h []byte) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).OpsessionInsertSim(ctx, dbgen.OpsessionInsertSimParams{
		UnitID: p.UnitID, OperatorID: p.OperatorID, ShiftDate: pgnum.Date(p.ShiftDate), ShiftCode: string(p.ShiftCode),
		LoginAt: p.At, P2h: p2h,
	})
	if err != nil {
		return 0, fmt.Errorf("opsession: insert sim session of %s: %w", p.UnitID, err)
	}
	return id, nil
}

func latestOpenSim(ctx context.Context, db dbgen.DBTX, unitID, operatorID string) (*OpenSession, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).OpsessionLatestOpenSim(ctx,
		dbgen.OpsessionLatestOpenSimParams{UnitID: unitID, OperatorID: operatorID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no open sim session (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("opsession: open sim session of %s: %w", unitID, err)
	}
	s := toOpenSession(dbgen.OpsessionOpenBySourceRow(r))
	return &s, nil
}

// closeRow is the old closeSessionRow: only a row still open is touched; true when this call closed it.
func closeRow(ctx context.Context, db dbgen.DBTX, p CloseParams, summary []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := dbgen.New(db).OpsessionCloseRow(ctx, dbgen.OpsessionCloseRowParams{
		LogoutAt: &p.At, EndReason: &p.Reason, HmLogout: p.HM, HmLogoutSource: p.HMSource, Summary: summary,
		ID: p.Session.ID,
	})
	if err != nil {
		return false, fmt.Errorf("opsession: close session %d: %w", p.Session.ID, err)
	}
	return len(ids) > 0, nil
}

// unitKind is loader, hauler or support; an unknown unit is support.
func unitKind(ctx context.Context, db dbgen.DBTX, unitID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	kind, err := dbgen.New(db).OpsessionUnitKind(ctx,
		dbgen.OpsessionUnitKindParams{HaulerClasses: mining.HaulerClasses, UnitID: unitID})
	if errors.Is(err, pgx.ErrNoRows) {
		return kindSupport, nil
	}
	if err != nil {
		return "", fmt.Errorf("opsession: unit kind of %s: %w", unitID, err)
	}
	return kind, nil
}

func statusSeconds(ctx context.Context, db dbgen.DBTX, unitID string, from, to time.Time) ([]dbgen.OpsessionStatusSecondsRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).OpsessionStatusSeconds(ctx,
		dbgen.OpsessionStatusSecondsParams{ToAt: to, FromAt: from, UnitID: unitID})
	if err != nil {
		return nil, fmt.Errorf("opsession: status seconds of %s: %w", unitID, err)
	}
	return rows, nil
}

// production counts valid cycles per material: a hauler by cycle.unit_id, a loader by cycle.loader_unit_id.
func production(ctx context.Context, db dbgen.DBTX, kind, unitID string, from, to time.Time) ([]dbgen.OpsessionHaulerProductionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	var (
		rows []dbgen.OpsessionHaulerProductionRow
		err  error
	)
	if kind == kindHauler {
		rows, err = q.OpsessionHaulerProduction(ctx, dbgen.OpsessionHaulerProductionParams{UnitID: unitID, FromAt: from, ToAt: to})
	} else {
		var lr []dbgen.OpsessionLoaderProductionRow
		lr, err = q.OpsessionLoaderProduction(ctx, dbgen.OpsessionLoaderProductionParams{UnitID: &unitID, FromAt: from, ToAt: to})
		for _, r := range lr {
			rows = append(rows, dbgen.OpsessionHaulerProductionRow(r))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("opsession: production of %s: %w", unitID, err)
	}
	return rows, nil
}

// tabletSeenRaw reads tablet:seen:<id>; nil when the key is missing (old redis.get null).
func tabletSeenRaw(ctx context.Context, rdb redis.Cmdable, sessionID int64) (*string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	v, err := rdb.Get(ctx, realtime.KeyTabletSeen(sessionID)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil //nolint:nilnil // missing key (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("opsession: tablet seen of session %d: %w", sessionID, err)
	}
	return &v, nil
}
