package geofence

// SQL of the Site Editor geofences (A:modules/geofences/geofences.repository.ts and DB:repo/site-geo.ts), all sqlc
// (db/queries/geofence_editor.sql). Each function bounds its statement with queryTimeout inside the caller's
// transaction.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// nodeSnapMaxM is NODE_SNAP_MAX_M: how far a stop point may lie from the edge of its area (m).
const nodeSnapMaxM = 20

func q(db dbgen.DBTX) *dbgen.Queries { return dbgen.New(db) }

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("geofence: %s: %w", what, err)
}

// editorList is loadGeofences with every column the editor shows.
func editorList(ctx context.Context, db dbgen.DBTX) ([]dbgen.GeofenceEditorListRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := q(db).GeofenceEditorList(ctx)
	return rows, wrap("editor list", err)
}

// The rows and parameters the service passes on (only *repository.go files import dbgen).
type (
	editorRow    = dbgen.GeofenceEditorListRow
	insertParams = dbgen.GeofenceEditorInsertParams
	updateParams = dbgen.GeofenceEditorUpdateParams
	updatedRow   = dbgen.GeofenceEditorUpdateRow
)

// current is a locked row (findForUpdate); nil when there is none.
type current = dbgen.GeofenceEditorForUpdateRow

func findForUpdate(ctx context.Context, tx pgx.Tx, id string) (*current, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := q(tx).GeofenceEditorForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("find for update", err)
	}
	return &r, nil
}

func pinNode(ctx context.Context, tx pgx.Tx, id, nodeID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := q(tx).GeofenceEditorPinNode(ctx, dbgen.GeofenceEditorPinNodeParams{ID: id, NodeID: nodeID, MaxM: nodeSnapMaxM})
	return n > 0, wrap("pin node", err)
}

func unpinNode(ctx context.Context, tx pgx.Tx, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return wrap("unpin node", q(tx).GeofenceEditorUnpinNode(ctx, id))
}

// parentOf is the work area a destination box would belong to; nil when there is none.
func parentOf(ctx context.Context, tx pgx.Tx, id string) (*dbgen.GeofenceEditorParentOfRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := q(tx).GeofenceEditorParentOf(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("parent", err)
	}
	return &r, nil
}

func hasDestination(ctx context.Context, tx pgx.Tx, parentID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ok, err := q(tx).GeofenceEditorHasDestination(ctx, parentID)
	return ok, wrap("has destination", err)
}

// fitted is fitDestination's answer; Geometry nil when nothing is left. No parent row: nothing left, gap 0.
func fitDestination(ctx context.Context, tx pgx.Tx, geometry []byte, parentID string) (dbgen.GeofenceEditorFitDestinationRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := q(tx).GeofenceEditorFitDestination(ctx, dbgen.GeofenceEditorFitDestinationParams{ParentID: parentID, Geometry: string(geometry)})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.GeofenceEditorFitDestinationRow{}, nil
	}
	if string(r.Geometry) == jsonNull {
		r.Geometry = nil
	}
	return r, wrap("fit destination", err)
}

func reclipDestination(ctx context.Context, tx pgx.Tx, parentID string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return wrap("reclip destination", q(tx).GeofenceEditorReclipDestination(ctx, parentID))
}

func deactivateDestination(ctx context.Context, tx pgx.Tx, parentID string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return wrap("deactivate destination", q(tx).GeofenceEditorDeactivateDestination(ctx, parentID))
}

