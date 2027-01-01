package tablet

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/master"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// rawJSON is stored JSON (jsonb, a Redis value) sent as it is: the encoder only compacts it, which equals the old
// JSON.stringify(JSON.parse(text)) for the canonical text Postgres and the worker write. Empty is null.
type rawJSON struct{ b []byte }

// MarshalJSON writes the stored JSON.
func (r rawJSON) MarshalJSON() ([]byte, error) {
	if len(r.b) == 0 {
		return []byte("null"), nil
	}
	return r.b, nil
}

// StateDTO is the state() literal, tablet.service.ts:760-815, in its key order. Raw fields are stored JSON (jsonb, the
// live Redis value) sent as they are.
type StateDTO struct {
	Now                 jsjson.Time               `json:"now"`
	Shift               StateShiftDTO             `json:"shift"`
	Session             StateSessionDTO           `json:"session"`
	Unit                *StateUnitDTO             `json:"unit"`
	Operator            *StateOperatorDTO         `json:"operator"`
	Fleet               *StateFleetDTO            `json:"fleet"`
	Live                rawJSON                   `json:"live"`
	Ritase              int32                     `json:"ritase" doc:"Trips of this operator in the shift of ritaseToday, on any unit. live.rit stays the count of the unit."`
	RitaseToday         StateRitaseTodayDTO       `json:"ritaseToday"`
	DelayCodes          []StateDelayCodeDTO       `json:"delayCodes"`
	QuickMessages       []master.QuickMessage     `json:"quickMessages"`
	BreakdownCategories []master.Category         `json:"breakdownCategories"`
	Messages            []chat.MessageDTO         `json:"messages"`
	Broadcasts          []chat.MessageDTO         `json:"broadcasts"`
	Breakdown           *breakdown.BreakdownDTO   `json:"breakdown"`
	Rules               StateRulesDTO             `json:"rules"`
	Orders              []dispatch.OrderDTO       `json:"orders"`
	OrderRoute          *StateOrderRouteDTO       `json:"orderRoute"`
	Assignment          dispatch.TabletAssignment `json:"assignment"`
	P2h                 StateP2hDTO               `json:"p2h"`
	FitCheck            StateFitCheckDTO          `json:"fitCheck"`
	Loaders             *jsjson.Object[*string]   `json:"loaders"`
}

// StateShiftDTO is `shift` (tablet.service.ts:762); endsAt is the end of the session's own shift.
type StateShiftDTO struct {
	Code     string      `json:"code"`
	Name     string      `json:"name"`
	Date     string      `json:"date"`
	Theme    string      `json:"theme"`
	EndsAt   jsjson.Time `json:"endsAt"`
	TimeZone string      `json:"timeZone" doc:"Time zone of the site (IANA). Show every time in this zone."`
	TzLabel  string      `json:"tzLabel" doc:"Short label of the zone, for example WITA."`
}

// StateRitaseTodayDTO is the ritase of the production day beside the one of the shift. The shift is the running one, or the
// next one after an early login.
type StateRitaseTodayDTO struct {
	OperatorDay   int32       `json:"operatorDay"`
	OperatorShift int32       `json:"operatorShift"`
	UnitDay       int32       `json:"unitDay"`
	ShiftDate     string      `json:"shiftDate"`
	ShiftCode     string      `json:"shiftCode" enum:"DS,NS"`
	ResetAt       jsjson.Time `json:"resetAt" doc:"End of this shift: fetch the state again then, the counts move to the next shift."`
}

// StateSessionDTO is `session` (tablet.service.ts:770).
type StateSessionDTO struct {
	ID          int64       `json:"id"`
	LoginAt     jsjson.Time `json:"loginAt"`
	HmStart     *jsjson.Num `json:"hmStart"`
	UnitKind    string      `json:"unitKind"`
	WorkStarted bool        `json:"workStarted"`
}

// StateUnitDTO is the unit row of tabletContext (columns id, cls, brand, model, icon, payload, fleet_id).
type StateUnitDTO struct {
	ID      string  `json:"id"`
	Cls     string  `json:"cls"`
	Brand   string  `json:"brand"`
	Model   string  `json:"model"`
	Icon    string  `json:"icon"`
	Payload rawJSON `json:"payload"`
	FleetID *string `json:"fleetId"`
}

// StateOperatorDTO is `{...ctx.operator, photoUpdatedAt}` (tablet.service.ts:778; columns id, name, employee_no, crew,
// photo_updated_at).
type StateOperatorDTO struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	EmployeeNo     *string      `json:"employeeNo"`
	Crew           string       `json:"crew"`
	PhotoUpdatedAt *jsjson.Time `json:"photoUpdatedAt"`
}

