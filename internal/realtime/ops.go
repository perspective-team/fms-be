package realtime

import (
	"math"
	"unicode/utf8"
)

// Ops is one evt:ops event (opsEventSchema, S:events.ts:13-104). The concrete types are the Ops* structs.
type Ops interface {
	OpsType() string
	TSMs() int64
	RawTS() string
}

// OpsBase holds the fields every ops event has, in schema order (`...base` then `type`).
type OpsBase struct {
	TS    string `json:"ts"`
	Actor string `json:"actor"`
	Type  string `json:"type"`
	// TSEpochMs is Date.parse(TS).
	TSEpochMs int64 `json:"-"`
}

// OpsType returns the discriminator.
func (b OpsBase) OpsType() string { return b.Type }

// TSMs returns Date.parse(ts) in epoch ms.
func (b OpsBase) TSMs() int64 { return b.TSEpochMs }

// RawTS returns ts as sent (the worker's dedupe key and some events use the text, not the parsed time).
func (b OpsBase) RawTS() string { return b.TS }

// OpsStatusSet is `status_set`.
type OpsStatusSet struct {
	OpsBase
	UnitID     string  `json:"unitId"`
	Status     string  `json:"status"`
	ReasonCode *string `json:"reasonCode"`
	Source     string  `json:"source"`
	// EventID tells the same change apart on a paused simulation clock (Standby, Operating, then Standby again).
	EventID *string `json:"eventId,omitempty"`
	// Queued marks a late tap of the tablet: the worker drops it when the control room changed the status after TS.
	Queued *bool `json:"queued,omitempty"`
}

// OpsBreakdownReported is `breakdown_reported`; Note, Lon and Lat default to null.
type OpsBreakdownReported struct {
	OpsBase
	UnitID       string   `json:"unitId"`
	BreakdownID  *int64   `json:"breakdownId"`
	CategoryCode string   `json:"categoryCode"`
	Note         *string  `json:"note"`
	Lon          *float64 `json:"lon"`
	Lat          *float64 `json:"lat"`
}

// OpsBreakdownUpdated is `breakdown_updated`; BreakdownID nil = the unit's last open breakdown.
type OpsBreakdownUpdated struct {
	OpsBase
	UnitID      string `json:"unitId"`
	BreakdownID *int64 `json:"breakdownId"`
	Status      string `json:"status"`
}

// OpsOrderCreated is `order_created` (the worker ignores it).
type OpsOrderCreated struct {
	OpsBase
	UnitID  string `json:"unitId"`
	OrderID int64  `json:"orderId"`
}

// OpsOrderAcked is `order_acked`.
type OpsOrderAcked struct {
	OpsBase
	UnitID  string `json:"unitId"`
	OrderID int64  `json:"orderId"`
}

// OpsOrderCancelled is `order_cancelled`: the dispatcher cancelled an order (unit detail Cancel); the worker drops
// its pending next_dump/next_load watch.
type OpsOrderCancelled struct {
	OpsBase
	UnitID  string `json:"unitId"`
	OrderID int64  `json:"orderId"`
}

// OpsFleetAssigned is `fleet_assigned`.
type OpsFleetAssigned struct {
	OpsBase
	UnitID  string  `json:"unitId"`
	FleetID *string `json:"fleetId"`
}

// OpsGeofenceChanged is `geofence_changed`.
type OpsGeofenceChanged struct {
	OpsBase
	GeofenceID string `json:"geofenceId"`
}

// OpsRulesChanged is `rules_changed`.
type OpsRulesChanged struct{ OpsBase }

// OpsRefuelRecorded is `refuel_recorded`; Fuelman, HM, Lon and Lat default to null.
type OpsRefuelRecorded struct {
	OpsBase
	UnitID  string   `json:"unitId"`
	Liters  float64  `json:"liters"`
	Source  string   `json:"source"`
	Fuelman *string  `json:"fuelman"`
	HM      *float64 `json:"hm"`
	Lon     *float64 `json:"lon"`
	Lat     *float64 `json:"lat"`
}

// OpsWeatherChanged is `weather_changed`.
type OpsWeatherChanged struct {
	OpsBase
	Condition string `json:"condition"`
}

