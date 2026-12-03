package opsession

// Attribution is the part of the worker's unit state that decides which operator is recorded for the unit
// (old SessionAttribution, W:sessions.ts:14).
type Attribution struct {
	// SessionOperatorID is the operator logged in on the tablet (overrides the roster default).
	SessionOperatorID *string
	// NoOperator: the unit is held without an operator (session closed) until a new login or a demo reset.
	NoOperator bool
	// SimOperatorID is the simulated operator logged in (source 'sim'); attribution stays the roster, it only
	// feeds `loggedIn`.
	SimOperatorID *string
}

// truthy is a JS truthiness check of a nullable string ("" is falsy).
func truthy(s *string) bool { return s != nil && *s != "" }

// LoggedInOperator is the operator logged in on the unit: the tablet session first, then the simulated one
// (W:sessions.ts:24).
func LoggedInOperator(a Attribution) *string {
	switch {
	case truthy(a.SessionOperatorID):
		return a.SessionOperatorID
	case truthy(a.SimOperatorID):
		return a.SimOperatorID
	}
	return nil
}

// ApplySessionEvent applies an `operator_session` event (W:sessions.ts:35): an operator is used, null with hold
// holds the unit without operator, null without hold hands it back to the simulator (roster).
func ApplySessionEvent(u *Attribution, operatorID *string, hold bool) {
	switch {
	case truthy(operatorID):
		u.SessionOperatorID = operatorID
		u.NoOperator = false
	case hold:
		u.SessionOperatorID = nil
		u.NoOperator = true
	default:
		u.SessionOperatorID = nil
		u.NoOperator = false
	}
}
