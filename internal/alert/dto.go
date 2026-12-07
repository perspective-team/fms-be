package alert

import (
	"encoding/json"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// The response types of the control room routes (M:alerts/alerts.service.ts). The names are unique across the api, Huma
// names a schema after its Go type. Field order is the order of the old object keys.

// AlertItemDTO is AlertLite (S:ui-events.ts:118), the item of the list and the first part of the detail.
type AlertItemDTO struct {
	ID            int64       `json:"id"`
	Type          string      `json:"type"`
	Severity      string      `json:"severity"`
	UnitID        *string     `json:"unitId"`
	Title         string      `json:"title"`
	Message       *string     `json:"message"`
	LocationLabel *string     `json:"locationLabel"`
	Status        string      `json:"status"`
	CreatedAt     jsjson.Time `json:"createdAt"`
	TargetRoles   []string    `json:"targetRoles"`
	Lat           *jsjson.Num `json:"lat"`
	Lon           *jsjson.Num `json:"lon"`
}

// AlertListDTO is `{ items, open }`: the alerts and how many open alerts the role has in all.
type AlertListDTO struct {
	Items []AlertItemDTO `json:"items"`
	Open  int            `json:"open"`
}

// AlertActivityDTO is one row of the alert's activity.
type AlertActivityDTO struct {
	ID     int64       `json:"id"`
	TS     jsjson.Time `json:"ts"`
	Actor  *string     `json:"actor"`
	Action string      `json:"action"`
	Note   *string     `json:"note"`
}

// AlertBreakdownDTO is the stage and mechanic of the breakdown an alert belongs to, so the drawer follows the board.
type AlertBreakdownDTO struct {
	Status     string  `json:"status"`
	AssignedTo *string `json:"assignedTo"`
}

// AlertDetailDTO is `{ ...AlertDetail, breakdown }`.
type AlertDetailDTO struct {
	AlertItemDTO
	RefTable       *string            `json:"refTable"`
	RefID          *int64             `json:"refId"`
	Payload        json.RawMessage    `json:"payload" doc:"The alert payload object as stored."`
	AcknowledgedAt *jsjson.Time       `json:"acknowledgedAt"`
	AcknowledgedBy *string            `json:"acknowledgedBy"`
	ResolvedAt     *jsjson.Time       `json:"resolvedAt"`
	ResolvedBy     *string            `json:"resolvedBy"`
	Activity       []AlertActivityDTO `json:"activity"`
	Breakdown      *AlertBreakdownDTO `json:"breakdown"`
}

func itemDTO(l Lite) AlertItemDTO { return AlertItemDTO(l) }

func timePtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	j := jsjson.Time(*t)
	return &j
}

func detailDTO(d detail, b *BreakdownState) AlertDetailDTO {
	out := AlertDetailDTO{
		AlertItemDTO: itemDTO(d.Lite), RefTable: d.RefTable, RefID: d.RefID, Payload: d.Payload,
		AcknowledgedAt: timePtr(d.AcknowledgedAt), AcknowledgedBy: d.AcknowledgedBy,
		ResolvedAt: timePtr(d.ResolvedAt), ResolvedBy: d.ResolvedBy, Activity: make([]AlertActivityDTO, len(d.Activity)),
	}
	for i, a := range d.Activity {
		out.Activity[i] = AlertActivityDTO{ID: a.ID, TS: jsjson.Time(a.Ts), Actor: a.Actor, Action: a.Action, Note: a.Note}
	}
	if b != nil {
		out.Breakdown = &AlertBreakdownDTO{Status: b.Status, AssignedTo: b.AssignedTo}
	}
	return out
}
