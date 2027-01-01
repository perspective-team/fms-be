package report

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// queryTimeout bounds one repository call. The 30 day reports read the daily summary and the open day, so a call is
// far below this; the old code had no limit.
const queryTimeout = 30 * time.Second

// notAProblem are the delay codes of breaks, prayer, ISHOMA, shift change and P2H: not a constraint, not in the pareto.
// (NOT_A_PROBLEM of the old repository.)
var notAProblem = []string{"S03", "S04", "S12", "S13"}

// Rows returned by the sqlc queries keep their generated type under a report name, so callers need no dbgen import.
type (
	// MaterialProductionRow is one row of ProductionByMaterial.
	MaterialProductionRow = dbgen.ReportProductionByMaterialRow
	// HourlyProductionRow is one row of ProductionHourly.
	HourlyProductionRow = dbgen.ReportProductionHourlyRow
	// FleetHourlyRow is one row of RitaseHourlyByFleet.
	FleetHourlyRow = dbgen.ReportRitaseHourlyByFleetRow
	// FuelHourlyRow is one row of FuelHourlyUnit.
	FuelHourlyRow = dbgen.ReportFuelHourlyUnitRow
	// RefuelRow is one row of Refuels.
	RefuelRow = dbgen.ReportRefuelsRow
	// CycleRow is one row of CyclesForUnit.
	CycleRow = dbgen.ReportCyclesForUnitRow
	// SuspectRow is one row of Suspects.
	SuspectRow = dbgen.ReportSuspectsRow
	// OverspeedRow is one row of Overspeeds.
	OverspeedRow = dbgen.ReportOverspeedsRow
	// ZoneViolationRow is one row of ZoneViolations.
	ZoneViolationRow = dbgen.ReportZoneViolationsRow
	// FatigueRow is one row of FatigueEvents.
	FatigueRow = dbgen.ReportFatigueEventsRow
	// HaulUnitRow is one row of HaulUnits.
	HaulUnitRow = dbgen.ReportHaulUnitsRow
	// HaulTripRow is one row of HaulTrips.
	HaulTripRow = dbgen.ReportHaulTripsRow
	// FleetTripRow is one row of FleetTrips.
	FleetTripRow = dbgen.ReportFleetTripsRow
	// BreakdownCategoryRow is one row of the category part of BreakdownStats.
	BreakdownCategoryRow = dbgen.ReportBreakdownCategoryStatsRow
)

// Material is MaterialRow of the old loadMaterials (DB:materials.ts).
type Material struct {
	Code           string
	Name           string
	Kind           string
	Unit           string
	DensityTPerBcm *float64
	Color          string
	Sort           int16
	IsActive       bool
	UpdatedAt      *time.Time
	UpdatedBy      *string
}

// TargetShift is one shift (date and code) whose target counts in a period.
type TargetShift struct {
	ShiftDate string
	ShiftCode string
}

// ShiftTargetRow is one row of ShiftTargets.
type ShiftTargetRow struct {
	ShiftDate    string
	ShiftCode    string
	MaterialCode string
	Target       float64
}

// DailyProductionRow is one row of ProductionDaily. Target is nil when the day has no target for the material.
type DailyProductionRow struct {
	Day          string
	MaterialCode string
	Volume       float64
	Ritase       int32
	Target       *float64
}

// FleetCycleRow is FleetCycleRow of the old repository: the average cycle times of one fleet. The averages are nil
// when no cycle has the figure.
type FleetCycleRow struct {
	FleetID      string
	FleetName    string
	MaterialCode string
	Ritase       int32
	Volume       float64
	QueueLoadS   *float64
	LoadS        *float64
	HaulS        *float64
	QueueDumpS   float64
	DumpS        *float64
	ReturnS      *float64
	TotalS       *float64
	QueueHours   float64
}

// StatusSecondsRow is the seconds one unit spent in one status.
type StatusSecondsRow struct {
	UnitID  string
	Cls     string
	Status  string
	Seconds float64
}

// LossReasonRow is the standby and delay hours of one reason over the whole site.
type LossReasonRow struct {
	ReasonCode string
	Name       string
	Hours      float64
}

// LossFleetRow is the standby and delay hours of one reason in one fleet.
type LossFleetRow struct {
	FleetID string
	Name    string
	Hours   float64
}

// ShiftSpan is one shift (start and end instant) for FleetShiftSlots.
type ShiftSpan struct {
	Start, End time.Time
}

// FleetSlotRow is the volume of one fleet in hour slot Slot of the shift that started at ShiftStart.
type FleetSlotRow struct {
	FleetID    string
	ShiftStart time.Time
	Slot       int32
	Volume     float64
}

// FleetPlanRow is a fleet with its loading front and the planned productivity per hour (Setting fleet calibration).
type FleetPlanRow struct {
	FleetID      string
	FleetName    string
	FrontName    string
	MaterialCode string
	PlanPerHour  *float64
	IsActive     bool
}

// BreakdownHoursRow is one row of BreakdownHoursByCategory.
type BreakdownHoursRow struct {
	Code     string
	Category string
	Hours    float64
}

// FuelUnitRow is FuelUnitRow of the old repository.
type FuelUnitRow struct {
	UnitID      string
	Cls         string
	ModelID     string
	InL         float64
	OutL        float64
	UsedL       float64
	EngineH     float64
	IdleH       float64
	IdleFuelL   float64
	StandardLph *float64
}

// FuelFleetRow is the production and the fuel of one fleet.
type FuelFleetRow struct {
	FleetID      string
	MaterialCode string
	Volume       float64
	Liter        float64
}

// UnitCycleRow is UnitCycleRow of the old repository: the cycle figures of one unit, with the operator, fleet and
// loading front of its last cycle.
type UnitCycleRow struct {
	UnitID       string
	OperatorName *string
	FleetID      *string
	FrontName    *string
	MaterialCode string
	Ritase       int32
	Volume       float64
	AvgPayload   float64
	AvgCycleS    *float64
	AvgQueueS    *float64
	WorkH        float64
}