// StateFleetDTO is `{...f, haulSteps, retSteps}` (tablet.service.ts:745): the fleet row without the route edges and
// start nodes.
type StateFleetDTO struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	LoaderUnitID *string   `json:"loaderUnitId"` // null: fleet keyed on a front
	MaterialCode string    `json:"materialCode"`
	MaterialUnit string    `json:"materialUnit"`
	LoadName     *string   `json:"loadName"`
	DumpName     *string   `json:"dumpName"`
	Haul         rawJSON   `json:"haul"`
	Ret          rawJSON   `json:"ret"`
	Calibration  rawJSON   `json:"calibration"`
	HaulSteps    []StepDTO `json:"haulSteps"`
	RetSteps     []StepDTO `json:"retSteps"`
}

// StepDTO is one RouteStep of routeManeuvers (D:graph.ts), field order of geo.RouteStep.
type StepDTO struct {
	AtM  jsjson.Num `json:"atM"`
	Kind string     `json:"kind"`
	Road string     `json:"road"`
	From string     `json:"from"`
	Lon  jsjson.Num `json:"lon"`
	Lat  jsjson.Num `json:"lat"`
}

// StateDelayCodeDTO is a row of delayCodesForTablet (columns code, category, name, pinned, uses).
type StateDelayCodeDTO struct {
	Code     string `json:"code"`
	Category string `json:"category"`
	Name     string `json:"name"`
	Pinned   bool   `json:"pinned"`
	Uses     int32  `json:"uses"`
}

// StateRulesDTO is `rules` (tablet.service.ts:793).
type StateRulesDTO struct {
	ChatBlockOverKmh jsjson.Num `json:"chatBlockOverKmh"`
}

// StateOrderRouteDTO is `{...o, steps}` (tablet.service.ts:754): activeOrderRoute without edges and from_node.
type StateOrderRouteDTO struct {
	OrderID  int64     `json:"orderId"`
	RouteID  string    `json:"routeId"`
	Name     string    `json:"name"`
	DestName *string   `json:"destName"`
	Geom     rawJSON   `json:"geom"`
	Steps    []StepDTO `json:"steps"`
}

// StateP2hDTO is `p2h` (tablet.service.ts:802).
type StateP2hDTO struct {
	Done     bool                 `json:"done"`
	LastHm   *jsjson.Num          `json:"lastHm" doc:"HM by the system (largest of prevHm and the telemetry HM): the first value of the HM start field."`
	PrevHm   *jsjson.Num          `json:"prevHm" doc:"The unit's last recorded HM: a typed HM start may not be lower."`
	Template *StateP2hTemplateDTO `json:"template"`
}

// StateP2hTemplateDTO is P2hTemplate of DB:p2h.ts (columns id, doc_no, revision, title, unit_classes, notes,
// danger_codes, items).
type StateP2hTemplateDTO struct {
	ID          string   `json:"id"`
	DocNo       *string  `json:"docNo"`
	Revision    *string  `json:"revision"`
	Title       string   `json:"title"`
	UnitClasses []string `json:"unitClasses"`
	Notes       rawJSON  `json:"notes"`
	DangerCodes rawJSON  `json:"dangerCodes"`
	Items       rawJSON  `json:"items"`
}

// StateFitCheckDTO is `fitCheck` (tablet.service.ts:808).
type StateFitCheckDTO struct {
	Done bool `json:"done"`
}

// StateOutput is `ok(state(t))`.
type StateOutput struct {
	Body struct {
		Data StateDTO `json:"data"`
	}
}

