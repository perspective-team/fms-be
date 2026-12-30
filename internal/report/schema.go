package report

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.
// Each DTO lists its fields in the order of the old object (the SELECT columns, then the keys the service added), and
// every fraction is a jsjson.Num, so the JSON is what JSON.stringify wrote.

// ReportPeriodDTO is `period` of every report: label, from, to (ISO instants) and the preset.
type ReportPeriodDTO struct {
	Label  string      `json:"label"`
	From   jsjson.Time `json:"from"`
	To     jsjson.Time `json:"to"`
	Preset string      `json:"preset"`
}

func periodDTO(p Period) ReportPeriodDTO {
	return ReportPeriodDTO{Label: p.Label, From: jsjson.Time(p.From), To: jsjson.Time(p.To), Preset: p.Preset}
}

func num(f float64) jsjson.Num { return jsjson.Num(f) }

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// ---- time model ----

// ReportTimeModelDTO is TimeModel of the old domain: seconds per bucket and the PA, UA and EU fractions (null when
// their denominator is 0).
type ReportTimeModelDTO struct {
	W       jsjson.Num  `json:"W"`
	S       jsjson.Num  `json:"S"`
	R       jsjson.Num  `json:"R"`
	T       jsjson.Num  `json:"T"`
	Delay   jsjson.Num  `json:"delay"`
	Offline jsjson.Num  `json:"offline"`
	EWH     jsjson.Num  `json:"EWH"`
	SRain   jsjson.Num  `json:"SRain"`
	PA      *jsjson.Num `json:"PA"`
	UA      *jsjson.Num `json:"UA"`
	EU      *jsjson.Num `json:"EU"`
}

// ReportClassTimeDTO is one entry of timeByClass: the class, its seconds per status (keys in the order the statuses
// first came up) and its time model.
type ReportClassTimeDTO struct {
	Cls     string                    `json:"cls"`
	Seconds jsjson.Object[jsjson.Num] `json:"seconds"`
	Model   ReportTimeModelDTO        `json:"model"`
}

// ReportAvailabilityDTO is `targets.availability_pct` of site.json.
type ReportAvailabilityDTO struct {
	PA jsjson.Num `json:"PA"`
	UA jsjson.Num `json:"UA"`
	EU jsjson.Num `json:"EU"`
}

// ---- overview ----

// ReportOverviewMaterialDTO is one entry of `production` of the overview.
type ReportOverviewMaterialDTO struct {
	MaterialCode  string      `json:"materialCode"`
	Name          string      `json:"name"`
	Unit          string      `json:"unit"`
	Kind          string      `json:"kind"`
	Color         string      `json:"color"`
	Actual        jsjson.Num  `json:"actual"`
	Target        jsjson.Num  `json:"target"`
	TargetPerHour *jsjson.Num `json:"targetPerHour"`
	Ritase        int32       `json:"ritase"`
}

// ReportHourlyDTO is one entry of `hourly`: the volume and ritase of one hour and material.
type ReportHourlyDTO struct {
	Hour         jsjson.Time `json:"hour"`
	MaterialCode string      `json:"materialCode"`
	Volume       jsjson.Num  `json:"volume"`
	Ritase       int32       `json:"ritase"`
}

// ReportFleetHourDTO is one entry of `fleetHourly`: the ritase of one hour and fleet.
type ReportFleetHourDTO struct {
	Hour    jsjson.Time `json:"hour"`
	FleetID string      `json:"fleetId"`
	Ritase  int32       `json:"ritase"`
}

// ReportConstraintDTO is one bar of the constraint pareto; Key is null on the merged "other" bar.
type ReportConstraintDTO struct {
	Label  string     `json:"label"`
	Key    *string    `json:"key"`
	Hours  jsjson.Num `json:"hours"`
	CumPct jsjson.Num `json:"cumPct"`
}

// ReportUnitModelDTO is one entry of `unitModels`: PA, UA, EU and EWH of a production unit.
type ReportUnitModelDTO struct {
	UnitID string      `json:"unitId"`
	Cls    string      `json:"cls"`
	PA     *jsjson.Num `json:"PA"`
	UA     *jsjson.Num `json:"UA"`
	EU     *jsjson.Num `json:"EU"`
	EWH    jsjson.Num  `json:"EWH"`
}

