package alert

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// The alert actions of POST /api/alerts/{id}/{action}.
const (
	ActionAck     = "ack"
	ActionAssign  = "assign"
	ActionNote    = "note"
	ActionResolve = "resolve"
	ActionDismiss = "dismiss"
)

// Actions are the values of {action}, in the order of the old list.
var Actions = []string{ActionAck, ActionAssign, ActionNote, ActionResolve, ActionDismiss}

const (
	redisTimeout   = 5 * time.Second // one Redis call (the old code had none)
	refBreakdown   = "breakdown"     // alert.ref_table of a breakdown alert
	uiAlertUpdated = "alert_updated"
	statusDone     = "resolved"
	statusDropped  = "dismissed"
	// Breakdown stages (D:breakdown.ts BreakdownStage), in order.
	stageReported     = "reported"
	stageAcknowledged = "acknowledged"
	stageResolved     = "resolved"
)

// stageOrder is the `order` of breakdownAction: a stage can only move forward.
var stageOrder = []string{stageReported, stageAcknowledged, "mechanic_dispatched", "in_repair", stageResolved}

// mechanicAssignees is MECHANIC_ASSIGNEES (D:breakdown.ts:10): the only assignees a breakdown alert accepts.
var mechanicAssignees = []string{"LV-02", "Tim Workshop"}

// nextOf is NEW of the old service: the status each action moves the alert to (a note keeps it); actionOf is
// ACTION_LABEL, the action written to the activity.
var (
	nextOf = map[string]Next{
		ActionAck: NextAcknowledged, ActionAssign: NextInProgress, ActionNote: NextNote, ActionResolve: NextResolved, ActionDismiss: NextDismissed,
	}
	actionOf = map[string]string{
		ActionAck: "acknowledged", ActionAssign: "assigned", ActionNote: "note", ActionResolve: "resolved", ActionDismiss: "dismissed",
	}
)

// BreakdownState is what an alert action needs to know of the breakdown the alert belongs to.
type BreakdownState struct {
	Status     string
	AssignedTo *string
}

// BreakdownFlow is the part of the breakdown service the alert actions run through. The breakdown package imports this one
// (it writes alerts), so the alert service takes the breakdown side as an interface; breakdown.Service.ForAlerts is it.
type BreakdownFlow interface {
	// State is getBreakdown; nil when there is no such breakdown.
	State(ctx context.Context, id int64) (*BreakdownState, error)
	// Acknowledge, Dispatch and Resolve are breakdowns.update with the action `acknowledge`, `dispatch` and `resolve`.
	Acknowledge(ctx context.Context, id int64, actor string) error
	Dispatch(ctx context.Context, id int64, assignee, actor string) error
	Resolve(ctx context.Context, id int64, actor string) error
}

// ActionInput is alertActionSchema after zod: the trimmed note and assignee, nil when not given.
type ActionInput struct{ Note, Assignee *string }

// Service is the alert part of the control room: the list, the detail and the actions.
type Service struct {
	repo listRepository
	api  *APIService
	rdb  redis.Cmdable
	flow BreakdownFlow
}

// NewService returns a Service. flow is the breakdown side of the actions on a breakdown alert.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, flow BreakdownFlow) *Service {
	return &Service{repo: listRepository{pool}, api: NewAPIService(pool), rdb: rdb, flow: flow}
}

// listWindow is alertWindow: hours back from now when sent, else the report period (production days).
func listWindow(ctx context.Context, q ListQuery, now time.Time) window {
	if q.Hours > 0 {
		return window{now.Add(-time.Duration(q.Hours) * time.Hour), now}
	}
	p := report.ResolvePeriod(ctx, q.Period, now, sitestate.From(ctx).Calendar)
	return window{p.From, p.To}
}

// List is list: the alerts of the window and the number of open ones, for the role.
func (s *Service) List(ctx context.Context, q ListQuery, role string) (AlertListDTO, error) {
	items, err := s.repo.list(ctx, q, role, listWindow(ctx, q, siteclock.Now(ctx, s.rdb)))
	if err != nil {
		return AlertListDTO{}, err
	}
	open, err := s.repo.countOpen(ctx, role)
	if err != nil {
		return AlertListDTO{}, err
	}
	out := AlertListDTO{Items: make([]AlertItemDTO, len(items)), Open: open}
	for i, l := range items {
		out.Items[i] = itemDTO(l)
	}
	return out, nil
}

// Detail is detail: 404 for an alert that does not exist or is not aimed at the role. A breakdown alert also carries the
// stage and mechanic of its breakdown.
func (s *Service) Detail(ctx context.Context, id int64, role string) (AlertDetailDTO, error) {
	d, b, err := s.load(ctx, id, role)
	if err != nil {
		return AlertDetailDTO{}, err
	}
	return detailDTO(*d, b), nil
}

func (s *Service) load(ctx context.Context, id int64, role string) (*detail, *BreakdownState, error) {
	d, err := s.repo.get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if d == nil || !access.AlertVisibleTo(d.TargetRoles, role) {
		return nil, nil, apperr.NotFound(ctx, "Alert")
	}
	var b *BreakdownState
	if id := d.breakdownRef(); id != 0 {
		if b, err = s.flow.State(ctx, id); err != nil {
			return nil, nil, err
		}
	}
	return d, b, nil
}

