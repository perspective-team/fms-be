package access

import "slices"

// Event types the filter decides on (S:ui-events.ts UiEvent). Every other type goes to every role.
const (
	evAlert           = "alert"
	evAlertUpdated    = "alert_updated"
	evMessage         = "message"
	evOrder           = "order"
	evOrderUpdated    = "order_updated"
	evSuggestion      = "suggestion"
	evOperatorChanged = "operator_changed"
	evShiftEnded      = "shift_ended"
	evSiteChanged     = "site_changed"
)

// needs maps an event type to the menu keys of which a role needs one to receive it (A:lib/live/filter.ts
// NEEDS). operator_changed also goes to the live map: the unit panel shows the operator.
var needs = map[string][]string{
	evMessage:         {KeyChat},
	evOrder:           {KeyDispatch},
	evOrderUpdated:    {KeyDispatch},
	evSuggestion:      {KeyDispatch},
	evOperatorChanged: {KeyLive, KeyAttendance, KeyDispatch},
	evShiftEnded:      {KeyLive, KeyAttendance, KeyDispatch},
}

// AlertVisibleTo: an alert goes only to the base roles it is aimed at (SeesAllAlerts sees all).
func AlertVisibleTo(targetRoles []string, baseRole string) bool {
	return SeesAllAlerts(baseRole) || slices.Contains(targetRoles, baseRole)
}

// FilterForRole reports whether a control room SSE event of type evType reaches role (old filterForRole).
// targetRoles is the alert's data.targetRoles and is only read for alert and alert_updated. A role that was deleted
// only hears that access changed, so the browser reloads.
func FilterForRole(evType string, targetRoles []string, role, baseRole string, m Map) bool {
	if _, ok := m[role]; !ok {
		return evType == evSiteChanged
	}
	if evType == evAlert || evType == evAlertUpdated {
		return AlertVisibleTo(targetRoles, baseRole)
	}
	keys, restricted := needs[evType]
	if !restricted {
		return true
	}
	return slices.ContainsFunc(keys, func(k string) bool { return CanAccess(m, role, k) })
}