// ReportFuelUnitUsedDTO is one entry of `fuel.units` of the overview.
type ReportFuelUnitUsedDTO struct {
	UnitID string     `json:"unitId"`
	Cls    string     `json:"cls"`
	UsedL  jsjson.Num `json:"usedL"`
}

// ReportOverviewFuelDTO is `fuel` of the overview: the total burned liters and the liters per unit.
type ReportOverviewFuelDTO struct {
	TotalL jsjson.Num              `json:"totalL"`
	Units  []ReportFuelUnitUsedDTO `json:"units"`
}

// OverviewDTO is the object the old `overview` service returned (the route of the overview and the Excel reports use it).
// FuelRatio and FuelRatioTarget are objects keyed by material code, so they need the Huma aliases
// `jsjson.Object[*jsjson.Num]` and `jsjson.Object[jsjson.Num]` (see the task report).
type OverviewDTO struct {
	Period             ReportPeriodDTO             `json:"period"`
	Haul               *HaulReportDTO              `json:"haul" doc:"Null on a site without haul groups."`
	Production         []ReportOverviewMaterialDTO `json:"production"`
	StripRatio         *jsjson.Num                 `json:"stripRatio"`
	StripRatioPlan     jsjson.Num                  `json:"stripRatioPlan"`
	FuelRatio          jsjson.Object[*jsjson.Num]  `json:"fuelRatio"`
	FuelRatioTarget    jsjson.Object[jsjson.Num]   `json:"fuelRatioTarget"`
	AvailabilityTarget ReportAvailabilityDTO       `json:"availabilityTarget"`
	TimeModel          ReportTimeModelDTO          `json:"timeModel"`
	TimeByClass        []ReportClassTimeDTO        `json:"timeByClass"`
	RainS              jsjson.Num                  `json:"rainS"`
	Hourly             []ReportHourlyDTO           `json:"hourly"`
	Fleets             []ReportFleetCycleDTO       `json:"fleets"`
	FleetHourly        []ReportFleetHourDTO        `json:"fleetHourly"`
	Constraints        []ReportConstraintDTO       `json:"constraints"`
	UnitModels         []ReportUnitModelDTO        `json:"unitModels"`
	Fuel               ReportOverviewFuelDTO       `json:"fuel"`
}

// ---- hauling internal/external ----

// HaulFigurePlanDTO is the plan up to now and to the end of the period; null when a month has no plan.
type HaulFigurePlanDTO struct {
	Now  *jsjson.Num `json:"now"`
	Full *jsjson.Num `json:"full"`
}

// HaulFigureDTO is an actual with its plan.
type HaulFigureDTO struct {
	Actual jsjson.Num        `json:"actual"`
	Plan   HaulFigurePlanDTO `json:"plan"`
}

// HaulRatioDTO is the fuel ratio in liters per ton km.
type HaulRatioDTO struct {
	Actual *jsjson.Num `json:"actual"`
	Plan   *jsjson.Num `json:"plan"`
}

// HaulUnitsDTO is the average number of trucks per state over the period.
type HaulUnitsDTO struct {
	Running   jsjson.Num `json:"running"`
	Breakdown jsjson.Num `json:"breakdown"`
	Standby   jsjson.Num `json:"standby"`
}

// HaulGroupDTO is one haul group of the reports.
type HaulGroupDTO struct {
	Group      string        `json:"group" enum:"internal,external"`
	Ritase     jsjson.Num    `json:"ritase"`
	Production HaulFigureDTO `json:"production" doc:"Tons."`
	Fuel       HaulFigureDTO `json:"fuel" doc:"Liters."`
	Ewh        HaulFigureDTO `json:"ewh" doc:"Hours."`
	TonKm      jsjson.Num    `json:"tonKm"`
	FuelRatio  HaulRatioDTO  `json:"fuelRatio"`
	Units      HaulUnitsDTO  `json:"units"`
}

// HaulPointDTO is one point of the plan and actual chart.
type HaulPointDTO struct {
	T      jsjson.Time `json:"t"`
	Plan   *jsjson.Num `json:"plan"`
	Actual *jsjson.Num `json:"actual"`
}

// HaulReportDTO is `haul` of the overview.
type HaulReportDTO struct {
	View   string         `json:"view" enum:"internal,external,all"`
	Daily  bool           `json:"daily" doc:"The points are production days, else hours."`
	Groups []HaulGroupDTO `json:"groups"`
	Points []HaulPointDTO `json:"points"`
}

