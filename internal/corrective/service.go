// Package corrective is the control room API of the corrective actions (Tindakan perbaikan) of the Overview: a pareto
// problem, a title, a person in charge and a due date, with the problem hours before and after (M:corrective-actions).
package corrective

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	listLimit = 100 // `list(limit = 100)`
	// minWindowH keeps a very short period (the start of a shift) above zero, so the per 24 hours is never divided by zero.
	minWindowH = 0.01
	prefixBD   = "bd:" // problem key of a breakdown category, `dc:` is a delay code
)

var errNoSite = errors.New("corrective: no site state in the request context")

// Problems is the part of the report repository the service reads: the hours of a pareto problem and its name.
type Problems interface {
	ProblemHours(ctx context.Context, key string, from, to time.Time) (float64, error)
	ProblemName(ctx context.Context, key string) (name string, found bool, err error)
}

// Service is the corrective action service.
type Service struct {
	repo     repository
	problems Problems
}

// NewService returns a Service; problems is the report repository.
func NewService(pool *pgxpool.Pool, problems Problems) *Service {
	return &Service{repo: repository{pool}, problems: problems}
}

// CreateInput is ActionCreateInput after zod: the Overview period being looked at (the base of the baseline), the problem,
// title, optional description, person in charge and due date.
type CreateInput struct {
	Period      report.PeriodQuery
	ProblemKey  string
	Title       string
	Description *string
	PIC         string
	DueDate     string
}

// CorrectiveImprovementDTO is Improvement: the problem hours per 24 hours before and after, null until the window after
// the action is an hour long.
type CorrectiveImprovementDTO struct {
	BeforePerDay jsjson.Num  `json:"beforePerDay"`
	AfterPerDay  *jsjson.Num `json:"afterPerDay"`
	DeltaPct     *jsjson.Num `json:"deltaPct"`
	Better       *bool       `json:"better"`
}

// CorrectiveActionDTO is CorrectiveActionDto (corrective-actions.service.ts:13), in the order of the old object.
type CorrectiveActionDTO struct {
	ID              int64                    `json:"id"`
	ProblemKey      string                   `json:"problemKey"`
	ProblemLabel    string                   `json:"problemLabel"`
	Title           string                   `json:"title"`
	Description     *string                  `json:"description"`
	PIC             string                   `json:"pic"`
	DueDate         string                   `json:"dueDate"`
	Status          string                   `json:"status"`
	CreatedByName   *string                  `json:"createdByName"`
	CreatedAt       jsjson.Time              `json:"createdAt"`
	UpdatedAt       jsjson.Time              `json:"updatedAt"`
	DoneAt          *jsjson.Time             `json:"doneAt"`
	BaselineHours   jsjson.Num               `json:"baselineHours" doc:"Problem hours of the Overview period when the action was made."`
	BaselineWindowH jsjson.Num               `json:"baselineWindowH"`
	AfterHours      jsjson.Num               `json:"afterHours" doc:"Problem hours since the action was made, until now or until it was done."`
	AfterWindowH    jsjson.Num               `json:"afterWindowH"`
	Improvement     CorrectiveImprovementDTO `json:"improvement"`
}

// ms is the instant at the precision of a JS Date.
func ms(t time.Time) time.Time { return time.UnixMilli(t.UnixMilli()).UTC() }

func msPtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	j := jsjson.Time(*t)
	return &j
}

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// labelOf is the label of a pareto bar of the Overview.
func labelOf(ctx context.Context, key, name string) string {
	if strings.HasPrefix(key, prefixBD) {
		return i18n.Tr(ctx, "Breakdown: {0}", i18n.TrData(ctx, name))
	}
	return i18n.TrData(ctx, name)
}