// OpsDemoReset is `demo_reset`.
type OpsDemoReset struct{ OpsBase }

// OpsSuggestionEvaluate is `suggestion_evaluate`.
type OpsSuggestionEvaluate struct{ OpsBase }

// OpsFleetChanged is `fleet_changed`.
type OpsFleetChanged struct {
	OpsBase
	FleetID string `json:"fleetId"`
	Active  bool   `json:"active"`
}

// OpsOperatorSession is `operator_session`; OperatorID nil = logout.
type OpsOperatorSession struct {
	OpsBase
	UnitID     string  `json:"unitId"`
	OperatorID *string `json:"operatorId"`
	SessionID  *int64  `json:"sessionId"`
	Hold       *bool   `json:"hold,omitempty"`
}

// OpsSimOperatorSession is `sim_operator_session`.
type OpsSimOperatorSession struct {
	OpsBase
	UnitID     string `json:"unitId"`
	OperatorID string `json:"operatorId"`
	Action     string `json:"action"`
}

// OpsSessionHMFilled is `session_hm_filled`.
type OpsSessionHMFilled struct {
	OpsBase
	UnitID    string `json:"unitId"`
	SessionID int64  `json:"sessionId"`
}

// OpsShiftScheduleChanged is `shift_schedule_changed`.
type OpsShiftScheduleChanged struct{ OpsBase }

// OpsMaterialsChanged is `materials_changed`.
type OpsMaterialsChanged struct {
	OpsBase
	Code string `json:"code"`
}

// OpsUnitsChanged is `units_changed`.
type OpsUnitsChanged struct {
	OpsBase
	UnitID string `json:"unitId"`
}

// OpsCyclesCorrected is `cycles_corrected`: the control room corrected trips; the worker counts the running shift again
// from the database.
type OpsCyclesCorrected struct{ OpsBase }

// OpsRoadChanged is `road_changed`.
type OpsRoadChanged struct {
	OpsBase
	SegmentIDs []string `json:"segmentIds"`
}

const (
	maxNoteLen      = 500  // breakdown_reported note .max(500); zod 4.6.7 counts code points (checks.js MaxLength)
	maxRefuelLiters = 5000 // refuel_recorded liters .max(5000)
)

var (
	// UNIT_STATUSES, WEATHER_CONDITIONS (S:domain-enums.ts)
	unitStatuses      = []string{"operating", "delay", "standby", "breakdown", "maintenance", "offline"}
	weatherConditions = []string{"cerah", "berawan", "hujan_ringan", "hujan_lebat", "kabut"}
	statusSources     = []string{"tablet", "dispatcher"}
	breakdownStatuses = []string{"reported", "acknowledged", "mechanic_dispatched", "in_repair", "resolved"}
	sessionActions    = []string{"login", "logout"}
)

