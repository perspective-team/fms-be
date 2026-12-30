package unitcontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// SQL in db/queries/cutover.sql (UnitControl*).

type (
	dbtx      = dbgen.DBTX
	delayCode = dbgen.UnitControlDelayCodeRow
)

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("unitcontrol: %s: %w", what, err)
}

func unitActive(ctx context.Context, db dbtx, id string) (bool, error) {
	ok, err := dbgen.New(db).UnitControlUnitActive(ctx, id)
	return ok, wrap("unit", err)
}

// findDelayCode is delayCode: the zero row when there is no active code.
func findDelayCode(ctx context.Context, db dbtx, code string) (delayCode, error) {
	r, err := dbgen.New(db).UnitControlDelayCode(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return delayCode{}, nil
	}
	return r, wrap("delay code", err)
}

// setHM moves the HM offset of the unit and lowers the HM start of the operator who is logged in.
func setHM(ctx context.Context, tx dbtx, unitID string, hm, delta float64, at time.Time) error {
	q := dbgen.New(tx)
	if err := q.UnitControlSetHm(ctx, dbgen.UnitControlSetHmParams{Delta: delta, Hm: hm, At: at, ID: unitID}); err != nil {
		return wrap("set hm", err)
	}
	return wrap("hm login", q.UnitControlLowerHmLogin(ctx, dbgen.UnitControlLowerHmLoginParams{Delta: delta, Hm: hm, UnitID: unitID}))
}

// change is the data of the audit rows.
type change struct {
	From   any     `json:"from"`
	To     any     `json:"to"`
	Reason *string `json:"reason"`
}

func audit(ctx context.Context, db dbtx, actor, action, unitID string, c change) error {
	b, err := jsjson.Marshal(c)
	if err != nil {
		return wrap("audit "+action, err)
	}
	entity := "unit"
	return wrap("audit "+action, dbgen.New(db).MasterAdminAudit(ctx, dbgen.MasterAdminAuditParams{
		Actor: &actor, Action: action, Entity: &entity, EntityID: &unitID, Data: json.RawMessage(b),
	}))
}
