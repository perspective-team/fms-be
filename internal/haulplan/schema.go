// Package haulplan keeps the monthly hauling plan per haul group and its Excel import (old modules/haul-plans).
package haulplan

import "github.com/perspective-team/fms-be/internal/jsjson"

// HaulPlanValuesDTO is the plan of one month (old HaulPlanValues).
type HaulPlanValuesDTO struct {
	Month         string      `json:"month" doc:"YYYY-MM"`
	ProductionTon jsjson.Num  `json:"productionTon"`
	ReportedTon   *jsjson.Num `json:"reportedTon" doc:"Actual of the month by the client's Excel, not counted by FMS."`
	DistanceM     *jsjson.Num `json:"distanceM"`
	FuelL         *jsjson.Num `json:"fuelL"`
	FuelRatio     *jsjson.Num `json:"fuelRatio" doc:"Liters per ton km."`
	EwhH          *jsjson.Num `json:"ewhH"`
	PaUnits       *jsjson.Num `json:"paUnits" doc:"A number of units, not a percentage."`
	UaUnits       *jsjson.Num `json:"uaUnits" doc:"A number of units, not a percentage."`
	RainH         *jsjson.Num `json:"rainH"`
	FogH          *jsjson.Num `json:"fogH"`
	SlipperyH     *jsjson.Num `json:"slipperyH"`
}

// HaulPlanDTO is a stored plan (old HaulPlanDto).
type HaulPlanDTO struct {
	HaulPlanValuesDTO
	Group     string      `json:"group" enum:"internal,external"`
	UpdatedAt jsjson.Time `json:"updatedAt"`
	UpdatedBy *string     `json:"updatedBy"`
}

// HaulPlansOutput is GET /api/haul-plans.
type HaulPlansOutput struct {
	Body struct {
		Data []HaulPlanDTO `json:"data"`
	}
}

// HaulPlanRowPlanDTO is the plan read from an Excel row.
type HaulPlanRowPlanDTO struct {
	HaulPlanValuesDTO
	Group string `json:"group" enum:"internal,external"`
}

// HaulPlanRowDTO is one row of an import preview.
type HaulPlanRowDTO struct {
	N        int                 `json:"n" doc:"Row number in the Excel sheet."`
	Label    string              `json:"label"`
	Plan     *HaulPlanRowPlanDTO `json:"plan" doc:"null when the row is wrong."`
	Status   string              `json:"status" enum:"new,replace,same,error"`
	Errors   []string            `json:"errors"`
	Warnings []string            `json:"warnings" doc:"May be imported, the figures need a look."`
}

// HaulPlanPreviewDTO is the old HaulPlanPreview.
type HaulPlanPreviewDTO struct {
	Group   string           `json:"group" enum:"internal,external"`
	Rows    []HaulPlanRowDTO `json:"rows"`
	Skipped []string         `json:"skipped" doc:"Quarter and total rows that are not read."`
}

// HaulPlanPreviewOutput is POST /api/haul-plans/preview.
type HaulPlanPreviewOutput struct {
	Body struct {
		Data HaulPlanPreviewDTO `json:"data"`
	}
}

// HaulPlanSavedDTO is `{ saved }`.
type HaulPlanSavedDTO struct {
	Saved int `json:"saved"`
}

// HaulPlanSavedOutput is POST /api/haul-plans.
type HaulPlanSavedOutput struct {
	Body struct {
		Data HaulPlanSavedDTO `json:"data"`
	}
}

// HaulPlanSaveItemBody is one month to save (haulPlanValuesSchema). The numbers are 0 to 1e11.
type HaulPlanSaveItemBody struct {
	Month         *string  `json:"month,omitempty" doc:"Required. YYYY-MM."`
	ProductionTon *float64 `json:"productionTon,omitempty" doc:"Required."`
	ReportedTon   *float64 `json:"reportedTon,omitempty" nullable:"true" doc:"Optional, default null."`
	DistanceM     *float64 `json:"distanceM,omitempty" nullable:"true" doc:"Required, may be null (also the fields below)."`
	FuelL         *float64 `json:"fuelL,omitempty" nullable:"true"`
	FuelRatio     *float64 `json:"fuelRatio,omitempty" nullable:"true"`
	EwhH          *float64 `json:"ewhH,omitempty" nullable:"true"`
	PaUnits       *float64 `json:"paUnits,omitempty" nullable:"true"`
	UaUnits       *float64 `json:"uaUnits,omitempty" nullable:"true"`
	RainH         *float64 `json:"rainH,omitempty" nullable:"true"`
	FogH          *float64 `json:"fogH,omitempty" nullable:"true"`
	SlipperyH     *float64 `json:"slipperyH,omitempty" nullable:"true"`
}

// HaulPlanSaveBody is importHaulPlansSchema.
type HaulPlanSaveBody struct {
	Group *string                `json:"group,omitempty" doc:"Required. internal or external."`
	Plans []HaulPlanSaveItemBody `json:"plans,omitempty" doc:"Required. 1 to 200 plans, each month once; a stored month is replaced."`
}

// SaveInput is POST /api/haul-plans.
type SaveInput struct {
	RawBody []byte
	Body    HaulPlanSaveBody
}

// PreviewInput is the multipart form of the import: `file` and `group`.
type PreviewInput struct {
	ContentType string `header:"Content-Type"`
	RawBody     []byte
}