// activeFleetUsing is the name of the first active fleet that loads or dumps in the geofence ("" for none).
func activeFleetUsing(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	name, err := q(tx).GeofenceEditorActiveFleetUsing(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, wrap("active fleet", err)
}

// nextID is nextId: GF-RZ-01, GF-RZ-02, ... under the id lock.
func nextID(ctx context.Context, tx pgx.Tx, prefix string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := q(tx).GeofenceEditorLockIDs(ctx); err != nil {
		return "", wrap("lock ids", err)
	}
	n, err := q(tx).GeofenceEditorNextNumber(ctx, dbgen.GeofenceEditorNextNumberParams{
		Capture: "^" + prefix + `-(\d+)$`, Pattern: "^" + prefix + `-\d+$`,
	})
	if err != nil {
		return "", wrap("next id", err)
	}
	return fmt.Sprintf("%s-%02d", prefix, n), nil
}

func isValidPolygon(ctx context.Context, tx pgx.Tx, geometry []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ok, err := q(tx).GeofenceEditorIsValidPolygon(ctx, string(geometry))
	return ok, wrap("is valid polygon", err)
}

func materialExists(ctx context.Context, tx pgx.Tx, code string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ok, err := q(tx).GeofenceEditorMaterialExists(ctx, code)
	return ok, wrap("material exists", err)
}

func insert(ctx context.Context, tx pgx.Tx, p dbgen.GeofenceEditorInsertParams) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return wrap("insert", q(tx).GeofenceEditorInsert(ctx, p))
}

func update(ctx context.Context, tx pgx.Tx, p dbgen.GeofenceEditorUpdateParams) (*dbgen.GeofenceEditorUpdateRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := q(tx).GeofenceEditorUpdate(ctx, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("update", err)
	}
	return &r, nil
}

func isReferenced(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	used, err := q(tx).GeofenceEditorIsReferenced(ctx, id)
	return used, wrap("is referenced", err)
}

func remove(ctx context.Context, tx pgx.Tx, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return wrap("delete", q(tx).GeofenceEditorDelete(ctx, id))
}

// audit writes one audit_log row (entity geofence); data is marshalled as given.
func audit(ctx context.Context, tx pgx.Tx, actor, action, id string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return wrap("audit data", err)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return wrap("audit", q(tx).GeofenceEditorAudit(ctx, dbgen.GeofenceEditorAuditParams{Actor: actor, Action: action, EntityID: id, Data: raw}))
}

// fillGeofenceNode stores the nearest road node as the stop point of a loading or dumping area (inside the polygon or
// at most nodeSnapMaxM away; none: NULL) and returns it. Other types are not touched (nil).
func fillGeofenceNode(ctx context.Context, tx pgx.Tx, id string) (*string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	typ, err := q(tx).GeofenceEditorTypeOf(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && typ != typeLoading && typ != typeDumping) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("type of", err)
	}
	want := "loading_point"
	if typ == typeDumping {
		want = "dump_point"
	}
	var node *string
	best, err := q(tx).GeofenceEditorBestNode(ctx, dbgen.GeofenceEditorBestNodeParams{GeofenceID: id, MaxM: nodeSnapMaxM, Want: want})
	switch {
	case err == nil:
		node = &best
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, wrap("best node", err)
	}
	return node, wrap("set node", q(tx).GeofenceEditorSetNode(ctx, dbgen.GeofenceEditorSetNodeParams{NodeID: node, ID: id}))
}

// destinationIDFor is destinationIdFor: GF-LZ-01 gets GF-DS-LZ-01 (`slice(3)`; ids are ASCII by the schema).
func destinationIDFor(parentID string) string {
	if len(parentID) < len("GF-") {
		return "GF-DS-"
	}
	return "GF-DS-" + parentID[3:]
}

// upsertDestinationBox makes or reshapes the destination box of a work area from fms_destination_box; nil when the
// formula gives no box (no road crosses the area), the old box then stays.
func upsertDestinationBox(ctx context.Context, tx pgx.Tx, parentID string) (*string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := q(tx).GeofenceEditorUpsertDestination(ctx, dbgen.GeofenceEditorUpsertDestinationParams{
		ID: destinationIDFor(parentID), ParentID: parentID,
	})
	if err != nil || len(ids) == 0 {
		return nil, wrap("upsert destination", err)
	}
	return &ids[0], nil
}

// itoa is String(n) of a count in a message.
func itoa(n int) string { return strconv.Itoa(n) }
