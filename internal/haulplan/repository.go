package haulplan

import (
	"context"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one statement.
const queryTimeout = 5 * time.Second

// storedPlan is a plan with who saved it last (nil for a plan of the seed) and when.
type storedPlan struct {
	Plan
	UpdatedAt time.Time
	UpdatedBy *string
}

// listPlans is every plan, internal first, then by month.
func listPlans(ctx context.Context, db dbgen.DBTX) ([]storedPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).HaulPlans(ctx)
	if err != nil {
		return nil, fmt.Errorf("haulplan: list: %w", err)
	}
	out := make([]storedPlan, len(rows))
	for i, r := range rows {
		out[i] = storedPlan{
			Plan: Plan{Group: r.HaulGroup, Month: r.Month, Figures: figures{
				productionTon: &r.ProductionTon, reportedTon: r.ReportedTon, distanceM: r.DistanceM, fuelL: r.FuelL,
				fuelRatio: r.FuelRatio, ewhH: r.EwhH, paUnits: r.PaUnits, uaUnits: r.UaUnits, rainH: r.RainH, fogH: r.FogH,
				slipperyH: r.SlipperyH,
			}},
			UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
		}
	}
	return out, nil
}

// upsertPlan saves one plan; a stored month is replaced, but an empty actual keeps the stored one.
func upsertPlan(ctx context.Context, db dbgen.DBTX, p Plan, actor string, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	v := p.Figures
	if err := dbgen.New(db).HaulPlanUpsert(ctx, dbgen.HaulPlanUpsertParams{
		HaulGroup: p.Group, Month: p.Month, ProductionTon: *v[productionTon], ReportedTon: v[reportedTon], DistanceM: v[distanceM],
		FuelL: v[fuelL], FuelRatio: v[fuelRatio], EwhH: v[ewhH], PaUnits: v[paUnits], UaUnits: v[uaUnits], RainH: v[rainH],
		FogH: v[fogH], SlipperyH: v[slipperyH], UpdatedAt: at, UpdatedBy: actor,
	}); err != nil {
		return fmt.Errorf("haulplan: save %s %s: %w", p.Group, p.Month, err)
	}
	return nil
}

func insertAudit(ctx context.Context, db dbgen.DBTX, actor, group string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).HaulPlanAudit(ctx, dbgen.HaulPlanAuditParams{Actor: actor, HaulGroup: group, Data: data}); err != nil {
		return fmt.Errorf("haulplan: audit: %w", err)
	}
	return nil
}
