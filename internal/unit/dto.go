package unit

import (
	"github.com/perspective-team/fms-be/internal/attendance"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash. Each
// DTO lists its fields in the order of the old object (the SELECT columns, then the keys the service added), and every
// fraction is a jsjson.Num, so the JSON is what JSON.stringify wrote. A float64 that can be null is a *jsjson.Num.

func num(f float64) jsjson.Num { return jsjson.Num(f) }

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// ---- list, stats, summary ----

// UnitRowDTO is one unit of GET /api/units (UnitRow of the old repository).
type UnitRowDTO struct {
	ID            string      `json:"id"`
	Cls           string      `json:"cls"`
	ModelID       string      `json:"modelId"`
	Brand         string      `json:"brand"`
	Model         string      `json:"model"`
	Icon          string      `json:"icon"`
	Year          *int16      `json:"year"`
	Role          *string     `json:"role"`
	FleetID       *string     `json:"fleetId"`
	HasTablet     bool        `json:"hasTablet"`
	HasDashcam    bool        `json:"hasDashcam"`
	PayloadSource *string     `json:"payloadSource"`
	RatedPayloadT *jsjson.Num `json:"ratedPayloadT"`
	CrewAID       *string     `json:"crewAId"`
	CrewAName     *string     `json:"crewAName"`
	CrewBID       *string     `json:"crewBId"`
	CrewBName     *string     `json:"crewBName"`
}

// UnitStatsDTO is GET /api/units/{id}: the stats of the running shift (getUnitShiftStats).
type UnitStatsDTO struct {
	ShiftDate                string          `json:"shiftDate"`
	ShiftCode                string          `json:"shiftCode"`
	Ritase                   int32           `json:"ritase"`
	Volume                   jsjson.Num      `json:"volume"`
	AvgCycleS                *jsjson.Num     `json:"avgCycleS"`
	AvgQueueS                *jsjson.Num     `json:"avgQueueS"`
	FuelUsedL                jsjson.Num      `json:"fuelUsedL"`
	Overspeed                int32           `json:"overspeed"`
	HmLast                   *jsjson.Num     `json:"hmLast"`
	HmBreakdown              *jsjson.Num     `json:"hmBreakdown"`
	HmBreakdownAt            *jsjson.Time    `json:"hmBreakdownAt"`
	HmBreakdownEngineSeconds *int32          `json:"hmBreakdownEngineSeconds"`
	LoginAt                  *jsjson.Time    `json:"loginAt"`
	ExpectedOperatorID       *string         `json:"expectedOperatorId" doc:"Operator the control room picked for the unit, not logged in on the tablet yet."`
	Live                     *UnitLiveNowDTO `json:"live" doc:"Null when the unit has no live data."`
}

// UnitLiveNowDTO is `live` of the stats.
type UnitLiveNowDTO struct {
	FuelLph *jsjson.Num `json:"fuelLph"`
	Ts      string      `json:"ts"`
}

// UnitSummaryRowDTO is one row of GET /api/units/summary; the volume and the fuel are null without the access key.
type UnitSummaryRowDTO struct {
	UnitID       string      `json:"unitId"`
	Volume       *jsjson.Num `json:"volume"`
	MaterialUnit *string     `json:"materialUnit"`
	FuelUsedL    *jsjson.Num `json:"fuelUsedL"`
	HmLast       jsjson.Num  `json:"hmLast"`
}

// UnitSummaryPeriodDTO is `period` of the summary: label, from and to.
type UnitSummaryPeriodDTO struct {
	Label string      `json:"label"`
	From  jsjson.Time `json:"from"`
	To    jsjson.Time `json:"to"`
}

// UnitSummaryDTO is GET /api/units/summary.
type UnitSummaryDTO struct {
	Period UnitSummaryPeriodDTO `json:"period"`
	Rows   []UnitSummaryRowDTO  `json:"rows"`
}

// ---- tabs ----

// UnitPeriodDTO is `period` of every tab: the key, the label and the range.
type UnitPeriodDTO struct {
	Key   string      `json:"key"`
	Label string      `json:"label"`
	From  jsjson.Time `json:"from"`
	To    jsjson.Time `json:"to"`
}

func periodDTO(r Range) UnitPeriodDTO {
	return UnitPeriodDTO{Key: r.Key, Label: r.Label, From: jsjson.Time(r.From), To: jsjson.Time(r.To)}
}

// UnitTimeModelDTO is the part of the time model the tab shows (PA, UA, EU, EWH).
type UnitTimeModelDTO struct {
	PA  *jsjson.Num `json:"PA"`
	UA  *jsjson.Num `json:"UA"`
	EU  *jsjson.Num `json:"EU"`
	EWH jsjson.Num  `json:"EWH"`
}

// UnitHoursDTO is `hours` of the performance tab: seconds per bucket.
type UnitHoursDTO struct {
	Operating jsjson.Num `json:"operating"`
	Delay     jsjson.Num `json:"delay"`
	Standby   jsjson.Num `json:"standby"`
	Breakdown jsjson.Num `json:"breakdown"`
}

// UnitPhasesDTO is `phases` of the performance tab: the average seconds of each cycle phase.
type UnitPhasesDTO struct {
	QueueLoadS *jsjson.Num `json:"queueLoadS"`
	LoadS      *jsjson.Num `json:"loadS"`
	HaulS      *jsjson.Num `json:"haulS"`
	QueueDumpS *jsjson.Num `json:"queueDumpS"`
	DumpS      *jsjson.Num `json:"dumpS"`
	ReturnS    *jsjson.Num `json:"returnS"`
}

// UnitDailyDTO is one production day of the performance tab.
type UnitDailyDTO struct {
	Date   string     `json:"date"`
	Ritase int32      `json:"ritase"`
	Volume jsjson.Num `json:"volume"`
}

// UnitPerformanceDTO is GET /api/units/{id}/performance (UnitPerformance).
type UnitPerformanceDTO struct {
	Period       UnitPeriodDTO    `json:"period"`
	AsLoader     bool             `json:"asLoader"`
	MaterialUnit *string          `json:"materialUnit"`
	Ritase       *int32           `json:"ritase"`
	Volume       jsjson.Num       `json:"volume"`
	RitPerHour   *jsjson.Num      `json:"ritPerHour"`
	AvgCycleS    *jsjson.Num      `json:"avgCycleS"`
	Model        UnitTimeModelDTO `json:"model"`
	Hours        UnitHoursDTO     `json:"hours"`
	Phases       *UnitPhasesDTO   `json:"phases"`
	Daily        []UnitDailyDTO   `json:"daily"`
}

// UnitOverspeedDTO is one overspeed event of the safety tab.
type UnitOverspeedDTO struct {
	ID            int64       `json:"id"`
	StartedAt     jsjson.Time `json:"startedAt"`
	LocationLabel *string     `json:"locationLabel"`
	MaxSpeedKmh   jsjson.Num  `json:"maxSpeedKmh"`
	SpeedLimitKmh int16       `json:"speedLimitKmh"`
	Severity      string      `json:"severity"`
	OperatorName  *string     `json:"operatorName"`
}

// UnitFatigueDTO is one fatigue alert of the safety tab.
type UnitFatigueDTO struct {
	ID            int64       `json:"id"`
	CreatedAt     jsjson.Time `json:"createdAt"`
	Severity      string      `json:"severity"`
	LocationLabel *string     `json:"locationLabel"`
	OperatorName  *string     `json:"operatorName"`
	Status        string      `json:"status"`
}

// UnitSessionDTO is one operator session of the safety tab with its P2H and fit check.
type UnitSessionDTO struct {
	ID           int64                       `json:"id"`
	LoginAt      jsjson.Time                 `json:"loginAt"`
	LogoutAt     *jsjson.Time                `json:"logoutAt"`
	OperatorName string                      `json:"operatorName"`
	P2H          string                      `json:"p2h"`
	P2HFailed    []attendance.P2HFindingView `json:"p2hFailed" doc:"Stop items (the P2H did not pass)."`
	P2HWarnings  []attendance.P2HFindingView `json:"p2hWarnings" doc:"May-go items (repair by the deadline)."`
	FitRisks     []string                    `json:"fitRisks" doc:"Risky answers of the fit form (empty: fit), null: not filled in."`
}

// UnitSafetyDTO is GET /api/units/{id}/safety (UnitSafety).
type UnitSafetyDTO struct {
	Period     UnitPeriodDTO      `json:"period"`
	Overspeeds []UnitOverspeedDTO `json:"overspeeds"`
	Fatigue    []UnitFatigueDTO   `json:"fatigue"`
	Sessions   []UnitSessionDTO   `json:"sessions"`
}

// UnitReliabilityDTO is `reliability` of the maintenance tab: the number of breakdowns, MTBF and MTTR in hours.
type UnitReliabilityDTO struct {
	Count int         `json:"count"`
	MtbfH *jsjson.Num `json:"mtbfH"`
	MttrH *jsjson.Num `json:"mttrH"`
}

// UnitBreakdownDTO is one breakdown of the maintenance tab and the history: the columns of breakdownHistory with the
// two times as ISO instants (in place) and `seconds` added at the end.
type UnitBreakdownDTO struct {
	ID            int64        `json:"id"`
	CategoryCode  string       `json:"categoryCode"`
	CategoryName  string       `json:"categoryName"`
	Description   *string      `json:"description"`
	Status        string       `json:"status"`
	Source        string       `json:"source"`
	LocationLabel *string      `json:"locationLabel"`
	AssignedTo    *string      `json:"assignedTo"`
	OperatorName  *string      `json:"operatorName"`
	ReportedAt    jsjson.Time  `json:"reportedAt"`
	ResolvedAt    *jsjson.Time `json:"resolvedAt"`
	HmAtReport    *jsjson.Num  `json:"hmAtReport"`
	HmAtResolve   *jsjson.Num  `json:"hmAtResolve"`
	EngineSeconds *int32       `json:"engineSeconds"`
	Seconds       jsjson.Num   `json:"seconds"`
}

// UnitMaintenanceDTO is GET /api/units/{id}/maintenance (UnitMaintenance).
type UnitMaintenanceDTO struct {
	Period      UnitPeriodDTO      `json:"period"`
	Reliability UnitReliabilityDTO `json:"reliability"`
	Breakdowns  []UnitBreakdownDTO `json:"breakdowns"`
}

// UnitFuelPointDTO is one bar of the fuel series: an hour (ISO) or a production day (date), and the liters.
type UnitFuelPointDTO struct {
	At    string     `json:"at"`
	UsedL jsjson.Num `json:"usedL"`
}

// UnitRefuelDTO is one refuel event of the fuel tab.
type UnitRefuelDTO struct {
	ID           int64       `json:"id"`
	Ts           jsjson.Time `json:"ts"`
	Liters       jsjson.Num  `json:"liters"`
	Hm           *jsjson.Num `json:"hm"`
	Source       string      `json:"source"`
	Fuelman      *string     `json:"fuelman"`
	DeviationPct *jsjson.Num `json:"deviationPct"`
}

// UnitFuelDTO is GET /api/units/{id}/fuel (UnitFuel).
type UnitFuelDTO struct {
	Period       UnitPeriodDTO      `json:"period"`
	UsedL        jsjson.Num         `json:"usedL"`
	RateLph      *jsjson.Num        `json:"rateLph"`
	LPerUnit     *jsjson.Num        `json:"lPerUnit"`
	MaterialUnit *string            `json:"materialUnit"`
	IdleFuelL    jsjson.Num         `json:"idleFuelL"`
	Bucket       string             `json:"bucket"`
	Series       []UnitFuelPointDTO `json:"series"`
	Refuels      []UnitRefuelDTO    `json:"refuels"`
}

// ---- history ----

// UnitSegmentDTO is one span of the daily bar: a status and its range.
type UnitSegmentDTO struct {
	Status string      `json:"status"`
	From   jsjson.Time `json:"from"`
	To     jsjson.Time `json:"to"`
}

// UnitHistoryDayDTO is one calendar day of the site in the history.
type UnitHistoryDayDTO struct {
	Date     string           `json:"date"`
	Start    jsjson.Time      `json:"start" doc:"Start of the calendar day."`
	Begin    jsjson.Time      `json:"begin" doc:"Start of the part of the day that is in the period."`
	End      jsjson.Time      `json:"end" doc:"End of the part of the day that is in the period."`
	Ritase   int32            `json:"ritase"`
	Segments []UnitSegmentDTO `json:"segments"`
}

// UnitTotalDTO is the exact seconds and the number of spans of one status.
type UnitTotalDTO struct {
	Status  string     `json:"status"`
	Times   int32      `json:"times"`
	Seconds jsjson.Num `json:"seconds"`
}

// UnitEventDTO is one non-operating span of 5 minutes or more.
type UnitEventDTO struct {
	Status       string      `json:"status"`
	ReasonCode   *string     `json:"reasonCode"`
	ReasonName   *string     `json:"reasonName"`
	OperatorName *string     `json:"operatorName"`
	StartedAt    jsjson.Time `json:"startedAt"`
	EndedAt      jsjson.Time `json:"endedAt"`
	Seconds      jsjson.Num  `json:"seconds"`
	Ongoing      bool        `json:"ongoing"`
}

// UnitWindowOperatorDTO is one operator who logged in on the unit in the history window.
type UnitWindowOperatorDTO struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Sessions    int32       `json:"sessions"`
	Seconds     jsjson.Num  `json:"seconds"`
	LastLoginAt jsjson.Time `json:"lastLoginAt"`
}

