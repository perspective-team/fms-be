package material

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
)

// dbtx is what the repository functions run on: the pool or a transaction. The service files use this name, so only
// this file imports dbgen.
type dbtx = dbgen.DBTX

// payloadRow is one row of model_payload.
type payloadRow struct {
	ModelID, MaterialCode string
	Payload               float64
}

// Usage is MaterialUsage (S:material.ts:90): where a material is used. Targets counts shift_target rows plus 1 when the
// code is a key of the Pengaturan `targets` override.
type Usage struct {
	Fleets         int32
	ActiveFleetIDs []string
	Geofences      int32
	Cycles         int32
	Cycles30d      int32
	Targets        int32
}

// zeroUsage is the old ZERO: the usage of a code that has no row in the usage query.
var zeroUsage = Usage{ActiveFleetIDs: []string{}}

func usageOfRow(r dbgen.MaterialAdminUsageRow) Usage {
	ids := r.ActiveFleetIds
	if ids == nil {
		ids = []string{}
	}
	return Usage{
		Fleets: r.Fleets, ActiveFleetIDs: ids, Geofences: r.Geofences, Cycles: r.Cycles, Cycles30d: r.Cycles30d,
		Targets: r.Targets,
	}
}

// usageByCode is materialUsage (DB:materials.ts:38) for every material, keyed by code.
func usageByCode(ctx context.Context, db dbgen.DBTX, since time.Time) (map[string]Usage, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).MaterialAdminUsage(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("material: usage: %w", err)
	}
	out := make(map[string]Usage, len(rows))
	for _, r := range rows {
		out[r.Code] = usageOfRow(r)
	}
	return out, nil
}

// usageOf is the usage of one material (M:materials.repository.ts:98): cycles30d is not used for a lock, so the
// query runs from the epoch. A code without a row gives zeroUsage.
func usageOf(ctx context.Context, db dbgen.DBTX, code string) (Usage, error) {
	all, err := usageByCode(ctx, db, time.UnixMilli(0))
	if err != nil {
		return Usage{}, err
	}
	if u, ok := all[code]; ok {
		return u, nil
	}
	return zeroUsage, nil
}

// modelPayloads is loadModelPayloads (DB:materials.ts:30): the rows ordered by model, material order, code.
func modelPayloads(ctx context.Context, db dbgen.DBTX) ([]payloadRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).MaterialAdminModelPayloads(ctx)
	if err != nil {
		return nil, fmt.Errorf("material: model payloads: %w", err)
	}
	out := make([]payloadRow, len(rows))
	for i, r := range rows {
		out[i] = payloadRow{ModelID: r.ModelID, MaterialCode: r.MaterialCode, Payload: r.Payload}
	}
	return out, nil
}

// truckModels is the hauler models (M:materials.repository.ts:19), never nil.
func truckModels(ctx context.Context, db dbgen.DBTX) ([]MaterialTruckModelDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).MaterialAdminTruckModels(ctx, mining.HaulerClasses)
	if err != nil {
		return nil, fmt.Errorf("material: truck models: %w", err)
	}
	out := make([]MaterialTruckModelDTO, len(rows))
	for i, r := range rows {
		out[i] = MaterialTruckModelDTO{ID: r.ID, Brand: r.Brand, Model: r.Model}
	}
	return out, nil
}

// materialRow is a locked row of material (MaterialRow, DB:materials.ts:6).
type materialRow = dbgen.MaterialAdminFindForUpdateRow

// findForUpdate locks and returns the material; found is false when there is none (M:materials.repository.ts:23).
func findForUpdate(ctx context.Context, tx dbgen.DBTX, code string) (row materialRow, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	row, err = dbgen.New(tx).MaterialAdminFindForUpdate(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, fmt.Errorf("material: find %s: %w", code, err)
	}
	return row, true, nil
}

func exists(ctx context.Context, tx dbgen.DBTX, code string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ok, err := dbgen.New(tx).MaterialAdminExists(ctx, code)
	if err != nil {
		return false, fmt.Errorf("material: exists %s: %w", code, err)
	}
	return ok, nil
}

