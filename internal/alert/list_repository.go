package alert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/report"
)

// ListQuery is listAlertsQuery after zod: the period, the csv filters as lists (empty is no filter), the unit, the old
// window in hours (0: not sent) and the row limit, defaults filled.
type ListQuery struct {
	Period                 report.PeriodQuery
	Status, Type, Severity []string
	Unit                   *string
	Hours, Limit           int
}

// window is the created_at range of a list.
type window struct{ from, to time.Time }

// openStatuses are the statuses of an alert that is not finished.
var openStatuses = []string{"open", string(NextAcknowledged), "in_progress"}

// onlyOpen: the "Terbuka" filter. An alert that is not finished always shows, whatever its age.
func onlyOpen(status []string) bool {
	return len(status) > 0 && !slices.ContainsFunc(status, func(s string) bool { return !slices.Contains(openStatuses, s) })
}

// activityEntry is one row of alert_activity.
type activityEntry struct {
	ID     int64
	Ts     time.Time
	Actor  *string
	Action string
	Note   *string
}

// detail is AlertDetail (M:alerts/alerts.repository.ts:9): the alert, what the drawer shows besides it, and its activity.
type detail struct {
	Lite
	RefTable       *string
	RefID          *int64
	Payload        json.RawMessage
	AcknowledgedAt *time.Time
	AcknowledgedBy *string
	ResolvedAt     *time.Time
	ResolvedBy     *string
	Activity       []activityEntry
}

// listRepository reads the alerts of the control room. The writes are in api_repository.go.
type listRepository struct{ pool *pgxpool.Pool }

func seesAll(role string) bool { return access.SeesAllAlerts(role) }

// list is listAlerts: the alerts created in the window (or the unfinished ones of any age, see onlyOpen), newest first,
// only those aimed at the role unless it sees all. The filter lists are never nil (a nil array is NULL in SQL, which would
// drop every row).
func (r listRepository) list(ctx context.Context, q ListQuery, role string, w window) ([]Lite, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(r.pool).AlertListRows(ctx, dbgen.AlertListRowsParams{
		AnyTime: onlyOpen(q.Status), Since: w.from, Until: w.to, SeesAll: seesAll(role), Role: role,
		Status: orEmpty(q.Status), Type: orEmpty(q.Type), Severity: orEmpty(q.Severity), Unit: q.Unit, RowLimit: int32(q.Limit), //nolint:gosec // 1 to 500
	})
	if err != nil {
		return nil, fmt.Errorf("alert: list: %w", err)
	}
	out := make([]Lite, len(rows))
	for i, x := range rows {
		if out[i], err = toLite(row(x)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// TopOpen is topOpen: the open alerts of the Sites overview the role may see, the ones created after freshFrom first, then
// critical, then the newest.
func TopOpen(ctx context.Context, pool *pgxpool.Pool, role string, freshFrom time.Time, limit int32) ([]Lite, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(pool).AlertListTopOpen(ctx, dbgen.AlertListTopOpenParams{
		SeesAll: seesAll(role), Role: role, FreshFrom: freshFrom, RowLimit: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("alert: top open: %w", err)
	}
	out := make([]Lite, len(rows))
	for i, x := range rows {
		if out[i], err = toLite(row(x)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// countOpen is countOpen: the open, acknowledged and in progress alerts the role may see.
func (r listRepository) countOpen(ctx context.Context, role string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(r.pool).AlertListCountOpen(ctx, dbgen.AlertListCountOpenParams{SeesAll: seesAll(role), Role: role})
	if err != nil {
		return 0, fmt.Errorf("alert: count open: %w", err)
	}
	return int(n), nil
}

// get is getAlert: nil when there is no such alert.
func (r listRepository) get(ctx context.Context, id int64) (*detail, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(r.pool)
	a, err := q.AlertListGet(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("alert: get %d: %w", id, err)
	}
	lite, err := toLite(row{
		ID: a.ID, Type: a.Type, Severity: a.Severity, UnitID: a.UnitID, Title: a.Title, Message: a.Message,
		LocationLabel: a.LocationLabel, Status: a.Status, CreatedAt: a.CreatedAt, TargetRoles: a.TargetRoles, Lon: a.Lon, Lat: a.Lat,
	})
	if err != nil {
		return nil, err
	}
	acts, err := q.AlertListActivity(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("alert: activity %d: %w", id, err)
	}
	d := &detail{
		Lite: lite, RefTable: a.RefTable, RefID: a.RefID, Payload: a.Payload, AcknowledgedAt: a.AcknowledgedAt,
		AcknowledgedBy: a.AcknowledgedBy, ResolvedAt: a.ResolvedAt, ResolvedBy: a.ResolvedBy,
		Activity: make([]activityEntry, len(acts)),
	}
	for i, x := range acts {
		d.Activity[i] = activityEntry(x)
	}
	return d, nil
}