// UnitHistoryDTO is GET /api/units/{id}/history (getUnitHistory).
type UnitHistoryDTO struct {
	UnitID     string                  `json:"unitId"`
	From       jsjson.Time             `json:"from"`
	To         jsjson.Time             `json:"to"`
	Days       []UnitHistoryDayDTO     `json:"days"`
	Totals     []UnitTotalDTO          `json:"totals"`
	Events     []UnitEventDTO          `json:"events"`
	Breakdowns []UnitBreakdownDTO      `json:"breakdowns"`
	Operators  []UnitWindowOperatorDTO `json:"operators"`
}

// ---- track ----

// UnitTrackPointDTO is one GPS point: the time in epoch ms, the position, the speed and the heading.
type UnitTrackPointDTO struct {
	T   int64      `json:"t"`
	Lon jsjson.Num `json:"lon"`
	Lat jsjson.Num `json:"lat"`
	Spd jsjson.Num `json:"spd"`
	Hdg *int16     `json:"hdg"`
}

// UnitTrackEventDTO is one marker of the playback.
type UnitTrackEventDTO struct {
	Ts    jsjson.Time `json:"ts"`
	Kind  string      `json:"kind"`
	Label string      `json:"label"`
}

// UnitTrackSpanDTO is one span of the activity band: the range in epoch ms, the status, the activity and the reason.
type UnitTrackSpanDTO struct {
	From   int64   `json:"from"`
	To     int64   `json:"to"`
	St     string  `json:"st"`
	Act    *string `json:"act"`
	Rs     *string `json:"rs"`
	RsName *string `json:"rsName"`
}

// UnitTrackDTO is GET /api/units/{id}/track.
type UnitTrackDTO struct {
	UnitID   string              `json:"unitId"`
	From     jsjson.Time         `json:"from"`
	To       jsjson.Time         `json:"to"`
	Points   []UnitTrackPointDTO `json:"points"`
	Events   []UnitTrackEventDTO `json:"events"`
	Activity []UnitTrackSpanDTO  `json:"activity"`
}