// HaulViewDTO is `haul` of the production report.
type HaulViewDTO struct {
	View string `json:"view" enum:"internal,external,all"`
}

// HaulFuelDTO is `haul` of the fuel report.
type HaulFuelDTO struct {
	View   string         `json:"view" enum:"internal,external,all"`
	Groups []HaulGroupDTO `json:"groups"`
}

// HaulQuery is the haul tab of a report. The old controller never refused a value: anything unknown is `all`.
type HaulQuery struct {
	Haul string `query:"haul" doc:"internal, external or all (default; also for an unknown value). Ignored on a site without haul groups."`
}

// HaulPeriodInput is the input of the reports with haul tabs.
type HaulPeriodInput struct {
	PeriodQuery
	HaulQuery
}

// Resolve checks the period.
func (in *HaulPeriodInput) Resolve(ctx huma.Context) []error { return in.PeriodQuery.Resolve(ctx) }

// ---- production ----

// ReportFleetCycleDTO is a FleetCycleRow: the average cycle times of one fleet.
type ReportFleetCycleDTO struct {
	FleetID      string      `json:"fleetId"`
	FleetName    string      `json:"fleetName"`
	MaterialCode string      `json:"materialCode"`
	Ritase       int32       `json:"ritase"`
	Volume       jsjson.Num  `json:"volume"`
	QueueLoadS   *jsjson.Num `json:"queueLoadS"`
	LoadS        *jsjson.Num `json:"loadS"`
	HaulS        *jsjson.Num `json:"haulS"`
	QueueDumpS   jsjson.Num  `json:"queueDumpS"`
	DumpS        *jsjson.Num `json:"dumpS"`
	ReturnS      *jsjson.Num `json:"returnS"`
	TotalS       *jsjson.Num `json:"totalS"`
	QueueHours   jsjson.Num  `json:"queueHours"`
}

// ReportUnitCycleDTO is a UnitCycleRow with ritPerHour added.
type ReportUnitCycleDTO struct {
	UnitID       string      `json:"unitId"`
	OperatorName *string     `json:"operatorName"`
	FleetID      *string     `json:"fleetId"`
	FrontName    *string     `json:"frontName"`
	MaterialCode string      `json:"materialCode"`
	Ritase       int32       `json:"ritase"`
	Volume       jsjson.Num  `json:"volume"`
	AvgPayload   jsjson.Num  `json:"avgPayload"`
	AvgCycleS    *jsjson.Num `json:"avgCycleS"`
	AvgQueueS    *jsjson.Num `json:"avgQueueS"`
	WorkH        jsjson.Num  `json:"workH"`
	RitPerHour   *jsjson.Num `json:"ritPerHour"`
}

// ReportDailyDTO is one entry of `daily`: volume, ritase and target of one production day and material.
type ReportDailyDTO struct {
	Day          string      `json:"day"`
	MaterialCode string      `json:"materialCode"`
	Volume       jsjson.Num  `json:"volume"`
	Ritase       int32       `json:"ritase"`
	Target       *jsjson.Num `json:"target"`
	// MaterialName is the master name of the code, the code itself when the material is gone (`nameOf.get(c) ?? c`).
	MaterialName string `json:"materialName"`
}

// ReportFrontDTO is one entry of `fronts`: volume and ritase of one loading front.
type ReportFrontDTO struct {
	FrontID      string     `json:"frontId"`
	FrontName    string     `json:"frontName"`
	Volume       jsjson.Num `json:"volume"`
	MaterialCode string     `json:"materialCode"`
	Ritase       int32      `json:"ritase"`
}

// ReportSuspectDTO is one suspect cycle ("Perlu dicek").
type ReportSuspectDTO struct {
	ID            int64       `json:"id"`
	UnitID        string      `json:"unitId"`
	DumpEndAt     jsjson.Time `json:"dumpEndAt"`
	SuspectReason *string     `json:"suspectReason"`
	FleetID       *string     `json:"fleetId"`
	Payload       jsjson.Num  `json:"payload"`
}

// ProductionDTO is the object of `production` (GET /api/production).
type ProductionDTO struct {
	Period   ReportPeriodDTO       `json:"period"`
	Haul     *HaulViewDTO          `json:"haul" doc:"Null on a site without haul groups."`
	Units    []ReportUnitCycleDTO  `json:"units"`
	Fleets   []ReportFleetCycleDTO `json:"fleets"`
	Daily    []ReportDailyDTO      `json:"daily"`
	Fronts   []ReportFrontDTO      `json:"fronts"`
	Suspects []ReportSuspectDTO    `json:"suspects"`
}