func stateNum(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

func stepDTOs(in []geo.RouteStep) []StepDTO {
	out := make([]StepDTO, len(in))
	for i, s := range in {
		out[i] = StepDTO{
			AtM: jsjson.Num(s.AtM), Kind: string(s.Kind), Road: s.Road, From: s.From,
			Lon: jsjson.Num(s.Lon), Lat: jsjson.Num(s.Lat),
		}
	}
	return out
}

// State is GET /api/tablet/state (stateController, tablet.controller.ts:45).
func (h *Handler) State(ctx context.Context, _ *struct{}) (*StateOutput, error) {
	site := sitestate.From(ctx)
	st, err := h.svc.State(ctx, site.Calendar, site.Profile, auth.TabletFrom(ctx))
	if err != nil {
		return nil, err
	}
	out := &StateOutput{}
	out.Body.Data = stateDTO(st)
	return out, nil
}

func stateDTO(st *State) StateDTO {
	d := StateDTO{
		Now: jsjson.Time(st.Now),
		Shift: StateShiftDTO{
			Code: string(st.Shift.Code), Name: st.Shift.Name, Date: st.Shift.ShiftDate, Theme: st.Theme,
			EndsAt: jsjson.Time(st.EndsAt), TimeZone: st.TimeZone, TzLabel: format.TZLabel(st.TimeZone),
		},
		Session: StateSessionDTO{ID: st.SessionID, LoginAt: jsjson.Time(st.Now), UnitKind: st.UnitKind},
		Ritase:  st.Ritase.OperatorShift,
		RitaseToday: StateRitaseTodayDTO{
			OperatorDay: st.Ritase.OperatorDay, OperatorShift: st.Ritase.OperatorShift, UnitDay: st.Ritase.UnitDay,
			ShiftDate: st.RitaseShift.ShiftDate, ShiftCode: string(st.RitaseShift.Code), ResetAt: jsjson.Time(st.RitaseShift.End),
		},
		DelayCodes:          make([]StateDelayCodeDTO, len(st.DelayCodes)),
		QuickMessages:       st.QuickMessages,
		BreakdownCategories: st.Categories,
		Messages:            st.Messages,
		Broadcasts:          st.Broadcasts,
		Breakdown:           st.Breakdown,
		Rules:               StateRulesDTO{ChatBlockOverKmh: jsjson.Num(st.ChatBlockOverKmh)},
		Orders:              st.Orders,
		Assignment:          st.Assignment,
		P2h: StateP2hDTO{
			Done: st.P2H.Done, LastHm: stateNum(shift.SystemHM(st.P2H.PrevHm, st.Live.hm())), PrevHm: stateNum(st.P2H.PrevHm),
		},
		FitCheck: StateFitCheckDTO{Done: st.FitCheckDone},
		Loaders:  st.Loaders,
	}
	if d.QuickMessages == nil {
		d.QuickMessages = []master.QuickMessage{} // `quick.operator_to_dispatcher ?? []`
	}
	if s := st.Session; s != nil {
		d.Session.LoginAt, d.Session.HmStart, d.Session.WorkStarted = jsjson.Time(s.LoginAt), stateNum(s.HmLogin), s.WorkStarted
	}
	if u := st.Context.Unit; u != nil {
		d.Unit = &StateUnitDTO{
			ID: u.ID, Cls: u.Cls, Brand: u.Brand, Model: u.Model, Icon: u.Icon, Payload: rawJSON{u.Payload},
			FleetID: u.FleetID,
		}
	}
	if o := st.Context.Operator; o != nil {
		d.Operator = &StateOperatorDTO{
			ID: o.ID, Name: o.Name, EmployeeNo: o.EmployeeNo, Crew: o.Crew,
			PhotoUpdatedAt: timePtr(o.PhotoUpdatedAt),
		}
	}
	if f := st.Context.Fleet; f != nil {
		d.Fleet = &StateFleetDTO{
			ID: f.ID, Name: f.Name, LoaderUnitID: f.LoaderUnitID, MaterialCode: f.MaterialCode, MaterialUnit: f.MaterialUnit,
			LoadName: f.LoadName, DumpName: f.DumpName, Haul: rawJSON{f.Haul}, Ret: rawJSON{f.Ret}, Calibration: rawJSON{f.Calibration},
			HaulSteps: stepDTOs(st.HaulSteps), RetSteps: stepDTOs(st.RetSteps),
		}
	}
	if st.Live != nil {
		d.Live = rawJSON{st.Live.Raw}
	}
	for i, c := range st.DelayCodes {
		d.DelayCodes[i] = StateDelayCodeDTO{Code: c.Code, Category: c.Category, Name: c.Name, Pinned: c.Pinned, Uses: c.Uses}
	}
	if r := st.OrderRoute; r != nil {
		d.OrderRoute = &StateOrderRouteDTO{
			OrderID: r.OrderID, RouteID: r.RouteID, Name: r.Name, DestName: r.DestName,
			Geom: rawJSON{r.Geom}, Steps: stepDTOs(st.OrderSteps),
		}
	}
	if t := st.Template; t != nil {
		d.P2h.Template = &StateP2hTemplateDTO{
			ID: t.ID, DocNo: t.DocNo, Revision: t.Revision, Title: t.Title,
			UnitClasses: t.UnitClasses, Notes: rawJSON{t.Notes}, DangerCodes: rawJSON{t.DangerCodes}, Items: rawJSON{t.Items},
		}
	}
	return d
}
