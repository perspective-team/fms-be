package master

// SQL of the Master Data editor (M:master/master.repository.ts, the write half and the overview reads). This and
// repository.go are the only files of the package that import dbgen; the service files use the aliases below.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// dbtx is what the repository functions run on: the pool or a transaction.
type dbtx = dbgen.DBTX

// Row types of the overview and the lists, as the queries give them.
type (
	delayCodeRow    = dbgen.MasterAdminDelayCodesRow
	operatorRow     = dbgen.MasterAdminOperatorsRow
	unitDetailRow   = dbgen.MasterAdminUnitsDetailRow
	operatorDetail  = dbgen.MasterAdminOperatorsDetailRow
	modelRow        = dbgen.MasterAdminEquipmentModelsRow
	delayDetailRow  = dbgen.MasterAdminDelayCodesDetailRow
	quickMessageRow = dbgen.QuickMessage
	roadRow         = dbgen.MasterAdminRoadsDetailRow
	geofenceRow     = dbgen.MasterAdminGeofencesDetailRow
)

// timed runs one statement bounded by queryTimeout.
func timed[T any](ctx context.Context, what string, fn func(ctx context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	v, err := fn(ctx)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("master: %s: %w", what, err)
	}
	return v, nil
}

// found turns pgx.ErrNoRows into ok = false.
func found[T any](v T, err error) (T, bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		var zero T
		return zero, false, nil
	}
	return v, err == nil, err
}

func delayCodes(ctx context.Context, db dbtx) ([]delayCodeRow, error) {
	return timed(ctx, "delay codes", dbgen.New(db).MasterAdminDelayCodes)
}

func operators(ctx context.Context, db dbtx) ([]operatorRow, error) {
	return timed(ctx, "operators", dbgen.New(db).MasterAdminOperators)
}

func unitsDetail(ctx context.Context, db dbtx) ([]unitDetailRow, error) {
	return timed(ctx, "units", dbgen.New(db).MasterAdminUnitsDetail)
}

func operatorsDetail(ctx context.Context, db dbtx) ([]operatorDetail, error) {
	return timed(ctx, "operators detail", dbgen.New(db).MasterAdminOperatorsDetail)
}

func equipmentModels(ctx context.Context, db dbtx) ([]modelRow, error) {
	return timed(ctx, "models", dbgen.New(db).MasterAdminEquipmentModels)
}

func delayCodesDetail(ctx context.Context, db dbtx) ([]delayDetailRow, error) {
	return timed(ctx, "delay codes detail", dbgen.New(db).MasterAdminDelayCodesDetail)
}

func quickMessages(ctx context.Context, db dbtx) ([]quickMessageRow, error) {
	return timed(ctx, "quick messages", dbgen.New(db).MasterAdminQuickMessages)
}

func roadsDetail(ctx context.Context, db dbtx) ([]roadRow, error) {
	return timed(ctx, "roads", dbgen.New(db).MasterAdminRoadsDetail)
}

func geofencesDetail(ctx context.Context, db dbtx) ([]geofenceRow, error) {
	return timed(ctx, "geofences", dbgen.New(db).MasterAdminGeofencesDetail)
}

// ---- write side ----

// modelClass is the class of an equipment model; ok is false for an unknown model.
func modelClass(ctx context.Context, db dbtx, modelID string) (cls string, ok bool, err error) {
	return found(timed(ctx, "model "+modelID, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminModelClass(ctx, modelID)
	}))
}

// exists asks whether the key of the entity (unit, operator, delay_code, quick_message) is taken.
func exists(ctx context.Context, db dbtx, entity, key string) (bool, error) {
	q := dbgen.New(db)
	fn := map[string]func(context.Context, string) (bool, error){
		entityUnit: q.MasterAdminUnitExists, entityOperator: q.MasterAdminOperatorExists,
		entityDelay: q.MasterAdminDelayCodeExists, entityQuick: q.MasterAdminQuickMessageExists,
	}[entity]
	return timed(ctx, "exists "+key, func(ctx context.Context) (bool, error) { return fn(ctx, key) })
}

// lockVersion is the updated_at of a unit or operator row, locked until the transaction ends; ok is false when the row
// does not exist.
func lockVersion(ctx context.Context, db dbtx, entity, id string) (at time.Time, ok bool, err error) {
	q := dbgen.New(db)
	fn := q.MasterAdminLockUnitVersion
	if entity == entityOperator {
		fn = q.MasterAdminLockOperatorVersion
	}
	return found(timed(ctx, "lock "+id, func(ctx context.Context) (time.Time, error) { return fn(ctx, id) }))
}

