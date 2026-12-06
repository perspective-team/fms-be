package alert

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Next is the status an alert moves to (the `next` argument of the old updateAlertStatus). NextNote only reads the
// alert (a note is written, the status stays).
type Next string

// The values of Next.
const (
	NextNote         Next = ""
	NextAcknowledged Next = "acknowledged"
	NextInProgress   Next = "in_progress"
	NextResolved     Next = "resolved"
	NextDismissed    Next = "dismissed"
)

// APIService is the alert part of the control room API: what the breakdown board and the alert routes share.
type APIService struct{ pool *pgxpool.Pool }

// NewAPIService returns an APIService on the pool.
func NewAPIService(pool *pgxpool.Pool) *APIService { return &APIService{pool: pool} }

// UpdateStatus is updateAlertStatus (M:alerts/alerts.repository.ts:81): the status change and its activity row in one
// transaction. Only an alert that is still open (open, acknowledged or in progress) may advance: a late ack or assign
// does not reopen a finished alert and a repeated resolve does not overwrite resolved_by. It returns nil when the alert
// does not exist or is already finished (no activity row is written then). With NextNote the alert is only read, so a
// note can be added to a finished alert. action is the activity row's action (acknowledged, assigned, note, ...).
func (s *APIService) UpdateStatus(ctx context.Context, id int64, next Next, action, actor string, at time.Time, note *string) (*Lite, error) {
	return updateStatus(ctx, s.pool, id, next, action, actor, at, note)
}