// Act is act: acknowledge, assign, note, resolve or dismiss an alert. A breakdown alert is acknowledged, assigned and
// resolved through the breakdown flow, which moves the alert too. The same resolve or dismiss sent twice gets the same answer.
func (s *Service) Act(ctx context.Context, id int64, kind string, in ActionInput, userID, role string) (AlertDetailDTO, error) {
	existing, existingBreakdown, err := s.load(ctx, id, role)
	if err != nil {
		return AlertDetailDTO{}, err
	}
	if err := refuse(ctx, kind, in, existing.Status); err != nil {
		return AlertDetailDTO{}, err
	}
	if breakdownID := existing.breakdownRef(); breakdownID != 0 && (kind == ActionAck || kind == ActionAssign || kind == ActionResolve) {
		done, err := s.breakdownAction(ctx, breakdownID, kind, in, userID)
		if err != nil {
			return AlertDetailDTO{}, err
		}
		if done {
			return s.Detail(ctx, id, role)
		}
	}
	if repeated(kind, existing.Status) {
		return detailDTO(*existing, existingBreakdown), nil // `existing` as read at the start, like the old code
	}
	updated, err := s.api.UpdateStatus(ctx, id, nextOf[kind], actionOf[kind], userID, siteclock.Now(ctx, s.rdb), activityNote(kind, in))
	if err != nil {
		return AlertDetailDTO{}, err
	}
	if updated == nil { // finished by someone else since it was read
		return AlertDetailDTO{}, apperr.Conflict(i18n.Tr(ctx, msgFinished))
	}
	if err := s.publish(ctx, updated); err != nil {
		return AlertDetailDTO{}, err
	}
	return s.Detail(ctx, id, role)
}

const msgFinished = "Alert ini sudah selesai. Buka alert lain atau tambahkan catatan saja."

// repeated is a resolve of a resolved alert or a dismiss of a dismissed one (a double tap, a lost answer): the same answer.
func repeated(kind, status string) bool {
	return (kind == ActionResolve && status == statusDone) || (kind == ActionDismiss && status == statusDropped)
}

// breakdownRef is the id of the breakdown the alert belongs to, 0 when it is not a breakdown alert (`refTable === 'breakdown'
// && refId`).
func (d *detail) breakdownRef() int64 {
	if d.RefTable != nil && *d.RefTable == refBreakdown && d.RefID != nil {
		return *d.RefID
	}
	return 0
}

// refuse is the checks of act before any write: ack and assign of a finished alert are 409 (before the other checks), a
// note needs text and an assignment needs an assignee (400).
func refuse(ctx context.Context, kind string, in ActionInput, status string) error {
	switch {
	case (kind == ActionAck || kind == ActionAssign) && (status == statusDone || status == statusDropped):
		return apperr.Conflict(i18n.Tr(ctx, msgFinished))
	case kind == ActionNote && empty(in.Note):
		return apperr.BadRequest(i18n.Tr(ctx, "Catatan masih kosong. Tulis catatan lalu kirim lagi."))
	case kind == ActionAssign && empty(in.Assignee):
		return apperr.BadRequest(i18n.Tr(ctx, "Pilih tim atau unit yang ditugaskan."))
	}
	return nil
}

// empty is `!value` of a JS string: missing or "".
func empty(s *string) bool { return s == nil || *s == "" }

// activityNote is the note of the activity row: for assign the fixed Indonesian text (not translated, like the old one),
// otherwise the note as sent (`input.note ?? null`, so an empty note stays "").
func activityNote(kind string, in ActionInput) *string {
	if kind != ActionAssign {
		return in.Note
	}
	text := "Ditugaskan ke " + *in.Assignee
	if !empty(in.Note) {
		text += ": " + *in.Note
	}
	return &text
}

func (s *Service) publish(ctx context.Context, l *Lite) error {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := realtime.Publish(ctx, s.rdb, realtime.Event{Type: uiAlertUpdated, Data: l}, ""); err != nil {
		return fmt.Errorf("alert: ui:events %s: %w", uiAlertUpdated, err)
	}
	return nil
}

// breakdownAction is breakdownAction of the old service: run the action as a breakdown action. false means the breakdown
// is already past that stage (or finished), so only the alert is updated. Assign always goes through the breakdown or is
// refused, never only a note.
func (s *Service) breakdownAction(ctx context.Context, id int64, kind string, in ActionInput, userID string) (bool, error) {
	b, err := s.flow.State(ctx, id)
	if err != nil {
		return false, err
	}
	if b == nil || b.Status == stageResolved {
		if kind == ActionAssign {
			return false, apperr.Conflict(i18n.Tr(ctx, "Breakdown ini sudah selesai. Mekanik tidak perlu ditugaskan."))
		}
		return false, nil
	}
	if kind == ActionAssign {
		// a breakdown alert is only assigned to a mechanic, by the stage rules of the Breakdown board (assign or replace the
		// mechanic before the repair starts); the breakdown update refuses a wrong stage
		assignee := ""
		if in.Assignee != nil {
			assignee = *in.Assignee
		}
		if !slices.Contains(mechanicAssignees, assignee) {
			return false, apperr.BadRequest(i18n.Tr(ctx, "Alert breakdown hanya bisa ditugaskan ke mekanik. Pilih mekanik dari daftar."))
		}
		if b.Status == stageReported {
			return false, apperr.Conflict(i18n.Tr(ctx, "Terima laporan breakdown dulu, lalu tugaskan mekanik."))
		}
		return true, s.flow.Dispatch(ctx, id, assignee, userID)
	}
	target := stageResolved
	if kind == ActionAck {
		target = stageAcknowledged
	}
	if slices.Index(stageOrder, b.Status) >= slices.Index(stageOrder, target) {
		return false, nil
	}
	if kind == ActionAck {
		return true, s.flow.Acknowledge(ctx, id, userID)
	}
	return true, s.flow.Resolve(ctx, id, userID)
}
