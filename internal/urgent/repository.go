// Package urgent is the request material (an emergency processor) of DB:repo/urgent.ts: what each request reached
// since it was switched on, and the worker's close once its target is met. The geofence list and the worker share it.
package urgent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
)

const queryTimeout = 5 * time.Second

// Progress is urgentProgress: valid trips and volume dumped in each request since props.urgentSince, one query for
// every id (a geofence without urgentSince gets zero, an unknown id is missing from the map).
func Progress(ctx context.Context, db dbgen.DBTX, ids []string) (map[string]mining.UrgentProgress, error) {
	out := map[string]mining.UrgentProgress{}
	if len(ids) == 0 {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).UrgentProgress(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("urgent: progress: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = mining.UrgentProgress{Rit: int64(r.Rit), Volume: r.Volume}
	}
	return out, nil
}

// Closed is what CloseIfTargetMet answers when it switched a request off.
type Closed struct {
	ID, Name string
	Target   mining.UrgentTarget
	Progress mining.UrgentProgress
}

// CloseIfTargetMet is closeUrgentIfTargetMet, called by the worker after a trip reached this processor: when it is an
// active request material with a target that is met, it is switched off (props.closedBy 'target'), audited, and
// returned. Otherwise nil. The UPDATE is conditional on is_active, so two trips at once do not close it twice.
func CloseIfTargetMet(ctx context.Context, db dbgen.DBTX, geofenceID string, closedAt time.Time) (*Closed, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	g, err := q.UrgentOpen(ctx, geofenceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("urgent: open %s: %w", geofenceID, err)
	}
	var props map[string]json.RawMessage
	if json.Unmarshal(g.Props, &props) != nil {
		return nil, nil
	}
	target := mining.ParseUrgentTarget(props["target"])
	if target == nil {
		return nil, nil
	}
	prog, err := Progress(ctx, db, []string{g.ID})
	if err != nil {
		return nil, err
	}
	done := prog[g.ID]
	if !mining.UrgentTargetMet(*target, done) {
		return nil, nil
	}
	closed, err := json.Marshal(struct {
		ClosedBy string `json:"closedBy"`
		ClosedAt string `json:"closedAt"`
	}{"target", jsjson.ISO(closedAt)})
	if err != nil {
		return nil, err
	}
	if _, err := q.UrgentClose(ctx, dbgen.UrgentCloseParams{Closed: closed, ID: g.ID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("urgent: close %s: %w", g.ID, err)
	}
	data, err := json.Marshal(struct {
		Fields   []string              `json:"fields"`
		ClosedBy string                `json:"closedBy"`
		Target   mining.UrgentTarget   `json:"target"`
		Progress mining.UrgentProgress `json:"progress"`
	}{[]string{"isActive"}, "target", *target, done})
	if err != nil {
		return nil, err
	}
	if err := q.UrgentAudit(ctx, dbgen.UrgentAuditParams{EntityID: g.ID, Data: data}); err != nil {
		return nil, fmt.Errorf("urgent: audit %s: %w", g.ID, err)
	}
	return &Closed{ID: g.ID, Name: g.Name, Target: *target, Progress: done}, nil
}
