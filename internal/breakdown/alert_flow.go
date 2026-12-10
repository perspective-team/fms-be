package breakdown

import (
	"context"
	"errors"

	"github.com/perspective-team/fms-be/internal/alert"
)

// alertFlow is what the alert actions use of the breakdown service (M:alerts/alerts.service.ts breakdownAction). The alert
// package cannot import this one (this one writes alerts), so it asks for the interface alert.BreakdownFlow.
type alertFlow struct{ s *Service }

// ForAlerts returns the breakdown side of the alert actions.
func (s *Service) ForAlerts() alert.BreakdownFlow { return alertFlow{s} }

// State is getBreakdown(id): nil when there is no such breakdown.
func (f alertFlow) State(ctx context.Context, id int64) (*alert.BreakdownState, error) {
	b, err := f.s.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &alert.BreakdownState{Status: b.Status, AssignedTo: b.AssignedTo}, nil
}

// Acknowledge is `breakdowns.update(id, { action: 'acknowledge' }, actor)`.
func (f alertFlow) Acknowledge(ctx context.Context, id int64, actor string) error {
	_, err := f.s.Update(ctx, id, UpdateInput{Action: ActionAcknowledge}, actor)
	return err
}

// Dispatch is `breakdowns.update(id, { action: 'dispatch', assignee }, actor)`.
func (f alertFlow) Dispatch(ctx context.Context, id int64, assignee, actor string) error {
	_, err := f.s.Update(ctx, id, UpdateInput{Action: ActionDispatch, Assignee: assignee}, actor)
	return err
}

// Resolve is `breakdowns.update(id, { action: 'resolve', note }, actor)`; the note of a resolve is ignored, as in Update.
func (f alertFlow) Resolve(ctx context.Context, id int64, actor string) error {
	_, err := f.s.Update(ctx, id, UpdateInput{Action: ActionResolve}, actor)
	return err
}
