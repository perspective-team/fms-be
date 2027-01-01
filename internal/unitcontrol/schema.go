// Package unitcontrol changes a unit from the control room: status, operator and HM (old modules/unit-control).
package unitcontrol

import "github.com/perspective-team/fms-be/internal/jsjson"

// UnitStatusSetBody is setStatusSchema. Breakdown is not here: it goes through POST /api/breakdowns.
type UnitStatusSetBody struct {
	Status     *string `json:"status,omitempty" doc:"Required. operating, standby or delay."`
	ReasonCode *string `json:"reasonCode,omitempty" doc:"Required for standby and delay: a delay code of that category, for example S06."`
	Note       *string `json:"note,omitempty" doc:"Optional, trimmed, at most 200 characters."`
}

// UnitStatusInput is POST /api/units/{id}/status.
type UnitStatusInput struct {
	ID      string `path:"id" doc:"Unit code."`
	RawBody []byte
	set     statusSet
}

// UnitStatusSetDTO is the status that applies now.
type UnitStatusSetDTO struct {
	Status     string  `json:"status" enum:"operating,standby,delay"`
	ReasonCode *string `json:"reasonCode"`
}

// UnitStatusOutput is the answer of the status route.
type UnitStatusOutput struct {
	Body struct {
		Data UnitStatusSetDTO `json:"data"`
	}
}

// UnitOperatorSetBody is setOperatorSchema.
type UnitOperatorSetBody struct {
	OperatorID *string `json:"operatorId,omitempty" doc:"Required. 1 to 20 characters."`
	Reason     *string `json:"reason,omitempty" doc:"Optional, trimmed, at most 200 characters."`
}

// OperatorInput is POST /api/units/{id}/operator.
type OperatorInput struct {
	ID         string `path:"id" doc:"Unit code."`
	RawBody    []byte
	operatorID string
	reason     *string
}

// UnitOperatorSetDTO says whether the chosen operator still has to log in on the tablet.
type UnitOperatorSetDTO struct {
	WaitingLogin bool `json:"waitingLogin"`
}

// UnitOperatorOutput is the answer of the operator route.
type UnitOperatorOutput struct {
	Body struct {
		Data UnitOperatorSetDTO `json:"data"`
	}
}

// UnitHMSetBody is setHmSchema.
type UnitHMSetBody struct {
	HM     *float64 `json:"hm,omitempty" doc:"Required. 0 to 999999.9."`
	Reason *string  `json:"reason,omitempty" doc:"Optional, trimmed, at most 200 characters."`
}

// HMInput is POST /api/units/{id}/hm.
type HMInput struct {
	ID      string `path:"id" doc:"Unit code."`
	RawBody []byte
	hm      float64
	reason  *string
}

// UnitHMSetDTO is the HM that applies now.
type UnitHMSetDTO struct {
	HM jsjson.Num `json:"hm"`
}

// UnitHMOutput is the answer of the HM route.
type UnitHMOutput struct {
	Body struct {
		Data UnitHMSetDTO `json:"data"`
	}
}
