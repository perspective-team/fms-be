package alert

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

const (
	// queryTimeout bounds one call (a few statements on one connection).
	queryTimeout = 10 * time.Second
	defaultActor = "system"
	emptyPayload = "{}"
)

// row is the column set every alert query returns. The sqlc row types of the four queries have exactly these
// fields, so they convert to row directly; lon and lat are float64 or nil (see db/queries/alert.sql).
type row struct {
	ID            int64
	Type          string
	Severity      string
	UnitID        *string
	Title         string
	Message       *string
	LocationLabel *string
	Status        string
	CreatedAt     time.Time
	TargetRoles   []string
	Lon           any
	Lat           any
}

func toLite(r row) (Lite, error) {
	lon, err := coord(r.Lon)
	if err != nil {
		return Lite{}, err
	}
	lat, err := coord(r.Lat)
	if err != nil {
		return Lite{}, err
	}
	roles := r.TargetRoles
	if roles == nil {
		roles = []string{}
	}
	return Lite{
		ID: r.ID, Type: r.Type, Severity: r.Severity, UnitID: r.UnitID, Title: r.Title, Message: r.Message,
		LocationLabel: r.LocationLabel, Status: r.Status, CreatedAt: jsjson.Time(r.CreatedAt), TargetRoles: roles,
		Lat: lat, Lon: lon,
	}, nil
}

func coord(v any) (*jsjson.Num, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case float64:
		n := jsjson.Num(x)
		return &n, nil
	default:
		return nil, fmt.Errorf("alert: coordinate is %T, want float64", v)
	}
}

// lites converts rows to a non-nil slice (it encodes as [] not null).
func lites[R dbgen.ResolveAlertsByRefRow | dbgen.ResolveOpenAlertsRow](rows []R) ([]Lite, error) {
	out := make([]Lite, len(rows))
	for i, r := range rows {
		l, err := toLite(row(r))
		if err != nil {
			return nil, err
		}
		out[i] = l
	}
	return out, nil
}

// Insert writes the alert and its 'created' activity row and returns the alert as published. db must be a pool,
// connection or transaction; the worker runs it inside the dbwriter transaction, so a failure aborts the batch.
func Insert(ctx context.Context, db dbgen.DBTX, a New) (Lite, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return insert(ctx, dbgen.New(db), a)
}

func insert(ctx context.Context, q *dbgen.Queries, a New) (Lite, error) {
	at := a.CreatedAt.Truncate(time.Millisecond)
	roles := a.TargetRoles
	if roles == nil {
		roles = []string{}
	}
	payload := a.Payload
	if payload == nil {
		payload = json.RawMessage(emptyPayload)
	}
	r, err := q.InsertAlert(ctx, dbgen.InsertAlertParams{
		Type: a.Type, Severity: a.Severity, UnitID: a.UnitID, RefTable: a.RefTable, RefID: a.RefID, Title: a.Title,
		Message: a.Message, LocationLabel: a.LocationLabel, Lon: a.Lon, Lat: a.Lat, TargetRoles: roles,
		CreatedAt: at, Payload: payload,
	})
	if err != nil {
		return Lite{}, fmt.Errorf("alert: insert: %w", err)
	}
	actor := a.Actor
	if actor == "" {
		actor = defaultActor
	}
	if err := q.InsertAlertCreated(ctx, dbgen.InsertAlertCreatedParams{AlertID: r.ID, Ts: at, Actor: actor}); err != nil {
		return Lite{}, fmt.Errorf("alert: insert activity: %w", err)
	}
	return toLite(row(r))
}

// InsertOnce is Insert for alerts that have no event table of their own (fatigue, left dump loaded): a replayed
// batch must not duplicate them, so the key is type, unit and created_at. It returns nil when the key exists.
// Safe because the dbwriter runs jobs one at a time.
func InsertOnce(ctx context.Context, db dbgen.DBTX, a New) (*Lite, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	dup, err := q.AlertExists(ctx, dbgen.AlertExistsParams{
		Type: a.Type, UnitID: a.UnitID, CreatedAt: a.CreatedAt.Truncate(time.Millisecond),
	})
	if err != nil {
		return nil, fmt.Errorf("alert: check duplicate: %w", err)
	}
	if dup {
		return nil, nil
	}
	l, err := insert(ctx, q, a)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// ResolveByRef closes the open alerts of a referenced row (for example a finished breakdown), ordered by id.
// An actor that is not an app user is kept in the activity row, while resolved_by stays NULL.
func ResolveByRef(ctx context.Context, db dbgen.DBTX, refTable string, refID int64, at time.Time, actor string) ([]Lite, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).ResolveAlertsByRef(ctx, dbgen.ResolveAlertsByRefParams{
		At: at.Truncate(time.Millisecond), Actor: actor, RefTable: refTable, RefID: refID,
	})
	if err != nil {
		return nil, fmt.Errorf("alert: resolve by ref %s %d: %w", refTable, refID, err)
	}
	return lites(rows)
}

// ResolveOpen closes the open alerts of one type for a unit (for example offline, when data returns), ordered by id.
// The activity row is written by "system" with the note.
func ResolveOpen(ctx context.Context, db dbgen.DBTX, unitID, alertType string, at time.Time, note string) ([]Lite, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).ResolveOpenAlerts(ctx, dbgen.ResolveOpenAlertsParams{
		At: at.Truncate(time.Millisecond), UnitID: unitID, Type: alertType, Note: note,
	})
	if err != nil {
		return nil, fmt.Errorf("alert: resolve open %s of %s: %w", alertType, unitID, err)
	}
	return lites(rows)
}