// ReportUnitCycleItemDTO is one cycle of a unit (GET /api/production/cycles).
type ReportUnitCycleItemDTO struct {
	ID            int64       `json:"id"`
	DumpEndAt     jsjson.Time `json:"dumpEndAt"`
	FleetID       *string     `json:"fleetId"`
	FrontName     *string     `json:"frontName"`
	Payload       jsjson.Num  `json:"payload"`
	PayloadSource string      `json:"payloadSource"`
	QueueLoadS    *int32      `json:"queueLoadS"`
	LoadS         *int32      `json:"loadS"`
	HaulS         *int32      `json:"haulS"`
	DumpS         *int32      `json:"dumpS"`
	ReturnS       *int32      `json:"returnS"`
	TotalS        *int32      `json:"totalS"`
	Status        string      `json:"status"`
	SuspectReason *string     `json:"suspectReason"`
	Source        string      `json:"source"`
}

// ---- fuel ----

// ReportFuelUnitDTO is a FuelUnitRow with rateLph and deviationPct added.
type ReportFuelUnitDTO struct {
	UnitID       string      `json:"unitId"`
	Cls          string      `json:"cls"`
	ModelID      string      `json:"modelId"`
	InL          jsjson.Num  `json:"inL"`
	OutL         jsjson.Num  `json:"outL"`
	UsedL        jsjson.Num  `json:"usedL"`
	EngineH      jsjson.Num  `json:"engineH"`
	IdleH        jsjson.Num  `json:"idleH"`
	IdleFuelL    jsjson.Num  `json:"idleFuelL"`
	StandardLph  *jsjson.Num `json:"standardLph"`
	RateLph      *jsjson.Num `json:"rateLph"`
	DeviationPct *jsjson.Num `json:"deviationPct"`
}

// ReportFuelFleetDTO is a FuelFleetRow with the material name and unit, the fuel ratio and its target added.
type ReportFuelFleetDTO struct {
	FleetID      string      `json:"fleetId"`
	MaterialCode string      `json:"materialCode"`
	Volume       jsjson.Num  `json:"volume"`
	Liter        jsjson.Num  `json:"liter"`
	MaterialName string      `json:"materialName"`
	MaterialUnit string      `json:"materialUnit"`
	TonKm        *jsjson.Num `json:"tonKm" doc:"Null on a site without haul groups; else ratio and target are liters per ton km."`
	Ratio        *jsjson.Num `json:"ratio"`
	Target       *jsjson.Num `json:"target"`
}

// ReportRefuelDTO is one refuel event; Flagged is set when the deviation is over the reconciliation threshold.
type ReportRefuelDTO struct {
	ID                 int64       `json:"id"`
	UnitID             string      `json:"unitId"`
	Ts                 jsjson.Time `json:"ts"`
	Liters             jsjson.Num  `json:"liters"`
	Hm                 *jsjson.Num `json:"hm"`
	ConsumedSincePrevL *jsjson.Num `json:"consumedSincePrevL"`
	DeviationPct       *jsjson.Num `json:"deviationPct"`
	Source             string      `json:"source"`
	Fuelman            *string     `json:"fuelman"`
	Flagged            bool        `json:"flagged"`
}

// FuelDTO is the object of `fuel` (GET /api/fuel).
type FuelDTO struct {
	Period    ReportPeriodDTO      `json:"period"`
	Threshold jsjson.Num           `json:"threshold"`
	Haul      *HaulFuelDTO         `json:"haul" doc:"Null on a site without haul groups."`
	Units     []ReportFuelUnitDTO  `json:"units"`
	Fleets    []ReportFuelFleetDTO `json:"fleets"`
	Refuels   []ReportRefuelDTO    `json:"refuels"`
}

// ReportFuelHourDTO is one hour of a unit (GET /api/fuel/units/{id}/hourly).
type ReportFuelHourDTO struct {
	Hour      jsjson.Time `json:"hour"`
	UsedL     jsjson.Num  `json:"usedL"`
	RateLph   *jsjson.Num `json:"rateLph"`
	IdleFuelL jsjson.Num  `json:"idleFuelL"`
}

// ---- safety ----

