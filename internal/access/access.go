// Package access holds the pure access rules of the control room: who may open which menu key, the home page
// of a role and the event filter of the live stream. Ported from D:access.ts, the key catalog of
// S:access.ts, homeFor of A:lib/nav.ts and A:lib/live/filter.ts. No IO: the map is loaded by the caller.
package access

import "slices"

// Menu keys (S:access.ts ACCESS_KEYS).
const (
	KeyLive        = "live"
	KeyUnits       = "units"
	KeyOverview    = "overview"
	KeyAlerts      = "alerts"
	KeyAttendance  = "attendance"
	KeyOperators   = "operators"
	KeyCameras     = "cameras"
	KeyDispatch    = "dispatch"
	KeyChat        = "chat"
	KeyGeofences   = "geofences"
	KeySiteEditor  = "site_editor"
	KeyMaintenance = "maintenance"
	KeyCutover     = "cutover"
	KeyPerformance = "performance"
	KeyProduction  = "production"
	KeyFuel        = "fuel"
	KeySafety      = "safety"
	KeyPlayback    = "playback"
	KeyReports     = "reports"
	KeyMaster      = "master"
	KeySettings    = "settings"
	KeyShifts      = "shifts"
	KeyAccess      = "access"
	KeyActivity    = "activity"
)

// Roles that code decides on. A custom role is judged by its base role, which is always one of the built-in roles.
const (
	RoleAdmin        = "admin"
	RoleCentralAdmin = "central_admin"
	RoleDeveloper    = "developer"
	RoleOwner        = "owner"
)

// Catalog is ACCESS_KEYS in catalog order, which is also the menu order (ACCESS_CATALOG). Read only.
var Catalog = []string{
	KeyLive, KeyUnits, KeyOverview, KeyAlerts, KeyAttendance, KeyOperators, KeyCameras, KeyDispatch, KeyChat,
	KeyGeofences, KeySiteEditor, KeyMaintenance, KeyCutover, KeyPerformance, KeyProduction, KeyFuel, KeySafety, KeyPlayback, KeyReports,
	KeyMaster, KeySettings, KeyShifts, KeyAccess, KeyActivity,
}

// lockedTo lists keys only some roles may own (S:access.ts lockedTo); keys not listed are open to all.
var lockedTo = map[string][]string{
	KeyAccess:   {RoleAdmin, RoleCentralAdmin, RoleDeveloper},
	KeyActivity: {RoleDeveloper},
}

// LockedTo returns the roles a key is locked to, or nil when it is not locked.
func LockedTo(key string) []string { return lockedTo[key] }

// lockedFor is true when the key is locked and role is not one of the roles it is locked to.
func lockedFor(key, role string) bool {
	to, ok := lockedTo[key]
	return ok && !slices.Contains(to, role)
}

// Entry is the access of one role. The json tags only exist to decode the test vectors.
type Entry struct {
	FullAccess bool     `json:"fullAccess"`
	HomeKey    string   `json:"homeKey"`
	Keys       []string `json:"keys"`
}

// Map is the access of every role (S:access.ts AccessMap). A role that is missing has no access.
type Map map[string]Entry

// CanAccess: a key locked to other roles is always false; otherwise full access or a listed key.
func CanAccess(m Map, role, key string) bool {
	if lockedFor(key, role) {
		return false
	}
	entry, ok := m[role]
	if !ok {
		return false
	}
	return entry.FullAccess || slices.Contains(entry.Keys, key)
}

// KeysOf lists every key the role may open, in catalog order (old accessKeysOf). Never nil.
func KeysOf(m Map, role string) []string {
	out := []string{}
	for _, k := range Catalog {
		if CanAccess(m, role, k) {
			out = append(out, k)
		}
	}
	return out
}

// SeesAllAlerts: these base roles see every alert, not only alerts aimed at their role.
func SeesAllAlerts(baseRole string) bool {
	return baseRole == RoleAdmin || baseRole == RoleCentralAdmin || baseRole == RoleDeveloper || baseRole == RoleOwner
}

// CanManageRoles: a role counts on every site, so the admin of one site may look at the menus per role, not change them.
func CanManageRoles(role string) bool { return role == RoleCentralAdmin || role == RoleDeveloper }

// ReadOnly: the role may only look; every request that changes data is refused, whatever menus it has (isReadOnlyRole).
func ReadOnly(role string) bool { return role == RoleOwner }
