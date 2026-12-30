package haulplan

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Service is the haul plan service (old haul-plans.service.ts).
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
}

// NewService returns a Service; rdb is for the site clock.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb}
}

func num(p *float64) *jsjson.Num {
	if p == nil {
		return nil
	}
	n := jsjson.Num(*p)
	return &n
}

func (p Plan) values() HaulPlanValuesDTO {
	v := p.Figures
	return HaulPlanValuesDTO{
		Month: p.Month, ProductionTon: jsjson.Num(*v[productionTon]), ReportedTon: num(v[reportedTon]), DistanceM: num(v[distanceM]),
		FuelL: num(v[fuelL]), FuelRatio: num(v[fuelRatio]), EwhH: num(v[ewhH]), PaUnits: num(v[paUnits]), UaUnits: num(v[uaUnits]),
		RainH: num(v[rainH]), FogH: num(v[fogH]), SlipperyH: num(v[slipperyH]),
	}
}

// List is every stored plan.
func (s *Service) List(ctx context.Context) ([]HaulPlanDTO, error) {
	rows, err := listPlans(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := make([]HaulPlanDTO, len(rows))
	for i, r := range rows {
		out[i] = HaulPlanDTO{Group: r.Group, HaulPlanValuesDTO: r.values(), UpdatedAt: jsjson.Time(r.UpdatedAt), UpdatedBy: r.UpdatedBy}
	}
	return out, nil
}

// Preview reads the file and compares it with the stored plans. It writes nothing.
func (s *Service) Preview(ctx context.Context, group string, file []byte) (*HaulPlanPreviewDTO, error) {
	rows, skipped, problem := readSheet(ctx, file)
	if problem != "" {
		return nil, apperr.New(apperr.CodeHaulPlanFile, problem, nil)
	}
	stored, err := listPlans(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	plans := make([]Plan, len(stored))
	for i, p := range stored {
		plans[i] = p.Plan
	}
	checked := checkRows(ctx, group, rows, plans)
	out := &HaulPlanPreviewDTO{Group: group, Rows: make([]HaulPlanRowDTO, len(checked)), Skipped: skipped}
	for i, r := range checked {
		out.Rows[i] = HaulPlanRowDTO{N: r.N, Label: r.Label, Status: r.Status, Errors: r.Errors, Warnings: r.Warnings}
		if r.Plan != nil {
			out.Rows[i].Plan = &HaulPlanRowPlanDTO{Group: group, HaulPlanValuesDTO: r.Plan.values()}
		}
	}
	return out, nil
}

// auditData is the audit row of an import: the plans that were replaced and the new ones.
type auditData struct {
	Before []HaulPlanRowPlanDTO `json:"before"`
	After  []HaulPlanValuesDTO  `json:"after"`
}

// Save stores the plans of one group; a stored month is replaced and its old plan goes to the audit log.
func (s *Service) Save(ctx context.Context, group string, plans []Plan, actor string) (int, error) {
	at := siteclock.Now(ctx, s.rdb)
	stored, err := listPlans(ctx, s.pool)
	if err != nil {
		return 0, err
	}
	data := auditData{Before: []HaulPlanRowPlanDTO{}, After: make([]HaulPlanValuesDTO, len(plans))}
	for i, p := range plans {
		data.After[i] = p.values()
	}
	for _, old := range stored {
		if old.Group == group && slices.ContainsFunc(plans, func(p Plan) bool { return p.Month == old.Month }) {
			data.Before = append(data.Before, HaulPlanRowPlanDTO{Group: old.Group, HaulPlanValuesDTO: old.values()})
		}
	}
	audit, err := jsjson.Marshal(data)
	if err != nil {
		return 0, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, p := range plans {
			if err := upsertPlan(ctx, tx, p, actor, at); err != nil {
				return err
			}
		}
		return insertAudit(ctx, tx, actor, group, audit)
	})
	return len(plans), err
}