// ReportOverspeedDTO is an OverspeedRow with startedAt as an ISO instant.
type ReportOverspeedDTO struct {
	ID            int64       `json:"id"`
	UnitID        string      `json:"unitId"`
	OperatorID    *string     `json:"operatorId"`
	OperatorName  *string     `json:"operatorName"`
	StartedAt     jsjson.Time `json:"startedAt"`
	DurationS     *int32      `json:"durationS"`
	MaxSpeedKmh   jsjson.Num  `json:"maxSpeedKmh"`
	SpeedLimitKmh int16       `json:"speedLimitKmh"`
	Severity      string      `json:"severity"`
	LocationLabel *string     `json:"locationLabel"`
	Lon           jsjson.Num  `json:"lon"`
	Lat           jsjson.Num  `json:"lat"`
	Status        string      `json:"status"`
	Notes         *string     `json:"notes"`
	HandledBy     *string     `json:"handledBy"`
}

// ReportOperatorSafetyDTO is an OperatorSafetyRow with the safety score and the events per 100 hours added.
type ReportOperatorSafetyDTO struct {
	OperatorID string      `json:"operatorId"`
	Name       string      `json:"name"`
	Crew       string      `json:"crew"`
	Minor      int32       `json:"minor"`
	Major      int32       `json:"major"`
	Critical   int32       `json:"critical"`
	WorkH      jsjson.Num  `json:"workH"`
	Score      *jsjson.Num `json:"score"`
	Per100h    jsjson.Num  `json:"per100h"`
}

// ReportZoneViolationDTO is one geofence violation alert.
type ReportZoneViolationDTO struct {
	ID            int64       `json:"id"`
	UnitID        *string     `json:"unitId"`
	Title         string      `json:"title"`
	LocationLabel *string     `json:"locationLabel"`
	CreatedAt     jsjson.Time `json:"createdAt"`
	Status        string      `json:"status"`
}

// ReportFatigueDTO is one fatigue alert of the dashcam.
type ReportFatigueDTO struct {
	ID            int64       `json:"id"`
	UnitID        *string     `json:"unitId"`
	OperatorName  *string     `json:"operatorName"`
	Severity      string      `json:"severity"`
	LocationLabel *string     `json:"locationLabel"`
	CreatedAt     jsjson.Time `json:"createdAt"`
	Status        string      `json:"status"`
}

// ReportSeverityCountsDTO is `counts`: overspeed events per level.
type ReportSeverityCountsDTO struct {
	Minor    int `json:"minor"`
	Major    int `json:"major"`
	Critical int `json:"critical"`
}

// SafetyDTO is the object of `safety` (GET /api/safety).
type SafetyDTO struct {
	Period     ReportPeriodDTO           `json:"period"`
	Events     []ReportOverspeedDTO      `json:"events"`
	Operators  []ReportOperatorSafetyDTO `json:"operators"`
	Violations []ReportZoneViolationDTO  `json:"violations"`
	Fatigue    []ReportFatigueDTO        `json:"fatigue"`
	Counts     ReportSeverityCountsDTO   `json:"counts"`
}

// ---- breakdown stats ----

// ReportBreakdownCategoryDTO is one category of the breakdown stats.
type ReportBreakdownCategoryDTO struct {
	Code  string     `json:"code"`
	Name  string     `json:"name"`
	Count int32      `json:"count"`
	Hours jsjson.Num `json:"hours"`
}

// ReportBreakdownSummaryDTO is `summary`: the number of breakdowns, the mean repair time and the mean response time in minutes.
type ReportBreakdownSummaryDTO struct {
	Count       int32       `json:"count"`
	MttrMin     *jsjson.Num `json:"mttrMin"`
	ResponseMin *jsjson.Num `json:"responseMin"`
}

// ReportBreakdownUnitDTO is one entry of `perUnit`: PA, UA, EWH and the breakdown hours of a production unit.
type ReportBreakdownUnitDTO struct {
	UnitID     string      `json:"unitId"`
	Cls        string      `json:"cls"`
	PA         *jsjson.Num `json:"pa"`
	UA         *jsjson.Num `json:"ua"`
	EwhH       jsjson.Num  `json:"ewhH"`
	BreakdownH jsjson.Num  `json:"breakdownH"`
}

