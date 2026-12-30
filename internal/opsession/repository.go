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

// Filter selects open sessions (old openSessions filter). UnitID and OperatorID are ORed, Source is ANDed with the
// result; an empty field is not set (the old call left it undefined).
type Filter struct {
	UnitID, OperatorID, Source string
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// OpenSessions lists the sessions without logout, oldest login first (old openSessions).
func OpenSessions(ctx context.Context, db DBTX, f Filter) ([]OpenSession, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).OpsessionOpen(ctx, dbgen.OpsessionOpenParams{
		UnitID: optional(f.UnitID), OperatorID: optional(f.OperatorID), Source: optional(f.Source),
	})
	if err != nil {
		return nil, fmt.Errorf("opsession: open sessions: %w", err)
	}
	out := make([]OpenSession, len(rows))
	for i, r := range rows {
		out[i] = toOpenSession(dbgen.OpsessionOpenBySourceRow(r))
	}
	return out, nil
}

// OperatorShiftRitase counts the valid cycles of one operator in one shift, the shift of the dump time
// (`cycle.shift_date/shift_code`, like the ritase of a unit). The tablet counts per operator and starts again every
// shift, the control room stays per unit (old operatorShiftRitase).
func OperatorShiftRitase(ctx context.Context, db DBTX, operatorID, shiftDate string, code shift.Code) (int32, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).OpsessionOperatorShiftRitase(ctx, dbgen.OpsessionOperatorShiftRitaseParams{
		ShiftDate: pgnum.Date(shiftDate), ShiftCode: string(code), OperatorID: operatorID,
	})
	if err != nil {
		return 0, fmt.Errorf("opsession: shift ritase of %s: %w", operatorID, err)
	}
	return n, nil
}

// Ritase are the trips the tablet shows: of one operator on the production day and in the shift, on any unit, and of the
// unit on the day.
type Ritase struct{ OperatorDay, OperatorShift, UnitDay int32 }

// TabletRitase counts them (old tabletRitase): day and shift are those of the dump time, so the day starts again with the
// day shift, not at midnight.
func TabletRitase(ctx context.Context, db DBTX, operatorID *string, unitID, shiftDate string, code shift.Code) (Ritase, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).OpsessionTabletRitase(ctx, dbgen.OpsessionTabletRitaseParams{
		OperatorID: operatorID, UnitID: unitID, ShiftDate: pgnum.Date(shiftDate), ShiftCode: string(code),
	})
	if err != nil {
		return Ritase{}, fmt.Errorf("opsession: tablet ritase of %s: %w", unitID, err)
	}
	return Ritase(r), nil
}

// FillMissingHmEnd gives the unit's last closed tablet session (not currentSessionID) the HM start of the next
// operator, when that session ended `replaced`, `timeout` or `shift_end` without an HM. A session of a shift the control
// room closed stays as it is. It returns the filled session
// id, nil when nothing needed filling (old fillMissingHmEnd).
func FillMissingHmEnd(ctx context.Context, db DBTX, unitID string, currentSessionID int64, hm float64) (*int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).OpsessionFillMissingHmEnd(ctx, dbgen.OpsessionFillMissingHmEndParams{
		Hm: hm, UnitID: unitID, CurrentSessionID: currentSessionID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nothing to fill (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("opsession: fill missing HM end of %s: %w", unitID, err)
	}
	return &id, nil
}

// LoginAt is the login time of a session; nil when the session does not exist (the part of the old sessionInfo
// that the assignment accept needs).
func LoginAt(ctx context.Context, db DBTX, sessionID int64) (*time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	t, err := dbgen.New(db).OpsessionLoginAt(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no such session (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("opsession: login time of session %d: %w", sessionID, err)
	}
	t = t.Truncate(time.Millisecond).UTC() // JS Date
	return &t, nil
}

// UnitKind is KindLoader, KindHauler or KindSupport; an unknown unit is support (old unitKind).
func UnitKind(ctx context.Context, db dbgen.DBTX, unitID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	kind, err := dbgen.New(db).OpsessionUnitKind(ctx,
		dbgen.OpsessionUnitKindParams{HaulerClasses: mining.HaulerClasses, UnitID: unitID})
	if errors.Is(err, pgx.ErrNoRows) {
		return KindSupport, nil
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
	if kind == KindHauler {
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
