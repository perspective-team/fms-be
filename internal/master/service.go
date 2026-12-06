// Package master is the read side of the master data that the tablet needs: the quick messages and the breakdown
// categories (port of M:master, the parts the tablet state uses). The Master Data editor is a later phase.
package master

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// QuickMessage is one preset message `{ code, text }`.
type QuickMessage struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// DelayCode is `{ code, category, name }` of delayCodes (master.repository.ts:19), every code, active or not.
type DelayCode struct {
	Code     string `json:"code"`
	Category string `json:"category" enum:"standby,delay,maintenance"`
	Name     string `json:"name"`
}

// OperatorRow is an active operator without sim_profile and PIN (operators, master.repository.ts:24).
type OperatorRow struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Crew           string       `json:"crew"`
	Role           string       `json:"role"`
	Title          *string      `json:"title"`
	PhotoUpdatedAt *jsjson.Time `json:"photoUpdatedAt"`
}

// Service reads master data.
type Service struct{ pool *pgxpool.Pool }

// NewService returns a Service on the pool.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// QuickMessagesByKind is the active quick messages per direction (quickMessagesByKind, master.service.ts:274), for
// example `operator_to_dispatcher`. A kind is a key when it has an active message; keys come in the order of the query
// (kind, sort, code), like the old reduce.
func (s *Service) QuickMessagesByKind(ctx context.Context) (*jsjson.Object[[]QuickMessage], error) {
	rows, err := activeQuickMessages(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := &jsjson.Object[[]QuickMessage]{}
	for _, q := range rows {
		list, _ := out.Get(q.Kind)
		out.Set(q.Kind, append(list, QuickMessage{Code: q.Code, Text: q.Text}))
	}
	return out, nil
}

// DelayCodes is every delay code ordered by code (delayCodes, master.repository.ts:19), never nil.
func (s *Service) DelayCodes(ctx context.Context) ([]DelayCode, error) {
	rows, err := delayCodes(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := make([]DelayCode, len(rows))
	for i, r := range rows {
		out[i] = DelayCode{Code: r.Code, Category: r.Category, Name: r.Name}
	}
	return out, nil
}

// Operators is the active operators ordered by id (operators, master.repository.ts:24), never nil. sim_profile and the
// PIN never leave the server.
func (s *Service) Operators(ctx context.Context) ([]OperatorRow, error) {
	rows, err := operators(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := make([]OperatorRow, len(rows))
	for i, r := range rows {
		out[i] = OperatorRow{ID: r.ID, Name: r.Name, Crew: r.Crew, Role: r.Role, Title: r.Title}
		if r.PhotoUpdatedAt != nil {
			t := jsjson.Time(*r.PhotoUpdatedAt)
			out[i].PhotoUpdatedAt = &t
		}
	}
	return out, nil
}