func insert(ctx context.Context, tx dbgen.DBTX, m CreateInput, actor string, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(tx).MaterialAdminInsert(ctx, dbgen.MaterialAdminInsertParams{
		Code: m.Code, Name: m.Name, Kind: m.Kind, Unit: m.Unit, DensityTPerBcm: m.DensityTPerBcm, Color: m.Color,
		Sort: m.Sort, IsActive: m.IsActive, UpdatedAt: &at, UpdatedBy: &actor,
	})
	if err != nil {
		return fmt.Errorf("material: insert %s: %w", m.Code, err)
	}
	return nil
}

// update writes the row with the patch laid over it (M:materials.repository.ts:43): `patch.x ?? row.x` for every
// field but the density, where a given value, null included, wins.
func update(ctx context.Context, tx dbgen.DBTX, code string, row materialRow, p PatchInput, actor string, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	arg := dbgen.MaterialAdminUpdateParams{
		Code: code, Name: row.Name, Kind: row.Kind, Unit: row.Unit, DensityTPerBcm: row.DensityTPerBcm, Color: row.Color,
		Sort: row.Sort, IsActive: row.IsActive, UpdatedAt: &at, UpdatedBy: &actor,
	}
	if p.Name != nil {
		arg.Name = *p.Name
	}
	if p.Kind != nil {
		arg.Kind = *p.Kind
	}
	if p.Unit != nil {
		arg.Unit = *p.Unit
	}
	if p.DensitySet {
		arg.DensityTPerBcm = p.Density
	}
	if p.Color != nil {
		arg.Color = *p.Color
	}
	if p.Sort != nil {
		arg.Sort = *p.Sort
	}
	if p.IsActive != nil {
		arg.IsActive = *p.IsActive
	}
	if err := dbgen.New(tx).MaterialAdminUpdate(ctx, arg); err != nil {
		return fmt.Errorf("material: update %s: %w", code, err)
	}
	return nil
}

// replacePayloads swaps the whole payload table of the material for the new list (M:materials.repository.ts:62).
func replacePayloads(ctx context.Context, tx dbgen.DBTX, code string, list []PayloadInput) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(tx)
	if err := q.MaterialAdminDeletePayloads(ctx, code); err != nil {
		return fmt.Errorf("material: clear payloads of %s: %w", code, err)
	}
	if len(list) == 0 {
		return nil
	}
	ids := make([]string, len(list))
	payloads := make([]float64, len(list))
	for i, p := range list {
		ids[i], payloads[i] = p.ModelID, p.Payload
	}
	err := q.MaterialAdminInsertPayloads(ctx, dbgen.MaterialAdminInsertPayloadsParams{ModelIds: ids, Code: code, Payloads: payloads})
	if err != nil {
		return fmt.Errorf("material: payloads of %s: %w", code, err)
	}
	return nil
}

// removeMaterial deletes the payloads, then the material (M:materials.repository.ts:84). A row that still references the
// material (cycle, fleet, geofence, target) fails the second delete with a foreign key error.
func removeMaterial(ctx context.Context, tx dbgen.DBTX, code string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(tx)
	if err := q.MaterialAdminDeletePayloads(ctx, code); err != nil {
		return fmt.Errorf("material: clear payloads of %s: %w", code, err)
	}
	if err := q.MaterialAdminDelete(ctx, code); err != nil {
		return fmt.Errorf("material: delete %s: %w", code, err)
	}
	return nil
}

// modelsWithPayload is the model ids that have at least one payload (M:materials.repository.ts:107).
func modelsWithPayload(ctx context.Context, tx dbgen.DBTX) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := dbgen.New(tx).MaterialAdminModelsWithPayload(ctx)
	if err != nil {
		return nil, fmt.Errorf("material: models with payload: %w", err)
	}
	return ids, nil
}

// audit writes the audit_log row of a change (M:materials.repository.ts:117).
func audit(ctx context.Context, tx dbgen.DBTX, actor, action, code string, data any) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("material: audit data: %w", err)
	}
	err = dbgen.New(tx).MaterialAdminAudit(ctx, dbgen.MaterialAdminAuditParams{Actor: &actor, Action: action, EntityID: &code, Data: raw})
	if err != nil {
		return fmt.Errorf("material: audit %s: %w", code, err)
	}
	return nil
}
