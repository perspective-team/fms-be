// Package operator serves the operator photo (port of operators.service.photo and operators.controller.photoResponse).
// The Master Data editing of operators is a later phase.
package operator

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// Photo is the image stored on an operator row. Mime and UpdatedAt are never empty for a stored photo (the table
// writes them together with the bytes).
type Photo struct {
	Data      []byte
	Mime      string
	UpdatedAt time.Time
}

// Service reads operator photos.
type Service struct{ pool *pgxpool.Pool }

// NewService returns a Service on the pool.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Photo is operators.service.photo: the 404 "Foto operator {id}" for an unknown operator and for one without a photo.
func (s *Service) Photo(ctx context.Context, id string) (*Photo, error) {
	p, err := photo(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Foto operator {0}", id))
	}
	return p, nil
}

// WritePhoto is photoResponse: the bytes with the type of the row, a private one-day cache and Last-Modified (URLs carry
// `?v=<photoUpdatedAt>`, so the cache is safe). Like the old code it sets no ETag and never answers 304.
func WritePhoto(w http.ResponseWriter, p *Photo) {
	h := w.Header()
	h.Set("Content-Type", p.Mime)
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("Last-Modified", p.UpdatedAt.UTC().Format(http.TimeFormat))
	_, _ = w.Write(p.Data)
}
