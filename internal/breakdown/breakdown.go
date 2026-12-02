// Package breakdown writes the breakdown rows the worker creates and resolves, like the old repo helpers in
// packages/db/src/repo/breakdowns.ts.
package breakdown

import "time"

// New is NewBreakdown (breakdowns.ts:4). Source is tablet, dispatcher, telematics or backfill (checked by the table).
type New struct {
	UnitID       string
	OperatorID   *string
	CategoryCode string
	Description  *string
	Source       string
	// LocationLabel and the point: the row has a point only when both Lon and Lat are set.
	LocationLabel *string
	Lon           *float64
	Lat           *float64
	// ReportedAt is truncated to the millisecond (JS Date).
	ReportedAt time.Time
	// HM is the unit's live hour meter when it was reported.
	HM *float64
}

// Engine is the optional data a repair adds: hour meter and engine seconds while the breakdown was open.
// A nil field keeps the value already in the row.
type Engine struct {
	HM            *float64
	EngineSeconds *int32
}