func unitConversation(ctx context.Context, db dbtx, unitID string) error {
	_, err := timed(ctx, "conversation of "+unitID, func(ctx context.Context) (struct{}, error) {
		id := "unit:" + unitID
		return struct{}{}, dbgen.New(db).MasterAdminUnitConversation(ctx, dbgen.MasterAdminUnitConversationParams{ID: id, UnitID: &unitID})
	})
	return err
}

func devicesJSON(u UnitInput) ([]byte, error) { return json.Marshal(devicesOf(u)) }

// insertUnit adds the unit, and its chat conversation when it has a tablet (the seed makes one for such a unit).
func insertUnit(ctx context.Context, db dbtx, u UnitInput, cls string, loader bool) error {
	devices, err := devicesJSON(u)
	if err != nil {
		return fmt.Errorf("master: devices of %s: %w", u.ID, err)
	}
	group := haulGroup(u)
	var role *string
	if loader {
		l := roleLoader
		role = &l
	}
	_, err = timed(ctx, "insert unit "+u.ID, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, dbgen.New(db).MasterAdminInsertUnit(ctx, dbgen.MasterAdminInsertUnitParams{
			ID: u.ID, ModelID: u.ModelID, Class: cls, Year: u.Year, HmStart: u.HmStart, Role: role, Devices: devices, IsActive: u.IsActive,
			HaulGroup: group,
		})
	})
	if err != nil {
		return err
	}
	if u.Tablet != nil && *u.Tablet != "" {
		return unitConversation(ctx, db, u.ID)
	}
	return nil
}

// haulGroup is `haulGroup ?? null` of the input.
func haulGroup(u UnitInput) *string {
	if u.HaulGroup == nil {
		return nil
	}
	return *u.HaulGroup
}

// updateUnit writes the unit; the devices are merged into the old ones (other keys, like payload_source, stay). ok is
// false when there is no such unit.
func updateUnit(ctx context.Context, db dbtx, id string, u UnitInput, cls string) (bool, error) {
	devices, err := devicesJSON(u)
	if err != nil {
		return false, fmt.Errorf("master: devices of %s: %w", id, err)
	}
	group := haulGroup(u)
	_, ok, err := found(timed(ctx, "update unit "+id, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminUpdateUnit(ctx, dbgen.MasterAdminUpdateUnitParams{
			ID: id, ModelID: u.ModelID, Class: cls, Year: u.Year, HmStart: u.HmStart, Devices: devices, IsActive: u.IsActive,
			KeepHaulGroup: u.HaulGroup == nil, HaulGroup: group,
		})
	}))
	if err != nil || !ok {
		return false, err
	}
	if u.Tablet != nil && *u.Tablet != "" {
		return true, unitConversation(ctx, db, id)
	}
	return true, nil
}

// deleteUnit removes the unit with its empty conversations and its roster rows; any other history (the foreign keys)
// makes a statement fail with 23503. ok is false when there is no such unit.
func deleteUnit(ctx context.Context, db dbtx, id string) (bool, error) {
	q := dbgen.New(db)
	if _, err := timed(ctx, "conversations of "+id, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, q.MasterAdminDeleteUnitConversations(ctx, &id)
	}); err != nil {
		return false, err
	}
	if _, err := timed(ctx, "roster of "+id, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, q.MasterAdminDeleteUnitRoster(ctx, id)
	}); err != nil {
		return false, err
	}
	_, ok, err := found(timed(ctx, "delete unit "+id, func(ctx context.Context) (string, error) { return q.MasterAdminDeleteUnit(ctx, id) }))
	return ok, err
}

// activeFleetsOfLoader is the names of the active fleets that use the unit as their loader.
func activeFleetsOfLoader(ctx context.Context, db dbtx, unitID string) ([]string, error) {
	return timed(ctx, "fleets of "+unitID, func(ctx context.Context) ([]string, error) {
		return dbgen.New(db).MasterAdminActiveFleetsOfLoader(ctx, &unitID)
	})
}

// openSession is the open tablet session (no logout yet) of the unit or operator; ok is false when there is none.
func openSession(ctx context.Context, db dbtx, entity, id string) (unitID, operatorID string, ok bool, err error) {
	type pair struct{ unit, operator string }
	q := dbgen.New(db)
	p, ok, err := found(timed(ctx, "open session of "+id, func(ctx context.Context) (pair, error) {
		if entity == entityUnit {
			r, err := q.MasterAdminOpenSessionOfUnit(ctx, id)
			return pair{r.UnitID, r.OperatorID}, err
		}
		r, err := q.MasterAdminOpenSessionOfOperator(ctx, id)
		return pair{r.UnitID, r.OperatorID}, err
	}))
	return p.unit, p.operator, ok, err
}

