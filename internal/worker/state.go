package worker

import (
	"encoding/json"

	"github.com/perspective-team/fms-be/internal/interp"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/sitectx"
	"github.com/perspective-team/fms-be/internal/statelog"
)

// Status sources of the status log (LiveUnit['opSource'] plus the 'auto' of telemetry).
const (
	sourceAuto       = "auto"
	sourceTablet     = "tablet"
	sourceDispatcher = "dispatcher"
	// jsNull is JSON null and JS String(null).
	jsNull = "null"
)

// Maybe is an optional nullable TS field: absent (undefined), null, or a value. Absent encodes as no key (omitzero).
type Maybe[T any] struct {
	Defined bool
	Val     *T
}

// defined is a Maybe that is set (to null when v is nil).
func defined[T any](v *T) Maybe[T] { return Maybe[T]{Defined: true, Val: v} }

// IsZero makes `omitzero` drop an undefined value.
func (m Maybe[T]) IsZero() bool { return !m.Defined }

// MarshalJSON implements json.Marshaler.
func (m Maybe[T]) MarshalJSON() ([]byte, error) { return jsjson.Marshal(m.Val) }

// UnmarshalJSON implements json.Unmarshaler; a present key (null included) is defined.
func (m *Maybe[T]) UnmarshalJSON(b []byte) error {
	m.Defined, m.Val = true, nil
	if string(b) == jsNull {
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	m.Val = &v
	return nil
}

// LiveUnit is the worker's state of one unit (W:processor.ts:62), stored in worker:state. Fields in the order of the
// freshUnit literal (W:processor.ts:246); the optional keys the TS adds later come last in a fixed order (in TS their
// order is the order they were first set, so only key order can differ; worker:state is compared decoded).
type LiveUnit struct {
	ID        string      `json:"id"`
	Lon       jsjson.Num  `json:"lon"`
	Lat       jsjson.Num  `json:"lat"`
	Spd       jsjson.Num  `json:"spd"`
	Hdg       jsjson.Num  `json:"hdg"`
	Ign       bool        `json:"ign"`
	Payload   *jsjson.Num `json:"payload"`
	FuelLph   *jsjson.Num `json:"fuelLph"`
	FuelTotal *jsjson.Num `json:"fuelTotal"`
	Hm        *jsjson.Num `json:"hm"`
	Activity  *string     `json:"activity"`
	Loaded    bool        `json:"loaded"`
	Zones     []string    `json:"zones"`
	Limit     *jsjson.Num `json:"limit"`
	Ovs       bool        `json:"ovs"`
	// OpStatus is the status set by operator or dispatcher (the base).
	OpStatus mining.UnitStatus `json:"opStatus"`
	OpReason *string           `json:"opReason"`
	OpSource string            `json:"opSource"`
	// Status is the effective status (the one in unit_state_log).
	Status      mining.UnitStatus `json:"status"`
	Reason      *string           `json:"reason"`
	Since       int64             `json:"since"`
	LastTs      int64             `json:"lastTs"`
	LastSavedTs int64             `json:"lastSavedTs"`
	Offline     bool              `json:"offline"`
	LogShiftKey string            `json:"logShiftKey"`
	// HasOpenLog: unit_state_log has an open interval of this unit.
	HasOpenLog        bool        `json:"hasOpenLog"`
	Rit               int         `json:"rit"`
	RitShiftKey       string      `json:"ritShiftKey"`
	IdleAlertAt       int64       `json:"idleAlertAt"`
	TamperAlertAt     int64       `json:"tamperAlertAt"`
	TotalAtLastRefuel *jsjson.Num `json:"totalAtLastRefuel"`
	LastCycleID       *int64      `json:"lastCycleId"`
	// OpSince: since when the unit is on duty (operating) by operator or dispatcher.
	OpSince int64 `json:"opSince"`
	// SimOperatorID is the simulated operator logged in; undefined only in an old snapshot (Init fills it).
	SimOperatorID Maybe[string] `json:"simOperatorId,omitzero"`
	// SessionOperatorID is the tablet operator (overrides the roster).
	SessionOperatorID Maybe[string] `json:"sessionOperatorId,omitzero"`
	// NoOperator: held without operator until a new login or a demo reset.
	NoOperator *bool `json:"noOperator,omitempty"`
	// LeftLoadedAlertAt: last "left the dump area loaded" alert (C-2).
	LeftLoadedAlertAt *int64 `json:"leftLoadedAlertAt,omitempty"`
	// FatigueAlertAt: last fatigue alert per dashcam level (D-16), keys in the order first set.
	FatigueAlertAt *jsjson.Object[int64] `json:"fatigueAlertAt,omitempty"`
	// BdEngineS: engine seconds during the open breakdown.
	BdEngineS *jsjson.Num `json:"bdEngineS,omitempty"`
	// FuelLevel: smoothed tank level from the sensor; missing until the first reading (and in an old snapshot).
	FuelLevel *FuelLevel `json:"fuelLevel,omitempty"`
	// ControlAt: last status or finished repair set by the control room; an older queued tablet status is ignored.
	ControlAt *int64 `json:"controlAt,omitempty"`
	// SimShiftKey is the shift SimOperatorID logged in for; the operator counts only in that shift.
	SimShiftKey *string `json:"simShiftKey,omitempty"`
	// StandbyMoveSince: moving since then while the control room set Standby; alerted once per status.
	StandbyMoveSince   *int64 `json:"standbyMoveSince,omitempty"`
	StandbyMoveAlerted *bool  `json:"standbyMoveAlerted,omitempty"`
}

// FuelLevel is FuelLevelState (D:fuel.ts) in worker:state: liters and the last sample time (epoch ms).
type FuelLevel struct {
	L  jsjson.Num `json:"l"`
	TS int64      `json:"ts"`
}

// State is ProcessorState (W:processor.ts:125), stored in worker:state.
type State struct {
	Units       []LiveUnit   `json:"units"`
	Interpreter interp.State `json:"interpreter"`
	// SeenOps are the ops dedupe keys in insertion order (idempotence across restarts).
	SeenOps []string `json:"seenOps"`
}

// attribution is the session part of u (old SessionAttribution).
func (u *LiveUnit) attribution() opsession.Attribution {
	return opsession.Attribution{
		SessionOperatorID: u.SessionOperatorID.Val,
		NoOperator:        u.NoOperator != nil && *u.NoOperator,
		SimOperatorID:     u.SimOperatorID.Val,
	}
}

// applySessionEvent is the old applySessionEvent on u.
func (u *LiveUnit) applySessionEvent(operatorID *string, hold bool) {
	a := u.attribution()
	opsession.ApplySessionEvent(&a, operatorID, hold)
	u.SessionOperatorID = defined(a.SessionOperatorID)
	u.NoOperator = &a.NoOperator
}

func notOffline(s mining.UnitStatus) bool {
	return s != mining.StatusOffline && s != mining.StatusDelay
}

// freshUnit is the state of a unit without snapshot: from its open status interval, else the master initial status.
func freshUnit(info sitectx.UnitInfo, o *statelog.OpenLog) *LiveUnit {
	u := &LiveUnit{
		ID: info.ID, Zones: []string{}, OpSource: sourceAuto,
		OpStatus: mining.UnitStatus(info.InitialStatus), OpReason: info.InitialReason,
		Status: mining.UnitStatus(info.InitialStatus), Reason: info.InitialReason,
	}
	if o == nil {
		return u
	}
	u.Activity = o.Activity
	if notOffline(o.Status) {
		u.OpStatus, u.OpReason = o.Status, o.ReasonCode
	}
	u.Status = o.Status
	if o.ReasonCode != nil { // `o?.reasonCode ?? info.initialReason`: a null reason falls back too
		u.Reason = o.ReasonCode
	}
	u.Since = o.StartedAt.UnixMilli()
	u.Offline = o.Status == mining.StatusOffline
	u.LogShiftKey = o.ShiftDate + ":" + string(o.ShiftCode)
	u.HasOpenLog = true
	u.OpSince = u.Since
	return u
}
