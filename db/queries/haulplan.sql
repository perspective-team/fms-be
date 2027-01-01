-- name: HaulPlans :many
-- DB:repo/haul-plan.ts haulPlans: internal before external, then by month.
SELECT p.haul_group, to_char(p.month, 'YYYY-MM')::text AS month, p.production_ton, p.reported_ton, p.distance_m, p.fuel_l,
       p.fuel_ratio, p.ewh_h, p.pa_units, p.ua_units, p.rain_h, p.fog_h, p.slippery_h,
       p.updated_at, u.full_name AS updated_by
FROM haul_plan p LEFT JOIN app_user u ON u.id = p.updated_by
ORDER BY p.haul_group DESC, p.month;

-- name: HaulPlanUpsert :exec
-- DB:repo/haul-plan.ts upsertHaulPlans: the same month is replaced; an empty actual keeps the stored actual.
INSERT INTO haul_plan (haul_group, month, production_ton, reported_ton, distance_m, fuel_l, fuel_ratio, ewh_h, pa_units,
                       ua_units, rain_h, fog_h, slippery_h, updated_at, updated_by)
VALUES (@haul_group::text, to_date(@month::text || '-01', 'YYYY-MM-DD'), @production_ton, sqlc.narg(reported_ton), sqlc.narg(distance_m),
        sqlc.narg(fuel_l), sqlc.narg(fuel_ratio), sqlc.narg(ewh_h), sqlc.narg(pa_units), sqlc.narg(ua_units),
        sqlc.narg(rain_h), sqlc.narg(fog_h), sqlc.narg(slippery_h), @updated_at::timestamptz, @updated_by::text)
ON CONFLICT (haul_group, month) DO UPDATE SET
  production_ton = EXCLUDED.production_ton,
  reported_ton = coalesce(EXCLUDED.reported_ton, haul_plan.reported_ton), distance_m = EXCLUDED.distance_m,
  fuel_l = EXCLUDED.fuel_l, fuel_ratio = EXCLUDED.fuel_ratio, ewh_h = EXCLUDED.ewh_h, pa_units = EXCLUDED.pa_units,
  ua_units = EXCLUDED.ua_units, rain_h = EXCLUDED.rain_h, fog_h = EXCLUDED.fog_h, slippery_h = EXCLUDED.slippery_h,
  updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by;

-- name: HaulPlanAudit :exec
-- M:haul-plans/haul-plans.repository.ts audit.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor::text, 'haul_plan_import', 'haul_plan', @haul_group::text, @data::jsonb);