// FrontRow is the volume and ritase of one loading front.
type FrontRow struct {
	FrontID      string
	FrontName    string
	Volume       float64
	MaterialCode string
	Ritase       int32
}

// OperatorSafetyRow is the overspeed counts and the work hours of one operator.
type OperatorSafetyRow struct {
	OperatorID string
	Name       string
	Crew       string
	Minor      int32
	Major      int32
	Critical   int32
	WorkH      float64
}

// BreakdownSummary is the second part of BreakdownStats; MttrMin and ResponseMin are nil without a resolved or
// acknowledged breakdown.
type BreakdownSummary struct {
	Count       int32
	MttrMin     *float64
	ResponseMin *float64
}

// BreakdownStats is what the old breakdownStats returned: the categories and the summary.
type BreakdownStats struct {
	Categories []BreakdownCategoryRow
	Summary    BreakdownSummary
}

// OverspeedUpdate is one handling of an overspeed event (updateOverspeed of the old repository, issue #44).
type OverspeedUpdate struct {
	ID     int64
	Status string
	Notes  *string // nil keeps the notes of the event
	UserID string
	At     time.Time
	// ResolveAlert also resolves the open alert of the event (every status but acknowledged), with AlertNote on its
	// activity row.
	ResolveAlert bool
	AlertNote    *string
}

// Repository is the whole SQL side of the reports (M:reports/reports.repository.ts). Every method reads [from, to) on
// the production-day boundaries of the period. Methods that need seconds per status read the shift calendar of the
// request (sitestate), like the old process-wide schedule. Safe for concurrent use.
type Repository struct{ pool *pgxpool.Pool }

// NewRepository returns a Repository on the pool.
func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) queries() *dbgen.Queries { return dbgen.New(r.pool) }

// args collects the positional parameters of a hand-written query: add returns the placeholder of a new one.
type args struct{ v []any }

func (a *args) add(v any) string {
	a.v = append(a.v, v)
	return "$" + strconv.Itoa(len(a.v))
}