func simperJSON(o OperatorInput) (json.RawMessage, error) {
	s := simperOf(o)
	if s == nil {
		return nil, nil
	}
	return json.Marshal(s)
}

func insertOperator(ctx context.Context, db dbtx, o OperatorInput, pinHash string) error {
	sp, err := simperJSON(o)
	if err != nil {
		return fmt.Errorf("master: simper of %s: %w", o.ID, err)
	}
	_, err = timed(ctx, "insert operator "+o.ID, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, dbgen.New(db).MasterAdminInsertOperator(ctx, dbgen.MasterAdminInsertOperatorParams{
			ID: o.ID, FullName: o.Name, EmployeeNo: o.EmployeeNo, Crew: o.Crew, Role: o.Role, Title: blankToNil(o.Title),
			Simper: sp, PinHash: &pinHash, IsActive: o.IsActive,
		})
	})
	return err
}

// updateOperator writes the operator; a nil pinHash keeps the old PIN, sim_profile is never touched. ok is false when
// there is no such operator.
func updateOperator(ctx context.Context, db dbtx, id string, o OperatorInput, pinHash *string) (bool, error) {
	sp, err := simperJSON(o)
	if err != nil {
		return false, fmt.Errorf("master: simper of %s: %w", id, err)
	}
	_, ok, err := found(timed(ctx, "update operator "+id, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminUpdateOperator(ctx, dbgen.MasterAdminUpdateOperatorParams{
			ID: id, FullName: o.Name, EmployeeNo: o.EmployeeNo, Crew: o.Crew, Role: o.Role, Title: blankToNil(o.Title),
			Simper: sp, PinHash: pinHash, IsActive: o.IsActive,
		})
	}))
	return ok, err
}

// blankToNil is `x || null`: an empty text is NULL.
func blankToNil(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

func deleteOperator(ctx context.Context, db dbtx, id string) (bool, error) {
	_, ok, err := found(timed(ctx, "delete operator "+id, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminDeleteOperator(ctx, id)
	}))
	return ok, err
}

func insertDelayCode(ctx context.Context, db dbtx, c DelayCodeInput) error {
	_, err := timed(ctx, "insert delay code "+c.Code, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, dbgen.New(db).MasterAdminInsertDelayCode(ctx, dbgen.MasterAdminInsertDelayCodeParams{
			Code: c.Code, Category: c.Category, Name: c.Name, Pinned: c.Pinned, IsActive: c.IsActive,
		})
	})
	return err
}

func updateDelayCode(ctx context.Context, db dbtx, code string, c DelayCodeInput) (bool, error) {
	_, ok, err := found(timed(ctx, "update delay code "+code, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminUpdateDelayCode(ctx, dbgen.MasterAdminUpdateDelayCodeParams{
			Code: code, Category: c.Category, Name: c.Name, Pinned: c.Pinned, IsActive: c.IsActive,
		})
	}))
	return ok, err
}

func deleteDelayCode(ctx context.Context, db dbtx, code string) (bool, error) {
	_, ok, err := found(timed(ctx, "delete delay code "+code, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminDeleteDelayCode(ctx, code)
	}))
	return ok, err
}

func insertQuickMessage(ctx context.Context, db dbtx, q QuickMessageInput) error {
	_, err := timed(ctx, "insert quick message "+q.Code, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, dbgen.New(db).MasterAdminInsertQuickMessage(ctx, dbgen.MasterAdminInsertQuickMessageParams{
			Code: q.Code, Kind: q.Kind, Text: q.Text, Sort: q.Sort, IsActive: q.IsActive,
		})
	})
	return err
}

func updateQuickMessage(ctx context.Context, db dbtx, code string, q QuickMessageInput) (bool, error) {
	_, ok, err := found(timed(ctx, "update quick message "+code, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminUpdateQuickMessage(ctx, dbgen.MasterAdminUpdateQuickMessageParams{
			Code: code, Kind: q.Kind, Text: q.Text, Sort: q.Sort, IsActive: q.IsActive,
		})
	}))
	return ok, err
}

func deleteQuickMessage(ctx context.Context, db dbtx, code string) (bool, error) {
	_, ok, err := found(timed(ctx, "delete quick message "+code, func(ctx context.Context) (string, error) {
		return dbgen.New(db).MasterAdminDeleteQuickMessage(ctx, code)
	}))
	return ok, err
}

// audit writes the audit_log row of a change.
func audit(ctx context.Context, db dbtx, actor, action, entity, id string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("master: audit data: %w", err)
	}
	_, err = timed(ctx, "audit "+action, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, dbgen.New(db).MasterAdminAudit(ctx, dbgen.MasterAdminAuditParams{
			Actor: &actor, Action: action, Entity: &entity, EntityID: &id, Data: raw,
		})
	})
	return err
}
