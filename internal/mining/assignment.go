package mining

import "github.com/perspective-team/fms-be/internal/geo"

// Standby reason codes the worker sets (D:assignment.ts).
const (
	ShiftChangeReason     = "S04" // tablet login, P2H not sent yet
	ReadyReason           = "S06" // waiting for orders
	NoOperatorReason      = "S07" // unit left without an operator
	ReadyNoOperatorReason = "S14" // repaired, no operator logged in yet
)

// A unit has arrived at an order target when within ArrivalRadiusM metres and at most ArrivalMaxKmh.
const ArrivalRadiusM, ArrivalMaxKmh = 30, 5

// StatusPair is a status with its reason code (nil = TS null).
type StatusPair struct {
	Status     UnitStatus
	ReasonCode *string
}

// StatusAfterRepair is the status once a breakdown is resolved.
func StatusAfterRepair(tabletSession, noOperator bool) StatusPair {
	reason := func(s string) *string { return &s }
	if tabletSession {
		return StatusPair{StatusStandby, reason(ReadyReason)}
	}
	if noOperator {
		return StatusPair{StatusStandby, reason(ReadyNoOperatorReason)}
	}
	return StatusPair{StatusOperating, nil}
}

// ArrivedAt reports whether a unit reached a go_to/follow_route target (NaN speed is false, like TS).
func ArrivedAt(pos, target geo.XY, spdKmh float64) bool {
	return geo.Dist(pos, target) <= ArrivalRadiusM && spdKmh <= ArrivalMaxKmh
}
