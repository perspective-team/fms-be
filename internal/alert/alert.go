// Package alert writes the alert rows the worker creates and resolves, like the old repo helpers in
// packages/db/src/repo/alerts.ts. Lite is the AlertLite the worker publishes on `ui:events`.
package alert

import (
	"encoding/json"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Lite is AlertLite (packages/shared/src/ui-events.ts:118) in the key order of toAlertLite (alerts.ts:37).
// It is published on Redis, so it only holds jsjson types; nullable values are pointers.
type Lite struct {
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

// New is NewAlert (alerts.ts:5). Type and Severity are the strings the alert table checks.
type New struct {
	Type          string
	Severity      string
	UnitID        *string
	RefTable      *string
	RefID         *int64
	Title         string
	Message       *string
	LocationLabel *string
	// Lon and Lat make the point; the alert has none unless both are set.
	Lon *float64
	Lat *float64
	// TargetRoles nil is stored as an empty list.
	TargetRoles []string
	// CreatedAt is truncated to the millisecond (JS Date); it is also the dedupe key of InsertOnce.
	CreatedAt time.Time
	// Payload is a JSON object; nil is stored as {}.
	Payload json.RawMessage
	// Actor of the 'created' activity row; empty means "system".
	Actor string
}