// opsParsers reads the type-specific fields of each union member, in schema order.
var opsParsers = map[string]func(o *msgObject, b OpsBase) Ops{
	"status_set": func(o *msgObject, b OpsBase) Ops {
		return OpsStatusSet{
			b, o.str("unitId"), o.enum("status", unitStatuses), o.strPtr("reasonCode", fieldNullable), o.enum("source", statusSources),
			o.strPtr("eventId", fieldOptional), o.boolPtr("queued", fieldOptional),
		}
	},
	"breakdown_reported": func(o *msgObject, b OpsBase) Ops {
		e := OpsBreakdownReported{b, o.str("unitId"), o.intPtr("breakdownId", fieldNullable), o.str("categoryCode"), o.strPtr("note", fieldNullish), nil, nil}
		if e.Note != nil && utf8.RuneCountInString(*e.Note) > maxNoteLen {
			o.fail("note", "too long")
		}
		e.Lon = o.numPtr("lon", fieldNullish, math.Inf(-1), math.Inf(1))
		e.Lat = o.numPtr("lat", fieldNullish, math.Inf(-1), math.Inf(1))
		return e
	},
	"breakdown_updated": func(o *msgObject, b OpsBase) Ops {
		return OpsBreakdownUpdated{b, o.str("unitId"), o.intPtr("breakdownId", fieldNullable), o.enum("status", breakdownStatuses)}
	},
	"order_created": func(o *msgObject, b OpsBase) Ops {
		return OpsOrderCreated{b, o.str("unitId"), o.integer("orderId")}
	},
	"order_acked": func(o *msgObject, b OpsBase) Ops {
		return OpsOrderAcked{b, o.str("unitId"), o.integer("orderId")}
	},
	"order_cancelled": func(o *msgObject, b OpsBase) Ops {
		return OpsOrderCancelled{b, o.str("unitId"), o.integer("orderId")}
	},
	"fleet_assigned": func(o *msgObject, b OpsBase) Ops {
		return OpsFleetAssigned{b, o.str("unitId"), o.strPtr("fleetId", fieldNullable)}
	},
	"geofence_changed": func(o *msgObject, b OpsBase) Ops { return OpsGeofenceChanged{b, o.str("geofenceId")} },
	"rules_changed":    func(_ *msgObject, b OpsBase) Ops { return OpsRulesChanged{b} },
	"refuel_recorded": func(o *msgObject, b OpsBase) Ops {
		inf := math.Inf(1)
		e := OpsRefuelRecorded{OpsBase: b, UnitID: o.str("unitId"), Liters: o.num("liters", -inf, maxRefuelLiters)}
		if o.err == nil && e.Liters <= 0 { // .positive()
			o.fail("liters", "not positive")
		}
		e.Source = o.str("source")
		e.Fuelman = o.strPtr("fuelman", fieldNullish)
		e.HM = o.numPtr("hm", fieldNullish, -inf, inf)
		e.Lon = o.numPtr("lon", fieldNullish, -inf, inf)
		e.Lat = o.numPtr("lat", fieldNullish, -inf, inf)
		return e
	},
	"weather_changed":     func(o *msgObject, b OpsBase) Ops { return OpsWeatherChanged{b, o.enum("condition", weatherConditions)} },
	"demo_reset":          func(_ *msgObject, b OpsBase) Ops { return OpsDemoReset{b} },
	"suggestion_evaluate": func(_ *msgObject, b OpsBase) Ops { return OpsSuggestionEvaluate{b} },
	"fleet_changed": func(o *msgObject, b OpsBase) Ops {
		return OpsFleetChanged{b, o.str("fleetId"), o.boolean("active")}
	},
	"operator_session": func(o *msgObject, b OpsBase) Ops {
		return OpsOperatorSession{b, o.str("unitId"), o.strPtr("operatorId", fieldNullable), o.intPtr("sessionId", fieldNullable), o.boolPtr("hold", fieldOptional)}
	},
	"sim_operator_session": func(o *msgObject, b OpsBase) Ops {
		return OpsSimOperatorSession{b, o.str("unitId"), o.str("operatorId"), o.enum("action", sessionActions)}
	},
	"session_hm_filled": func(o *msgObject, b OpsBase) Ops {
		return OpsSessionHMFilled{b, o.str("unitId"), o.integer("sessionId")}
	},
	"shift_schedule_changed": func(_ *msgObject, b OpsBase) Ops { return OpsShiftScheduleChanged{b} },
	"materials_changed":      func(o *msgObject, b OpsBase) Ops { return OpsMaterialsChanged{b, o.str("code")} },
	"units_changed":          func(o *msgObject, b OpsBase) Ops { return OpsUnitsChanged{b, o.str("unitId")} },
	"cycles_corrected":       func(_ *msgObject, b OpsBase) Ops { return OpsCyclesCorrected{b} },
	"road_changed":           func(o *msgObject, b OpsBase) Ops { return OpsRoadChanged{b, o.stringList("segmentIds")} },
}

// ParseOps parses one evt:ops entry like opsEventSchema.safeParse: an unknown or missing type is an error.
func ParseOps(raw []byte) (Ops, error) {
	o, err := decodeMsgObject(raw)
	if err != nil {
		return nil, err
	}
	typ := o.str("type")
	parse, ok := opsParsers[typ]
	if !ok {
		o.fail("type", "unknown ops type")
	}
	if o.err != nil {
		return nil, o.err
	}
	b := OpsBase{Type: typ}
	b.TS, b.TSEpochMs = o.ts()
	b.Actor = o.nonEmpty("actor")
	e := parse(o, b)
	if o.err != nil {
		return nil, o.err
	}
	return e, nil
}
