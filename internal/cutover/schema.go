// Package cutover corrects the data of one shift and closes the shift (old modules/cutover, menu "Koreksi & tutup
// shift").
package cutover

import (
	"encoding/json"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/shiftclose"
)

// ---- outputs ----

// CutoverShiftDTO is a shift that can be chosen (31 days back).
type CutoverShiftDTO struct {
	ShiftDate string       `json:"shiftDate"`
	ShiftCode string       `json:"shiftCode" enum:"DS,NS"`
	Name      string       `json:"name"`
	Start     jsjson.Time  `json:"start"`
	End       jsjson.Time  `json:"end"`
	Ended     bool         `json:"ended"`
	ClosedAt  *jsjson.Time `json:"closedAt"`
	ClosedBy  *string      `json:"closedBy"`
}

// CutoverShiftsDTO is `{ shifts, canReopen }`.
type CutoverShiftsDTO struct {
	Shifts    []CutoverShiftDTO `json:"shifts"`
	CanReopen bool              `json:"canReopen" doc:"The role may open a closed shift again."`
}

// CutoverShiftsOutput is GET /api/cutover/shifts.
type CutoverShiftsOutput struct {
	Body struct {
		Data CutoverShiftsDTO `json:"data"`
	}
}

// CutoverUnitDTO is the fuel and the status seconds of a unit in the shift.
type CutoverUnitDTO struct {
	UnitID     string     `json:"unitId"`
	Cls        string     `json:"cls"`
	FuelL      jsjson.Num `json:"fuelL"`
	OperatingS jsjson.Num `json:"operatingS"`
	IdleS      jsjson.Num `json:"idleS"`
	BreakdownS jsjson.Num `json:"breakdownS"`
}

// CutoverTripDTO is one trip of the shift.
type CutoverTripDTO struct {
	ID             int64       `json:"id"`
	UnitID         string      `json:"unitId"`
	OperatorID     *string     `json:"operatorId"`
	OperatorName   *string     `json:"operatorName"`
	DumpEndAt      jsjson.Time `json:"dumpEndAt"`
	Payload        jsjson.Num  `json:"payload"`
	MaterialCode   string      `json:"materialCode"`
	MaterialName   string      `json:"materialName"`
	MaterialUnit   string      `json:"materialUnit"`
	LoadGeofenceID *string     `json:"loadGeofenceId"`
	LoadName       *string     `json:"loadName"`
	DumpGeofenceID *string     `json:"dumpGeofenceId"`
	DumpName       *string     `json:"dumpName"`
	Status         string      `json:"status" enum:"valid,suspect,manual"`
	SuspectReason  *string     `json:"suspectReason"`
}

// CutoverSessionDTO is one operator session of the shift.
type CutoverSessionDTO struct {
	ID           int64        `json:"id"`
	UnitID       string       `json:"unitId"`
	OperatorID   string       `json:"operatorId"`
	OperatorName string       `json:"operatorName"`
	LoginAt      jsjson.Time  `json:"loginAt"`
	LogoutAt     *jsjson.Time `json:"logoutAt"`
	HmLogin      *jsjson.Num  `json:"hmLogin"`
	HmLogout     *jsjson.Num  `json:"hmLogout"`
}

// CutoverHistoryDTO is one audit row of the shift; Data depends on the action.
type CutoverHistoryDTO struct {
	ID     int64           `json:"id"`
	At     jsjson.Time     `json:"at"`
	Actor  string          `json:"actor"`
	Action string          `json:"action"`
	Data   json.RawMessage `json:"data"`
}

// CutoverDTO is everything the page shows for one shift.
type CutoverDTO struct {
	Units    []CutoverUnitDTO    `json:"units"`
	Trips    []CutoverTripDTO    `json:"trips"`
	Sessions []CutoverSessionDTO `json:"sessions"`
	History  []CutoverHistoryDTO `json:"history"`
}

// CutoverOutput is GET /api/cutover.
type CutoverOutput struct {
	Body struct {
		Data CutoverDTO `json:"data"`
	}
}

// CutoverTripsOutput is GET /api/cutover/trips.
type CutoverTripsOutput struct {
	Body struct {
		Data []CutoverTripDTO `json:"data"`
	}
}

// CutoverStateDTO is one status interval of a unit.
type CutoverStateDTO struct {
	ID           int64        `json:"id"`
	Status       string       `json:"status"`
	ReasonCode   *string      `json:"reasonCode"`
	StartedAt    jsjson.Time  `json:"startedAt"`
	EndedAt      *jsjson.Time `json:"endedAt"`
	Source       string       `json:"source"`
	OperatorName *string      `json:"operatorName"`
}