// collect runs a hand-written query and scans every row by position into T.
func collect[T any](ctx context.Context, pool *pgxpool.Pool, what, sql string, a *args) ([]T, error) {
	rows, err := pool.Query(ctx, sql, a.v...)
	if err != nil {
		return nil, fmt.Errorf("report: %s: %w", what, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if err != nil {
		return nil, fmt.Errorf("report: %s: %w", what, err)
	}
	if out == nil {
		out = []T{} // a nil slice would encode as null where the old code had []
	}
	return out, nil
}

func wrap(what string, err error) error { return fmt.Errorf("report: %s: %w", what, err) }

// maxCycleS is the longest cycle that counts in the average cycle time (a truck parked halfway a cycle does not):
// rules.ritase.max_cycle_min of the site file, not the Pengaturan overrides, like the old loadSiteConfig().
func maxCycleS(ctx context.Context) (float64, error) {
	cfg, err := siteFileConfig(ctx)
	return cfg.Rules.Ritase.MaxCycleMin * secsPerMin, err
}

// inGroupSQL keeps the cycles of table (its name or alias in the query) of one haul group: the group of the fleet, else
// of the unit. An empty group is every cycle.
func inGroupSQL(a *args, group, table string) string {
	if group == "" {
		return ""
	}
	return "AND coalesce((SELECT haul_group FROM fleet WHERE id = " + table + ".fleet_id), (SELECT haul_group FROM unit WHERE id = " +
		table + ".unit_id)) = " + a.add(group)
}

// weightSQL joins the share of each unit as w(unit_id, share) and gives the factor of its seconds; a unit without a share
// drops out. Nil weights count every unit in full (an empty list is not nil: it counts none).
func weightSQL(a *args, weights []mining.HaulWeight, unitCol string) (share, join string) {
	if weights == nil {
		return "1", ""
	}
	ids, shares := make([]string, len(weights)), make([]float64, len(weights))
	for i, w := range weights {
		ids[i], shares[i] = w.UnitID, w.Weight
	}
	return "w.share", "JOIN unnest(" + a.add(ids) + "::text[], " + a.add(shares) + "::float8[]) AS w(unit_id, share) ON w.unit_id = " + unitCol
}

// groupArg is a haul group as a query parameter: nil for none.
func groupArg(group string) *string {
	if group == "" {
		return nil
	}
	return &group
}

// HaulUnits is haulUnits: every unit with its class and its haul group now ("" none).
func (r *Repository) HaulUnits(ctx context.Context) ([]HaulUnitRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportHaulUnits(ctx)
	if err != nil {
		return nil, wrap("haul units", err)
	}
	return rows, nil
}

// HaulTrips is haulTrips: ritase, tons, loaded distance and ton km per truck per haul group.
func (r *Repository) HaulTrips(ctx context.Context, from, to time.Time) ([]HaulTripRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportHaulTrips(ctx, dbgen.ReportHaulTripsParams{FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("haul trips", err)
	}
	return rows, nil
}

// FleetTrips is fleetTrips: loaded distance and ton km per truck per fleet ("" none), the base to split the fuel of a truck.
func (r *Repository) FleetTrips(ctx context.Context, from, to time.Time) ([]FleetTripRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportFleetTrips(ctx, dbgen.ReportFleetTripsParams{FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("fleet trips", err)
	}
	return rows, nil
}

// FleetGroups is fleetGroups: the haul group of each fleet ("" none).
func (r *Repository) FleetGroups(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportFleetGroups(ctx)
	if err != nil {
		return nil, wrap("fleet groups", err)
	}
	out := make(map[string]string, len(rows))
	for _, f := range rows {
		out[f.FleetID] = f.HaulGroup
	}
	return out, nil
}

// HaulPlans is the monthly plans of the haul groups, the part the report math reads.
func (r *Repository) HaulPlans(ctx context.Context) ([]mining.HaulPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().HaulPlans(ctx)
	if err != nil {
		return nil, wrap("haul plans", err)
	}
	out := make([]mining.HaulPlan, len(rows))
	for i, p := range rows {
		out[i] = mining.HaulPlan{Group: p.HaulGroup, Month: p.Month, ProductionTon: p.ProductionTon, FuelL: p.FuelL, FuelRatio: p.FuelRatio, EwhH: p.EwhH}
	}
	return out, nil
}

// ProductionByMaterial is productionByMaterial: ritase and volume per material, suspect cycles left out. group keeps one
// haul group, "" is every cycle; the same holds for the other methods with a group.
func (r *Repository) ProductionByMaterial(ctx context.Context, from, to time.Time, group string) ([]MaterialProductionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportProductionByMaterial(ctx, dbgen.ReportProductionByMaterialParams{FromTs: from, ToTs: to, HaulGroup: groupArg(group)})
	if err != nil {
		return nil, wrap("production by material", err)
	}
	return nonNil(rows), nil
}

const shiftTargetsSQL = `
SELECT t.shift_date::text AS shift_date, t.shift_code, t.material_code, t.target FROM shift_target t
JOIN unnest($1::text[]::date[], $2::text[]) AS s(shift_date, shift_code) USING (shift_date, shift_code)
ORDER BY t.shift_date, t.shift_code, t.material_code`

// ShiftTargets is shiftTargets: the target rows of the given shifts, one per shift and material. The service sums them.
func (r *Repository) ShiftTargets(ctx context.Context, shifts []TargetShift) ([]ShiftTargetRow, error) {
	if len(shifts) == 0 {
		return []ShiftTargetRow{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	dates, codes := make([]string, len(shifts)), make([]string, len(shifts))
	for i, s := range shifts {
		dates[i], codes[i] = s.ShiftDate, s.ShiftCode
	}
	return collect[ShiftTargetRow](ctx, r.pool, "shift targets", shiftTargetsSQL, &args{v: []any{dates, codes}})
}

// Materials is materials() = loadMaterials: every material ordered by sort, then code.
func (r *Repository) Materials(ctx context.Context) ([]Material, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().MaterialList(ctx)
	if err != nil {
		return nil, wrap("materials", err)
	}
	out := make([]Material, len(rows))
	for i, m := range rows {
		out[i] = Material{
			Code: m.Code, Name: m.Name, Kind: m.Kind, Unit: m.Unit, DensityTPerBcm: m.DensityTPerBcm, Color: m.Color,
			Sort: m.Sort, IsActive: m.IsActive, UpdatedAt: m.UpdatedAt, UpdatedBy: m.UpdatedBy,
		}
	}
	return out, nil
}

// ProductionHourly is productionHourly: volume and ritase per hour and material.
func (r *Repository) ProductionHourly(ctx context.Context, from, to time.Time, group string) ([]HourlyProductionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportProductionHourly(ctx, dbgen.ReportProductionHourlyParams{FromTs: from, ToTs: to, HaulGroup: groupArg(group)})
	if err != nil {
		return nil, wrap("production hourly", err)
	}
	return nonNil(rows), nil
}

const productionDailySQL = `
WITH p AS (
  SELECT shift_date AS day, material_code, sum(payload) AS volume, count(*)::int AS ritase
  FROM cycle WHERE dump_end_at >= $1 AND dump_end_at < $2 AND status <> 'suspect' {{GROUP}} GROUP BY 1, 2
), t AS (SELECT shift_date AS day, material_code, sum(target) AS target FROM shift_target GROUP BY 1, 2)
SELECT p.day::text AS day, p.material_code, p.volume, p.ritase, t.target
FROM p LEFT JOIN t USING (day, material_code) ORDER BY p.day, p.material_code`

// ProductionDaily is productionDaily: volume, ritase and target per production day and material.
func (r *Repository) ProductionDaily(ctx context.Context, from, to time.Time, group string) ([]DailyProductionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{v: []any{from, to}}
	return collect[DailyProductionRow](ctx, r.pool, "production daily", fill(productionDailySQL, "GROUP", inGroupSQL(a, group, "cycle")), a)
}

const cycleByFleetSQL = `
SELECT c.fleet_id, max(f.name) AS fleet_name, max(c.material_code) AS material_code,
       count(*)::int AS ritase, sum(c.payload) AS volume,
       avg(c.queue_load_s)::float8 AS queue_load_s, avg(c.load_s)::float8 AS load_s, avg(c.haul_s)::float8 AS haul_s,
       avg(coalesce(c.queue_dump_s, 0))::float8 AS queue_dump_s, avg(c.dump_s)::float8 AS dump_s,
       avg(c.return_s) FILTER (WHERE c.return_s IS NOT NULL AND c.return_s < $3::float8)::float8 AS return_s,
       avg(c.total_s) FILTER (WHERE c.total_s IS NOT NULL AND c.total_s < $3::float8)::float8 AS total_s,
       (sum(coalesce(c.queue_load_s, 0)) / 3600.0)::float8 AS queue_hours
FROM cycle c JOIN fleet f ON f.id = c.fleet_id
WHERE c.dump_end_at >= $1 AND c.dump_end_at < $2 AND c.status <> 'suspect' AND c.fleet_id IS NOT NULL
GROUP BY c.fleet_id ORDER BY c.fleet_id`

// CycleByFleet is cycleByFleet: the average cycle times, ritase and volume of each fleet.
func (r *Repository) CycleByFleet(ctx context.Context, from, to time.Time) ([]FleetCycleRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	limit, err := maxCycleS(ctx)
	if err != nil {
		return nil, err
	}
	return collect[FleetCycleRow](ctx, r.pool, "cycle by fleet", cycleByFleetSQL, &args{v: []any{from, to, limit}})
}

// rawStateSQL is the `raw(lo, hi)` fragment of stateSeconds (DB:state-daily.ts:79): lo and hi are placeholders.
// shortcut: weather.go and internal/kpi keep their own copy of this text (they number their parameters by hand).
const rawStateSQL = `
    SELECT unit_id, status, reason_code, operator_id,
           EXTRACT(EPOCH FROM (ended_at - GREATEST(started_at, {{LO}}::timestamptz)))::float8 AS seconds
    FROM unit_state_log WHERE ended_at > {{LO}} AND ended_at <= {{HI}}
    UNION ALL
    SELECT l.unit_id, l.status, l.reason_code, l.operator_id,
           EXTRACT(EPOCH FROM ({{HI}}::timestamptz - GREATEST(l.started_at, {{LO}}::timestamptz)))::float8
    FROM unit u CROSS JOIN LATERAL (
      SELECT unit_id, status, reason_code, operator_id, started_at, ended_at FROM unit_state_log
      WHERE unit_id = u.id AND started_at < {{HI}} ORDER BY started_at DESC LIMIT 1) l
    WHERE l.ended_at IS NULL OR l.ended_at > {{HI}}`

// fill replaces the {{TOKEN}} placeholders of a hand-written query text with SQL (positional parameters or sub-selects).
// Tokens are never plain words, so they cannot hit an SQL keyword.
func fill(sql string, pairs ...string) string {
	for len(pairs) >= 2 { //nolint:mnd // token and value
		sql = strings.ReplaceAll(sql, "{{"+pairs[0]+"}}", pairs[1])
		pairs = pairs[2:]
	}
	return sql
}

// rawState is raw(lo, hi) with the parameters added to a.
func rawState(a *args, lo, hi time.Time) string {
	return fill(rawStateSQL, "LO", a.add(lo), "HI", a.add(hi))
}

const dailySpanSQL = `SELECT min(day_start), max(day_start) FROM unit_state_daily WHERE day_start = ANY($1::timestamptz[])`

// stateSeconds is stateSeconds of DB:state-daily.ts: the SQL of a sub-select with the rows (unit_id, status,
// reason_code, operator_id, seconds) over [from, to), parameters added to a. Whole production days of the range come
// from unit_state_daily, the rest (normally the running day) from the raw unit_state_log, cut at the borders. The
// days come from the shift calendar of the request; without one (outside a request) every row is read raw, which
// gives the same numbers, only slower.
func (r *Repository) stateSeconds(ctx context.Context, a *args, from, to time.Time) (string, error) {
	cal := sitestate.From(ctx).Calendar
	if cal.Loc == nil {
		return rawState(a, from, to), nil
	}
	days, err := cal.ProductionDaysBetween(from, to)
	if err != nil { // a schedule with no DS or NS: the daily summary cannot be placed, read raw
		return rawState(a, from, to), nil //nolint:nilerr // the numbers are the same, see above
	}
	var full []time.Time
	var ends []time.Time
	for _, d := range days {
		if d.Start.UnixMilli() >= from.UnixMilli() && d.End.UnixMilli() <= to.UnixMilli() {
			full, ends = append(full, d.Start), append(ends, d.End)
		}
	}
	if len(full) == 0 {
		return rawState(a, from, to), nil
	}
	var cs, cm *time.Time
	if err := r.pool.QueryRow(ctx, dailySpanSQL, full).Scan(&cs, &cm); err != nil {
		return "", wrap("state daily span", err)
	}
	if cs == nil || cm == nil {
		return rawState(a, from, to), nil
	}
	var ce time.Time
	found := false
	for i, s := range full {
		if s.UnixMilli() == cm.UnixMilli() {
			ce, found = ends[i], true
		}
	}
	if !found {
		return rawState(a, from, to), nil
	}
	parts := []string{"SELECT unit_id, status, reason_code, operator_id, seconds FROM unit_state_daily WHERE day_start >= " +
		a.add(*cs) + " AND day_start < " + a.add(ce)}
	if from.UnixMilli() < cs.UnixMilli() {
		parts = append(parts, rawState(a, from, *cs))
	}
	if ce.UnixMilli() < to.UnixMilli() {
		parts = append(parts, rawState(a, ce, to))
	}
	return strings.Join(parts, "\nUNION ALL\n"), nil
}

const statusSecondsByUnitSQL = `
SELECT s.unit_id, u.class AS cls, s.status, sum(s.seconds)::float8 AS seconds
FROM ({{SRC}}) s JOIN unit u ON u.id = s.unit_id
GROUP BY 1, 2, 3`

// StatusSecondsByUnit is statusSecondsByUnit: seconds per status per unit, cut at the borders of the period.
func (r *Repository) StatusSecondsByUnit(ctx context.Context, from, to time.Time) ([]StatusSecondsRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{}
	src, err := r.stateSeconds(ctx, a, from, to)
	if err != nil {
		return nil, err
	}
	return collect[StatusSecondsRow](ctx, r.pool, "status seconds by unit", fill(statusSecondsByUnitSQL, "SRC", src), a)
}

const lossByReasonSQL = `
SELECT s.reason_code, d.name, (sum(s.seconds * {{SHARE}}) / 3600)::float8 AS hours
FROM ({{SRC}}) s JOIN delay_code d ON d.code = s.reason_code
{{WEIGHTS}}
WHERE s.status IN ('standby', 'delay') AND s.reason_code <> ALL({{NOTAPROBLEM}}::text[])
GROUP BY 1, 2 ORDER BY hours DESC`

// LossByReason is lossByReason: standby and delay unit hours per reason (the problem productivity) over the whole site,
// or only the part of a haul group when weights is not nil.
func (r *Repository) LossByReason(ctx context.Context, from, to time.Time, weights []mining.HaulWeight) ([]LossReasonRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{}
	src, err := r.stateSeconds(ctx, a, from, to)
	if err != nil {
		return nil, err
	}
	share, join := weightSQL(a, weights, "s.unit_id")
	sql := fill(lossByReasonSQL, "SRC", src, "SHARE", share, "WEIGHTS", join, "NOTAPROBLEM", a.add(notAProblem))
	return collect[LossReasonRow](ctx, r.pool, "loss by reason", sql, a)
}

// loaderFleetSQL is loaderFleet of the old repository: one fleet per loader, the one it loaded most in the period, else
// its active fleet. {{FROM}} and {{TO}} are placeholders.
// Not `fleet.loader_unit_id` directly: after an excavator replacement the donor fleet (inactive) still points at the
// same excavator, so its fuel and hours would count in two fleets and the broken excavator would vanish.
const loaderFleetSQL = `
    SELECT DISTINCT ON (unit_id) unit_id, fleet_id FROM (
      SELECT loader_unit_id AS unit_id, fleet_id, count(*) AS n FROM cycle
      WHERE dump_end_at >= {{FROM}} AND dump_end_at < {{TO}} AND status <> 'suspect'
        AND loader_unit_id IS NOT NULL AND fleet_id IS NOT NULL
      GROUP BY 1, 2
      UNION ALL SELECT loader_unit_id, id, 0 FROM fleet WHERE is_active AND loader_unit_id IS NOT NULL
    ) x
    ORDER BY unit_id, n DESC, fleet_id`

const lossByFleetSQL = `
WITH uf AS (
  (SELECT DISTINCT ON (unit_id) unit_id, fleet_id FROM cycle
   WHERE dump_end_at >= {{FROM}} AND dump_end_at < {{TO}} AND status <> 'suspect' AND fleet_id IS NOT NULL
   GROUP BY unit_id, fleet_id ORDER BY unit_id, count(*) DESC)
  UNION ({{LOADERFLEET}})
)
SELECT uf.fleet_id, d.name, (sum(s.seconds) / 3600)::float8 AS hours
FROM ({{SRC}}) s JOIN uf USING (unit_id) JOIN delay_code d ON d.code = s.reason_code
WHERE s.status IN ('standby', 'delay') AND s.reason_code <> ALL({{NOTAPROBLEM}}::text[])
GROUP BY 1, 2 ORDER BY hours DESC`

// LossByFleet is lossByFleet: standby and delay hours per reason per fleet. A truck belongs to the fleet where it has
// the most cycles in the period, a loader to its loaderFleet.
func (r *Repository) LossByFleet(ctx context.Context, from, to time.Time) ([]LossFleetRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{}
	src, err := r.stateSeconds(ctx, a, from, to)
	if err != nil {
		return nil, err
	}
	sql := fill(lossByFleetSQL, "LOADERFLEET", loaderFleetSQL, "SRC", src, "NOTAPROBLEM", a.add(notAProblem), "FROM", a.add(from), "TO", a.add(to))
	return collect[LossFleetRow](ctx, r.pool, "loss by fleet", sql, a)
}

const breakdownHoursByCategorySQL = `
SELECT c.code, c.name AS category,
       (sum(EXTRACT(EPOCH FROM (LEAST(coalesce(b.resolved_at, $2::timestamptz), $2::timestamptz) - GREATEST(b.reported_at, $1::timestamptz))) * {{SHARE}}) / 3600)::float8 AS hours
FROM breakdown b JOIN breakdown_category c ON c.code = b.category_code
{{WEIGHTS}}
WHERE b.reported_at < $2 AND coalesce(b.resolved_at, $2::timestamptz) > $1
GROUP BY 1, 2 ORDER BY hours DESC`

// BreakdownHoursByCategory is breakdownHoursByCategory: breakdown hours per category, cut at the borders of the period,
// only the part of a haul group when weights is not nil.
func (r *Repository) BreakdownHoursByCategory(ctx context.Context, from, to time.Time, weights []mining.HaulWeight) ([]BreakdownHoursRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{v: []any{from, to}}
	share, join := weightSQL(a, weights, "b.unit_id")
	return collect[BreakdownHoursRow](ctx, r.pool, "breakdown hours by category", fill(breakdownHoursByCategorySQL, "SHARE", share, "WEIGHTS", join), a)
}

// problemKey splits a pareto key `bd:<code>` or `dc:<code>` like `key.split(':')`: the code is empty without a second part.
func problemKey(key string) (kind, code string) {
	parts := strings.Split(key, ":")
	if len(parts) > 1 {
		code = parts[1]
	}
	return parts[0], code
}

const problemHoursSQL = `
SELECT coalesce(sum(s.seconds) / 3600, 0)::float8 AS hours FROM ({{SRC}}) s
WHERE s.status IN ('standby', 'delay') AND s.reason_code = {{CODE}}`

// ProblemHours is problemHours: the hours of one pareto constraint in [from, to), `dc:<code>` = standby and delay hours
// of that reason, `bd:<code>` = breakdown hours of that category. The same number as its bar in the overview.
func (r *Repository) ProblemHours(ctx context.Context, key string, from, to time.Time) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	kind, code := problemKey(key)
	if kind == "bd" {
		h, err := r.queries().ReportBreakdownHoursOfCategory(ctx, dbgen.ReportBreakdownHoursOfCategoryParams{ToTs: to, FromTs: from, Code: code})
		if err != nil {
			return 0, wrap("problem hours", err)
		}
		return h, nil
	}
	a := &args{}
	src, err := r.stateSeconds(ctx, a, from, to)
	if err != nil {
		return 0, err
	}
	sql := fill(problemHoursSQL, "SRC", src, "CODE", a.add(code))
	var hours float64
	if err := r.pool.QueryRow(ctx, sql, a.v...).Scan(&hours); err != nil {
		return 0, wrap("problem hours", err)
	}
	return hours, nil
}

// ProblemName is problemName: the name of a pareto constraint (breakdown category or delay code), found false when
// the code does not exist (ISHOMA and the other not-a-problem codes included).
func (r *Repository) ProblemName(ctx context.Context, key string) (name string, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	kind, code := problemKey(key)
	if kind == "bd" {
		name, err = r.queries().ReportBreakdownCategoryName(ctx, code)
	} else {
		name, err = r.queries().ReportDelayCodeName(ctx, dbgen.ReportDelayCodeNameParams{Code: code, NotAProblem: notAProblem})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, wrap("problem name", err)
	}
	return name, true, nil
}

// RitaseHourlyByFleet is ritaseHourlyByFleet: ritase per hour per fleet.
func (r *Repository) RitaseHourlyByFleet(ctx context.Context, from, to time.Time) ([]FleetHourlyRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportRitaseHourlyByFleet(ctx, dbgen.ReportRitaseHourlyByFleetParams{FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("ritase hourly by fleet", err)
	}
	return nonNil(rows), nil
}

const fleetShiftSlotsSQL = `
SELECT c.fleet_id, s.start AS shift_start, floor(EXTRACT(EPOCH FROM (c.dump_end_at - s.start)) / 3600)::int AS slot,
       sum(c.payload)::float8 AS volume
FROM cycle c
JOIN unnest({{STARTS}}::timestamptz[], {{ENDS}}::timestamptz[]) AS s(start, stop)
  ON c.dump_end_at >= s.start AND c.dump_end_at < s.stop
WHERE c.dump_end_at >= {{FROM}} AND c.dump_end_at < {{TO}} AND c.status <> 'suspect' AND c.fleet_id IS NOT NULL
GROUP BY 1, 2, 3`

// FleetShiftSlots is fleetShiftSlots: the volume per fleet per hour slot of each given shift.
func (r *Repository) FleetShiftSlots(ctx context.Context, from, to time.Time, shifts []ShiftSpan) ([]FleetSlotRow, error) {
	if len(shifts) == 0 {
		return []FleetSlotRow{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	starts, ends := make([]time.Time, len(shifts)), make([]time.Time, len(shifts))
	for i, s := range shifts {
		starts[i], ends[i] = s.Start, s.End
	}
	a := &args{}
	sql := fill(fleetShiftSlotsSQL, "STARTS", a.add(starts), "ENDS", a.add(ends), "FROM", a.add(from), "TO", a.add(to))
	return collect[FleetSlotRow](ctx, r.pool, "fleet shift slots", sql, a)
}

const fleetPlansSQL = `
SELECT f.id AS fleet_id, f.name AS fleet_name, g.name AS front_name, f.material_code,
       (f.calibration->>'productivity_per_hour')::float8 AS plan_per_hour, f.is_active
FROM fleet f JOIN geofence g ON g.id = f.load_geofence_id ORDER BY length(f.id), f.id`

// FleetPlans is fleetPlans: every fleet with its loading front and the planned productivity per hour.
func (r *Repository) FleetPlans(ctx context.Context) ([]FleetPlanRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return collect[FleetPlanRow](ctx, r.pool, "fleet plans", fleetPlansSQL, &args{})
}

const fuelByUnitSQL = `
WITH f AS (
  SELECT unit_id, sum(fuel_in_l) AS in_l, sum(fuel_out_l) AS out_l, sum(fuel_used_l) AS used_l,
         (sum(engine_s) / 3600.0)::float8 AS engine_h, (sum(idle_s) / 3600.0)::float8 AS idle_h, sum(idle_fuel_l) AS idle_fuel_l
  FROM fuel_hourly WHERE hour_start >= $1 AND hour_start < $2 GROUP BY unit_id
)
-- join master setelah agregasi: GROUP BY kolom jsonb specs 6x lebih lambat
SELECT f.unit_id, u.class AS cls, u.model_id, f.in_l, f.out_l, f.used_l, f.engine_h, f.idle_h, f.idle_fuel_l,
       (m.specs->'fuel'->>'working_lph')::float8 AS standard_lph
FROM f JOIN unit u ON u.id = f.unit_id JOIN equipment_model m ON m.id = u.model_id ORDER BY f.used_l DESC`

// FuelByUnit is fuelByUnit: fuel in, out and burned, engine and idle hours and the standard rate per unit.
func (r *Repository) FuelByUnit(ctx context.Context, from, to time.Time) ([]FuelUnitRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return collect[FuelUnitRow](ctx, r.pool, "fuel by unit", fuelByUnitSQL, &args{v: []any{from, to}})
}

const fuelByFleetSQL = `
WITH prod AS (
  SELECT fleet_id, max(material_code) AS material_code, sum(payload) AS volume FROM cycle
  WHERE dump_end_at >= {{FROM}} AND dump_end_at < {{TO}} AND status <> 'suspect' AND fleet_id IS NOT NULL GROUP BY fleet_id
), truck AS (
  SELECT fa.fleet_id, sum(fh.fuel_used_l) AS liter FROM fuel_hourly fh
  JOIN fleet_assignment fa ON fa.unit_id = fh.unit_id AND fh.hour_start >= fa.started_at AND fh.hour_start < coalesce(fa.ended_at, 'infinity')
  WHERE fh.hour_start >= {{FROM}} AND fh.hour_start < {{TO}} AND fa.fleet_id IS NOT NULL GROUP BY fa.fleet_id
), lf AS ({{LOADERFLEET}}
), loader AS (
  SELECT lf.fleet_id, sum(fh.fuel_used_l) AS liter FROM lf JOIN fuel_hourly fh ON fh.unit_id = lf.unit_id
  WHERE fh.hour_start >= {{FROM}} AND fh.hour_start < {{TO}} GROUP BY lf.fleet_id
)
SELECT p.fleet_id, p.material_code, p.volume, coalesce(t.liter, 0) + coalesce(l.liter, 0) AS liter
FROM prod p LEFT JOIN truck t USING (fleet_id) LEFT JOIN loader l USING (fleet_id) ORDER BY p.fleet_id`

// FuelByFleet is fuelByFleet: production and burned fuel per fleet (trucks by assignment history, the loader by loaderFleet).
func (r *Repository) FuelByFleet(ctx context.Context, from, to time.Time) ([]FuelFleetRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{v: []any{from, to}}
	return collect[FuelFleetRow](ctx, r.pool, "fuel by fleet", fill(fuelByFleetSQL, "LOADERFLEET", loaderFleetSQL, "FROM", "$1", "TO", "$2"), a)
}

// FuelHourlyUnit is fuelHourlyUnit: the fuel_hourly rows of one unit.
func (r *Repository) FuelHourlyUnit(ctx context.Context, unitID string, from, to time.Time) ([]FuelHourlyRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportFuelHourlyUnit(ctx, dbgen.ReportFuelHourlyUnitParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("fuel hourly unit", err)
	}
	return nonNil(rows), nil
}

// Refuels is refuels: the 500 latest refuel events, of one unit when unitID is not nil.
func (r *Repository) Refuels(ctx context.Context, from, to time.Time, unitID *string) ([]RefuelRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportRefuels(ctx, dbgen.ReportRefuelsParams{FromTs: from, ToTs: to, UnitID: unitID})
	if err != nil {
		return nil, wrap("refuels", err)
	}
	return nonNil(rows), nil
}

const cyclesByUnitSQL = `
WITH a AS (
  SELECT unit_id, max(dump_end_at) AS last_at, max(material_code) AS material_code,
         count(*)::int AS ritase, sum(payload) AS volume, avg(payload)::float8 AS avg_payload,
         avg(total_s) FILTER (WHERE total_s < $3::float8)::float8 AS avg_cycle_s, avg(queue_load_s)::float8 AS avg_queue_s
  FROM cycle WHERE dump_end_at >= $1 AND dump_end_at < $2 AND status <> 'suspect' {{GROUP}} GROUP BY unit_id
), c AS (
  -- operator/fleet/front dari ritase terakhir (lewat index unit, bukan array_agg yang mengurutkan semua baris)
  SELECT a.*, l.operator_id, l.fleet_id, l.load_geofence_id FROM a
  CROSS JOIN LATERAL (
    SELECT operator_id, fleet_id, load_geofence_id FROM cycle
    WHERE unit_id = a.unit_id AND dump_end_at = a.last_at AND status <> 'suspect' ORDER BY id DESC LIMIT 1
  ) l
), w AS (
  SELECT unit_id, (sum(seconds) / 3600)::float8 AS work_h FROM ({{SRC}}) s WHERE status IN ('operating', 'delay') GROUP BY unit_id
)
SELECT c.unit_id, o.full_name AS operator_name, c.fleet_id, g.name AS front_name, c.material_code, c.ritase, c.volume,
       c.avg_payload, c.avg_cycle_s, c.avg_queue_s, coalesce(w.work_h, 0) AS work_h
FROM c LEFT JOIN w USING (unit_id) LEFT JOIN operator o ON o.id = c.operator_id
LEFT JOIN geofence g ON g.id = c.load_geofence_id ORDER BY c.unit_id`

// CyclesByUnit is cyclesByUnit: ritase, volume, average cycle and work hours per unit, operator, fleet and loading
// front taken from the unit's last cycle.
func (r *Repository) CyclesByUnit(ctx context.Context, from, to time.Time, group string) ([]UnitCycleRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	limit, err := maxCycleS(ctx)
	if err != nil {
		return nil, err
	}
	a := &args{v: []any{from, to, limit}}
	src, err := r.stateSeconds(ctx, a, from, to)
	if err != nil {
		return nil, err
	}
	return collect[UnitCycleRow](ctx, r.pool, "cycles by unit", fill(cyclesByUnitSQL, "SRC", src, "GROUP", inGroupSQL(a, group, "cycle")), a)
}

// CyclesForUnit is cyclesForUnit: the 500 latest cycles of one unit, suspect ones included.
func (r *Repository) CyclesForUnit(ctx context.Context, unitID string, from, to time.Time, group string) ([]CycleRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportCyclesForUnit(ctx, dbgen.ReportCyclesForUnitParams{UnitID: unitID, FromTs: from, ToTs: to, HaulGroup: groupArg(group)})
	if err != nil {
		return nil, wrap("cycles for unit", err)
	}
	return nonNil(rows), nil
}

// Suspects is suspects: the 200 latest suspect cycles.
func (r *Repository) Suspects(ctx context.Context, from, to time.Time, group string) ([]SuspectRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportSuspects(ctx, dbgen.ReportSuspectsParams{FromTs: from, ToTs: to, HaulGroup: groupArg(group)})
	if err != nil {
		return nil, wrap("suspects", err)
	}
	return nonNil(rows), nil
}

const frontProductionSQL = `
SELECT c.load_geofence_id AS front_id, g.name AS front_name, sum(c.payload)::float8 AS volume,
       max(c.material_code) AS material_code, count(*)::int AS ritase
FROM cycle c JOIN geofence g ON g.id = c.load_geofence_id
WHERE c.dump_end_at >= $1 AND c.dump_end_at < $2 AND c.status <> 'suspect' {{GROUP}}
GROUP BY 1, 2 ORDER BY 1`

// FrontProduction is frontProduction: volume and ritase per loading front (excavators are not tracked since fleets are
// keyed on a front, old 9834d03).
func (r *Repository) FrontProduction(ctx context.Context, from, to time.Time, group string) ([]FrontRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{v: []any{from, to}}
	return collect[FrontRow](ctx, r.pool, "front production", fill(frontProductionSQL, "GROUP", inGroupSQL(a, group, "c")), a)
}

// Overspeeds is overspeeds: the 500 latest overspeed events, of one unit when unitID is not nil.
func (r *Repository) Overspeeds(ctx context.Context, from, to time.Time, unitID *string) ([]OverspeedRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportOverspeeds(ctx, dbgen.ReportOverspeedsParams{FromTs: from, ToTs: to, UnitID: unitID})
	if err != nil {
		return nil, wrap("overspeeds", err)
	}
	return nonNil(rows), nil
}

const operatorSafetySQL = `
WITH o AS (
  SELECT operator_id, count(*) FILTER (WHERE severity = 'minor')::int AS minor, count(*) FILTER (WHERE severity = 'major')::int AS major,
         count(*) FILTER (WHERE severity = 'critical')::int AS critical
  FROM overspeed_event WHERE started_at >= $1 AND started_at < $2 AND operator_id IS NOT NULL GROUP BY 1
), w AS (
  SELECT operator_id, (sum(seconds) / 3600)::float8 AS work_h FROM ({{SRC}}) s
  WHERE status IN ('operating', 'delay') AND operator_id IS NOT NULL GROUP BY 1
)
SELECT w.operator_id, op.full_name AS name, op.crew, coalesce(o.minor, 0) AS minor, coalesce(o.major, 0) AS major,
       coalesce(o.critical, 0) AS critical, w.work_h
FROM w JOIN operator op ON op.id = w.operator_id LEFT JOIN o USING (operator_id)
WHERE op.role IN ('operator', 'operator_spare') ORDER BY (coalesce(o.minor, 0) * 3 + coalesce(o.major, 0) * 8 + coalesce(o.critical, 0) * 20) DESC, w.work_h DESC`

// OperatorSafety is operatorSafety: overspeed counts and work hours per operator, worst first.
func (r *Repository) OperatorSafety(ctx context.Context, from, to time.Time) ([]OperatorSafetyRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	a := &args{v: []any{from, to}}
	src, err := r.stateSeconds(ctx, a, from, to)
	if err != nil {
		return nil, err
	}
	return collect[OperatorSafetyRow](ctx, r.pool, "operator safety", fill(operatorSafetySQL, "SRC", src), a)
}

// ZoneViolations is zoneViolations: the 100 latest geofence_violation alerts.
func (r *Repository) ZoneViolations(ctx context.Context, from, to time.Time) ([]ZoneViolationRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportZoneViolations(ctx, dbgen.ReportZoneViolationsParams{FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("zone violations", err)
	}
	return nonNil(rows), nil
}

// FatigueEvents is fatigueEvents: the 200 latest fatigue alerts (a dashcam event), of one unit when unitID is not nil.
func (r *Repository) FatigueEvents(ctx context.Context, from, to time.Time, unitID *string) ([]FatigueRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().ReportFatigueEvents(ctx, dbgen.ReportFatigueEventsParams{FromTs: from, ToTs: to, UnitID: unitID})
	if err != nil {
		return nil, wrap("fatigue events", err)
	}
	return nonNil(rows), nil
}

const breakdownSummarySQL = `
SELECT count(*)::int AS count,
       (avg(EXTRACT(EPOCH FROM (resolved_at - reported_at))) FILTER (WHERE resolved_at IS NOT NULL) / 60)::float8 AS mttr_min,
       (avg(EXTRACT(EPOCH FROM (acknowledged_at - reported_at))) FILTER (WHERE acknowledged_at IS NOT NULL) / 60)::float8 AS response_min
FROM breakdown WHERE reported_at >= $1 AND reported_at < $2 AND ($3::text[] IS NULL OR unit_id = ANY($3::text[]))`

// BreakdownStats is breakdownStats: breakdowns per category and the MTTR and response time of the period, of the given
// units only when unitIDs is not nil.
func (r *Repository) BreakdownStats(ctx context.Context, from, to time.Time, unitIDs []string) (BreakdownStats, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	cats, err := r.queries().ReportBreakdownCategoryStats(ctx, dbgen.ReportBreakdownCategoryStatsParams{FromTs: from, ToTs: to, UnitIds: unitIDs})
	if err != nil {
		return BreakdownStats{}, wrap("breakdown categories", err)
	}
	sum, err := collect[BreakdownSummary](ctx, r.pool, "breakdown summary", breakdownSummarySQL, &args{v: []any{from, to, unitIDs}})
	if err != nil {
		return BreakdownStats{}, err
	}
	out := BreakdownStats{Categories: nonNil(cats)} // `mttr[0] ?? { count: 0, ... }`: the aggregate always has one row
	if len(sum) > 0 {
		out.Summary = sum[0]
	}
	return out, nil
}

// UpdateOverspeed is updateOverspeed and resolveOverspeedAlert of the old repository in one transaction (issue #44: the
// event, the alert and the activity row are saved together or not at all). found is false when no event has the id
// (nothing is written); alertID is the alert that was resolved, nil when there was none or u.ResolveAlert is false.
func (r *Repository) UpdateOverspeed(ctx context.Context, u OverspeedUpdate) (found bool, alertID *int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.ReportUpdateOverspeed(ctx, dbgen.ReportUpdateOverspeedParams{
			Status: u.Status, Notes: u.Notes, UserID: u.UserID, At: u.At, ID: u.ID,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // not found: the transaction ends with nothing written
			}
			return err
		}
		found = true
		if !u.ResolveAlert {
			return nil
		}
		id, err := q.ReportResolveOverspeedAlert(ctx, dbgen.ReportResolveOverspeedAlertParams{At: u.At, UserID: u.UserID, ID: u.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		alertID = &id
		return q.ReportInsertAlertResolved(ctx, dbgen.ReportInsertAlertResolvedParams{AlertID: id, At: u.At, UserID: u.UserID, Note: u.AlertNote})
	})
	if err != nil {
		return false, nil, wrap("update overspeed", err)
	}
	return found, alertID, nil
}

// nonNil turns a nil slice into an empty one: sqlc returns nil for no rows, which would encode as null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