// BreakdownStatsDTO is the object of `breakdownStats` (GET /api/breakdowns/stats).
type BreakdownStatsDTO struct {
	Period     ReportPeriodDTO              `json:"period"`
	Categories []ReportBreakdownCategoryDTO `json:"categories"`
	Summary    ReportBreakdownSummaryDTO    `json:"summary"`
	MtbfH      *jsjson.Num                  `json:"mtbfH"`
	PerUnit    []ReportBreakdownUnitDTO     `json:"perUnit"`
}

// ---- fleet hourly report ----

// ReportShiftDTO is `shift` of the fleet report: the name and start of the last shift of the period.
type ReportShiftDTO struct {
	Name  string      `json:"name"`
	Start jsjson.Time `json:"start"`
}

// ReportFleetHourlyDTO is one fleet of the fleet report: the plan and the actual per hour slot of the shift.
type ReportFleetHourlyDTO struct {
	FleetID      string        `json:"fleetId"`
	FleetName    string        `json:"fleetName"`
	FrontName    string        `json:"frontName"`
	MaterialCode string        `json:"materialCode"`
	PlanPerHour  *jsjson.Num   `json:"planPerHour"`
	Actual       []*jsjson.Num `json:"actual"`
	Volume       jsjson.Num    `json:"volume"`
	Problem      *string       `json:"problem"`
}

// ReportFleetMaterialDTO is one material of the fleet report with its fleets.
type ReportFleetMaterialDTO struct {
	Code   string                 `json:"code"`
	Name   string                 `json:"name"`
	Fleets []ReportFleetHourlyDTO `json:"fleets"`
}

// FleetHourlyDTO is the object of `fleetHourlyReport`: it feeds the production Excel report.
type FleetHourlyDTO struct {
	Shift      *ReportShiftDTO          `json:"shift"`
	SlotLabels []string                 `json:"slotLabels"`
	Materials  []ReportFleetMaterialDTO `json:"materials"`
}

// ---- inputs ----

// Patterns and zod texts of the inputs (S:domain-enums.ts UNIT_ID_RE, M:reports/reports.controller.ts).
var unitIDRe = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)

const (
	msgUnitID  = "Kode unit tidak valid"
	maxNoteLen = 500
	// patternPrefix is Huma's text for a failed pattern; httpx renders it as zod's "String tidak valid: harus sesuai pola".
	patternPrefix = "expected string to match pattern "
)

// overspeedStatuses are the values of z.enum(['acknowledged', 'coached', 'closed']).
var overspeedStatuses = []string{"acknowledged", "coached", "closed"}

// PeriodInput is the input of the routes that take only the period (safety, breakdown stats), checked
// like periodQuery.
type PeriodInput struct{ PeriodQuery }

// UnitCyclesInput is GET /api/production/cycles?unit=: the unit is checked before the period (unitCyclesController).
type UnitCyclesInput struct {
	PeriodQuery
	HaulQuery
	Unit string `query:"unit" doc:"Unit code (required), for example DT-101."`
}

// Resolve checks the unit like `z.string().regex(UNIT_ID_RE, tr('Kode unit tidak valid')).parse(searchParams.get('unit'))`
// (a missing unit is received null, a bare parse so no path), then the period.
func (in *UnitCyclesInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	v := u.Query()
	switch {
	case !v.Has("unit"):
		return []error{&huma.ErrorDetail{Message: zodx.InvalidType(zodx.TypeString, zodx.MissingQuery).Text(ctx.Context())}}
	case !unitIDRe.MatchString(v.Get("unit")) && i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN:
		// old bug kept: tr() ran when the schema was built, so the English text is not in the dictionary and the old
		// zodMessage re-renders zod's own pattern text instead of "Invalid unit code"
		return []error{&huma.ErrorDetail{Message: patternPrefix + unitIDRe.String()}}
	case !unitIDRe.MatchString(v.Get("unit")):
		return []error{&huma.ErrorDetail{Message: i18n.Tr(ctx.Context(), msgUnitID)}}
	}
	return in.PeriodQuery.Resolve(ctx)
}

// FuelHourlyInput is GET /api/fuel/units/{id}/hourly: the id is checked before the period (fuelHourlyController).
type FuelHourlyInput struct {
	PeriodQuery
	ID string `path:"id" doc:"Unit code, for example DT-101."`
}