// CutoverStatesOutput is GET /api/cutover/states.
type CutoverStatesOutput struct {
	Body struct {
		Data []CutoverStateDTO `json:"data"`
	}
}

// CutoverCorrectedDTO names the unit the correction touched.
type CutoverCorrectedDTO struct {
	UnitID string `json:"unitId"`
}

// CutoverCorrectedOutput is POST /api/cutover/corrections.
type CutoverCorrectedOutput struct {
	Body struct {
		Data CutoverCorrectedDTO `json:"data"`
	}
}

// CutoverClosedDTO is `{ closed }`: true after close, false after reopen.
type CutoverClosedDTO struct {
	Closed bool `json:"closed"`
}

// CutoverClosedOutput is the answer of close and reopen.
type CutoverClosedOutput struct {
	Body struct {
		Data CutoverClosedDTO `json:"data"`
	}
}

// ---- inputs ----

// ShiftInput is shiftSchema in the query.
type ShiftInput struct {
	ShiftDate string `query:"shiftDate" doc:"Required. Date of the shift, YYYY-MM-DD."`
	ShiftCode string `query:"shiftCode" doc:"Required. DS or NS."`
}

// UnitShiftInput is unitShiftSchema in the query.
type UnitShiftInput struct {
	ShiftInput
	UnitID string `query:"unitId" doc:"Required. Unit code."`
}

// CutoverShiftBody is shiftSchema in a body.
type CutoverShiftBody struct {
	ShiftDate *string `json:"shiftDate,omitempty" doc:"Required. YYYY-MM-DD."`
	ShiftCode *string `json:"shiftCode,omitempty" doc:"Required. DS or NS."`
}

// The bodies are read from RawBody by Resolve, in zod's words and order (parse.go). The Body types only document them.

// CloseInput is POST /api/cutover/close.
type CloseInput struct {
	RawBody []byte
	key     shiftclose.Key
}

// CutoverReopenBody is reopenSchema.
type CutoverReopenBody struct {
	CutoverShiftBody
	Reason *string `json:"reason,omitempty" doc:"Optional, trimmed, at most 200 characters."`
}

// ReopenInput is POST /api/cutover/reopen.
type ReopenInput struct {
	RawBody []byte
	key     shiftclose.Key
	reason  *string
}

// CutoverCorrectionBody is correctionSchema, a union on `type`. Which fields a type needs is in their docs.
type CutoverCorrectionBody struct {
	CutoverShiftBody
	Reason         *string  `json:"reason,omitempty" doc:"Optional, trimmed, at most 200 characters."`
	Type           *string  `json:"type,omitempty" doc:"Required: cycle_edit, cycle_add, cycle_void, cycle_accept, fuel, session_hm or status."`
	ID             *int64   `json:"id,omitempty" doc:"cycle_edit, cycle_void, cycle_accept: the trip. session_hm: the session."`
	UnitID         *string  `json:"unitId,omitempty" doc:"cycle_add, fuel, status."`
	DumpEndAt      *string  `json:"dumpEndAt,omitempty" doc:"cycle_add: ISO instant with an offset, inside the shift and in the past."`
	OperatorID     *string  `json:"operatorId,omitempty" nullable:"true" doc:"cycle_edit, cycle_add: required, may be null."`
	MaterialCode   *string  `json:"materialCode,omitempty" doc:"cycle_edit, cycle_add."`
	Payload        *float64 `json:"payload,omitempty" doc:"cycle_edit, cycle_add: over 0, at most 1000."`
	LoadGeofenceID *string  `json:"loadGeofenceId,omitempty" nullable:"true" doc:"cycle_edit, cycle_add: required, may be null."`
	DumpGeofenceID *string  `json:"dumpGeofenceId,omitempty" nullable:"true" doc:"cycle_edit, cycle_add: required, may be null."`
	Liters         *float64 `json:"liters,omitempty" doc:"fuel: 0 to 50000, the total of the shift."`
	HmLogin        *float64 `json:"hmLogin,omitempty" nullable:"true" doc:"session_hm: required, 0 to 999999.9 or null."`
	HmLogout       *float64 `json:"hmLogout,omitempty" nullable:"true" doc:"session_hm: required, 0 to 999999.9 or null."`
	From           *string  `json:"from,omitempty" doc:"status: ISO instant with an offset."`
	To             *string  `json:"to,omitempty" doc:"status: ISO instant with an offset."`
	Status         *string  `json:"status,omitempty" doc:"status: operating, delay, standby or breakdown."`
	ReasonCode     *string  `json:"reasonCode,omitempty" nullable:"true" doc:"status: required, a delay code for standby and delay, null otherwise."`
}

// CorrectionInput is POST /api/cutover/corrections.
type CorrectionInput struct {
	RawBody    []byte
	correction correction
}
