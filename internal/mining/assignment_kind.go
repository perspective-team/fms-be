package mining

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// AssignKind is the kind of assignment card a tablet shows (S:assignment.ts ASSIGNMENT_KINDS).
type AssignKind string

// Assignment kinds.
const (
	KindFleet   AssignKind = "fleet"
	KindLoader  AssignKind = "loader"
	KindSupport AssignKind = "support"
	KindNone    AssignKind = "none"
)

const (
	supportPrefix = "support:"
	roleLoader    = "loader"
)

// supportTasks are the known `support:<task>` labels (D:assignment.ts SUPPORT_TASKS), Indonesian like the old
// code: the tablet translates them. Read only.
var supportTasks = map[string]string{
	"road_maintenance": "Perawatan jalan",
	"disposal_timur":   "Dozing disposal timur",
	"disposal_barat":   "Dozing disposal barat",
	"dust_control":     "Penyiraman debu",
	"field_refuel":     "Isi fuel lapangan",
}

// SupportTaskLabel is the task label of a support unit from `unit.role` (`support:<task>`); ok is false when
// role is not a support role ("" stands for TS null). An unknown task becomes "Haul road watering".
func SupportTaskLabel(role string) (label string, ok bool) {
	key, found := strings.CutPrefix(role, supportPrefix)
	if !found {
		return "", false
	}
	if known, has := supportTasks[key]; has {
		return known, true
	}
	text := strings.ReplaceAll(key, "_", " ")
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return "", true
	}
	return string(unicode.ToUpper(r)) + text[size:], true
}

// AssignParams is the input of AssignmentKind. "" stands for TS null in Role and TruckFleetID (both are
// falsy in the old code), LoaderFleetActive is true only for TS `true` (null and false behave the same).
type AssignParams struct {
	Cls               string
	Role              string
	TruckFleetID      string
	LoaderFleetActive bool
}

// AssignmentKind is the kind of assignment card of a unit (old assignmentKind).
func AssignmentKind(p AssignParams) AssignKind {
	switch {
	case strings.HasPrefix(p.Role, supportPrefix):
		return KindSupport
	case p.Role == roleLoader:
		if p.LoaderFleetActive {
			return KindLoader
		}
		return KindNone
	case IsHauler(p.Cls) && p.Role == "":
		if p.TruckFleetID != "" {
			return KindFleet
		}
		return KindNone
	default:
		return KindNone
	}
}

// Order kinds that change a status on ack (S:domain-enums.ts ORDER_KINDS).
const (
	orderAssignFleet = "assign_fleet"
	orderFollowRoute = "follow_route"
	orderGoTo        = "go_to"
	orderResume      = "resume"
	orderStandby     = "standby"
)

// StatusOnAck is the status of a unit when its operator accepts a dispatcher order on the tablet; ok is false
// when the status does not change. fleetID "" is TS null; reasonCode nil is TS null or undefined (then S06).
func StatusOnAck(kind, fleetID string, reasonCode *string) (pair StatusPair, ok bool) {
	switch kind {
	case orderAssignFleet, OrderLoadNow:
		if fleetID == "" {
			return StatusPair{}, false
		}
		return StatusPair{Status: StatusOperating}, true
	case orderFollowRoute, orderGoTo, orderResume:
		return StatusPair{Status: StatusOperating}, true
	case orderStandby:
		reason := ReadyReason
		if reasonCode != nil {
			reason = *reasonCode
		}
		return StatusPair{Status: StatusStandby, ReasonCode: &reason}, true
	default:
		return StatusPair{}, false
	}
}

// AssignmentAcknowledged counts an assignment as accepted per session: the accept time is not before the
// session login. Compared at millisecond precision, like JS Date.
func AssignmentAcknowledged(acknowledgedAt *time.Time, loginAt time.Time) bool {
	return acknowledgedAt != nil && acknowledgedAt.UnixMilli() >= loginAt.UnixMilli()
}
