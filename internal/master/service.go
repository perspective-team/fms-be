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