// toDTO is toDto: one query per action for the hours after (shortcut of the old code: cheap for tens of actions, one
// aggregate query if the list ever has hundreds).
func (s *Service) toDTO(ctx context.Context, r actionRow, now time.Time) (CorrectiveActionDTO, error) {
	created := ms(r.CreatedAt)
	end := now
	if r.DoneAt != nil {
		end = ms(*r.DoneAt)
	}
	afterWindowH := math.Max(0, float64(end.UnixMilli()-created.UnixMilli())/float64(time.Hour.Milliseconds()))
	afterHours := 0.0
	if afterWindowH > 0 {
		h, err := s.problems.ProblemHours(ctx, r.ProblemKey, created, end)
		if err != nil {
			return CorrectiveActionDTO{}, err
		}
		afterHours = h
	}
	imp := mining.ComputeImprovement(r.BaselineHours, r.BaselineWindowH, afterHours, afterWindowH)
	var doneAt *time.Time
	if r.DoneAt != nil {
		t := ms(*r.DoneAt)
		doneAt = &t
	}
	return CorrectiveActionDTO{
		ID: int64(r.ID), ProblemKey: r.ProblemKey, ProblemLabel: labelOf(ctx, r.ProblemKey, r.ProblemLabel), Title: r.Title,
		Description: r.Description, PIC: r.Pic, DueDate: r.DueDate, Status: r.Status, CreatedByName: r.CreatedByName,
		CreatedAt: jsjson.Time(created), UpdatedAt: jsjson.Time(ms(r.UpdatedAt)), DoneAt: msPtr(doneAt),
		BaselineHours: jsjson.Num(r.BaselineHours), BaselineWindowH: jsjson.Num(r.BaselineWindowH),
		AfterHours: jsjson.Num(afterHours), AfterWindowH: jsjson.Num(afterWindowH),
		Improvement: CorrectiveImprovementDTO{
			BeforePerDay: jsjson.Num(imp.BeforePerDay), AfterPerDay: numPtr(imp.AfterPerDay), DeltaPct: numPtr(imp.DeltaPct), Better: imp.Better,
		},
	}, nil
}

// List is list: the actions, the open ones first.
func (s *Service) List(ctx context.Context, now time.Time) ([]CorrectiveActionDTO, error) {
	rows, err := s.repo.list(ctx, listLimit)
	if err != nil {
		return nil, err
	}
	out := make([]CorrectiveActionDTO, len(rows))
	for i, r := range rows {
		if out[i], err = s.toDTO(ctx, r, now); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func notFound(ctx context.Context, id int64) *apperr.Error {
	return apperr.NotFound(ctx, i18n.Tr(ctx, "Tindakan perbaikan #{0}", id))
}

// Create is create: the baseline is the hours of the problem in the Overview period being looked at, worked out here, not
// taken from the client.
func (s *Service) Create(ctx context.Context, in CreateInput, userID string, now time.Time) (CorrectiveActionDTO, error) {
	name, found, err := s.problems.ProblemName(ctx, in.ProblemKey)
	if err != nil {
		return CorrectiveActionDTO{}, err
	}
	if !found {
		return CorrectiveActionDTO{}, apperr.BadRequest(i18n.Tr(ctx, "Kendala tidak dikenal. Muat ulang Performance lalu pilih kendala dari pareto."))
	}
	cal := sitestate.From(ctx).Calendar
	if cal.Loc == nil {
		return CorrectiveActionDTO{}, errNoSite
	}
	p := report.ResolvePeriod(ctx, in.Period, now, cal)
	hours, err := s.problems.ProblemHours(ctx, in.ProblemKey, p.From, p.To)
	if err != nil {
		return CorrectiveActionDTO{}, err
	}
	id, err := s.repo.insert(ctx, newAction{
		ProblemKey: in.ProblemKey, ProblemLabel: name, Title: in.Title, Description: nilIfEmpty(in.Description), Pic: in.PIC,
		DueDate: in.DueDate, BaselineHours: hours,
		BaselineWindowH: math.Max(minWindowH, float64(p.To.UnixMilli()-p.From.UnixMilli())/float64(time.Hour.Milliseconds())),
		CreatedBy:       userID, At: now,
	})
	if err != nil {
		return CorrectiveActionDTO{}, err
	}
	return s.read(ctx, id, now)
}

// Update is update: change the sent fields, 404 for an action that does not exist.
func (s *Service) Update(ctx context.Context, id int64, p Patch, now time.Time) (CorrectiveActionDTO, error) {
	ok, err := s.repo.update(ctx, id, p, now)
	if err != nil {
		return CorrectiveActionDTO{}, err
	}
	if !ok {
		return CorrectiveActionDTO{}, notFound(ctx, id)
	}
	return s.read(ctx, id, now)
}

func (s *Service) read(ctx context.Context, id int64, now time.Time) (CorrectiveActionDTO, error) {
	row, err := s.repo.find(ctx, id)
	if err != nil {
		return CorrectiveActionDTO{}, err
	}
	if row == nil {
		return CorrectiveActionDTO{}, notFound(ctx, id)
	}
	return s.toDTO(ctx, *row, now)
}

// nilIfEmpty is `description || null`.
func nilIfEmpty(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}