// Resolve checks the id like `z.string().regex(UNIT_ID_RE).parse(rawId)` (zod's own pattern text, no path), then the period.
func (in *FuelHourlyInput) Resolve(ctx huma.Context) []error {
	if !unitIDRe.MatchString(in.ID) {
		return []error{&huma.ErrorDetail{Message: patternPrefix + unitIDRe.String()}}
	}
	return in.PeriodQuery.Resolve(ctx)
}

// OverspeedPatchBody is overspeedUpdate: the new status and an optional note (trimmed, at most 500 characters). Status has
// no `enum` tag on purpose: Huma validates the body before Resolve, which would report a bad status before a bad id, and
// the old controller checked the id first. Resolve checks the enum after the id. (SkipValidateBody was tried and refused:
// a body that is not JSON would then be a 422 VALIDATION instead of the old 400 BAD_REQUEST.)
type OverspeedPatchBody struct {
	Status *string `json:"status,omitempty" doc:"Required. New status of the event: acknowledged, coached or closed."`
	Notes  *string `json:"notes,omitempty" doc:"Optional note, trimmed, at most 500 characters."`
}

// OverspeedPatchInput is PATCH /api/safety/overspeed/{id}.
type OverspeedPatchInput struct {
	ID   string `path:"id" doc:"Overspeed event id (a positive integer)."`
	Body OverspeedPatchBody
	id   int64
}

// Resolve is `z.coerce.number().int().positive().parse(rawId)` (a bare parse, no path), then the body checks that Huma's
// tags cannot say in the old order: the status enum (a missing status reads like the zod enum), then the note trimmed
// before its length check. A bad id with a bad status or a long note reports the id only.
// shortcut: Huma still reads the body before Resolve, so a wrong JSON TYPE (`"status": 5`, `"notes": 5`) is reported
// before a bad id, where the old controller reported the id; upgrade if a client ever sends both wrong.
// shortcut: JS Number also reads "0x1A", "0b11", "0o7" and "Infinity", and "1e400" is Infinity there; the first four
// are NaN here (a refused id either way) and 1e400 is refused as NaN too, with the same 400 but another detail text.
func (in *OverspeedPatchInput) Resolve(_ huma.Context) []error {
	id, errs := zodx.PositiveID(in.ID)
	if errs != nil {
		return errs
	}
	in.id = id
	b := &in.Body
	if b.Status == nil || !slices.Contains(overspeedStatuses, *b.Status) {
		got := ""
		if b.Status != nil {
			got = *b.Status
		}
		return []error{&huma.ErrorDetail{
			Location: "body.status", Message: `expected value to be one of "` + strings.Join(overspeedStatuses, ", ") + `"`, Value: got,
		}}
	}
	if b.Notes != nil {
		*b.Notes = jsstr.Trim(*b.Notes)
		if jsstr.CodePoints(*b.Notes) > maxNoteLen {
			return []error{&huma.ErrorDetail{Location: "body.notes", Message: "expected length <= " + strconv.Itoa(maxNoteLen)}}
		}
	}
	return nil
}

// ---- outputs ----

// ProductionOutput is the response of GET /api/production: {"data": ...}.
type ProductionOutput struct {
	Body struct {
		Data ProductionDTO `json:"data"`
	}
}

// UnitCyclesOutput is the response of GET /api/production/cycles.
type UnitCyclesOutput struct {
	Body struct {
		Data []ReportUnitCycleItemDTO `json:"data"`
	}
}

// FuelOutput is the response of GET /api/fuel.
type FuelOutput struct {
	Body struct {
		Data FuelDTO `json:"data"`
	}
}

// FuelHourlyOutput is the response of GET /api/fuel/units/{id}/hourly.
type FuelHourlyOutput struct {
	Body struct {
		Data []ReportFuelHourDTO `json:"data"`
	}
}

// SafetyOutput is the response of GET /api/safety.
type SafetyOutput struct {
	Body struct {
		Data SafetyDTO `json:"data"`
	}
}

// BreakdownStatsOutput is the response of GET /api/breakdowns/stats.
type BreakdownStatsOutput struct {
	Body struct {
		Data BreakdownStatsDTO `json:"data"`
	}
}

// OverspeedPatchDTO is the answer of the overspeed patch: the id and the new status.
type OverspeedPatchDTO struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

// OverspeedPatchOutput is the response of PATCH /api/safety/overspeed/{id}.
type OverspeedPatchOutput struct {
	Body struct {
		Data OverspeedPatchDTO `json:"data"`
	}
}
