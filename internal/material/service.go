// Package material reads the materials (port of loadMaterials). The tablet uses them to show a material's name for its code;
// the Master Data editor and the usage and payload columns of M:materials are a later phase.
package material

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// MaterialDTO is MaterialRow (DB:materials.ts:6), the key order of the SELECT.
type MaterialDTO struct {
	Code           string       `json:"code"`
	Name           string       `json:"name"`
	Kind           string       `json:"kind"`
	Unit           string       `json:"unit"`
	DensityTPerBcm *jsjson.Num  `json:"densityTPerBcm"`
	Color          string       `json:"color"`
	Sort           int16        `json:"sort"`
	IsActive       bool         `json:"isActive"`
	UpdatedAt      *jsjson.Time `json:"updatedAt"`
	UpdatedBy      *string      `json:"updatedBy"`
}

// Service reads materials.
type Service struct{ pool *pgxpool.Pool }

// NewService returns a Service on the pool.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// List returns every material ordered by sort, then code (never nil, so JSON is []).
func (s *Service) List(ctx context.Context) ([]MaterialDTO, error) {
	rows, err := list(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := make([]MaterialDTO, 0, len(rows))
	for _, r := range rows {
		m := MaterialDTO{
			Code: r.Code, Name: r.Name, Kind: r.Kind, Unit: r.Unit, Color: r.Color, Sort: r.Sort,
			IsActive: r.IsActive, UpdatedBy: r.UpdatedBy,
		}
		if r.DensityTPerBcm != nil {
			d := jsjson.Num(*r.DensityTPerBcm)
			m.DensityTPerBcm = &d
		}
		if r.UpdatedAt != nil {
			t := jsjson.Time(*r.UpdatedAt)
			m.UpdatedAt = &t
		}
		out = append(out, m)
	}
	return out, nil
}
