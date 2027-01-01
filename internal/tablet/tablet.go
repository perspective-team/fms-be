// Package tablet is the API of the operator tablet (/api/tablet/*): login screen, session, and (Tasks 9 and 10) the
// work flow, state and stream. Port of M:tablet (tablet.controller.ts, tablet.service.ts, tablet.repository.ts).
// Response DTOs are below; their field order is the old object literal or SQL column order.
package tablet

import "github.com/perspective-team/fms-be/internal/jsjson"

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.

// TabletUnitDTO is one row of tabletUnits() (columns id, cls, model, fleet_id).
type TabletUnitDTO struct {
	ID      string  `json:"id"`
	Cls     string  `json:"cls"`
	Model   string  `json:"model"`
	FleetID *string `json:"fleetId"`
}

// RosterOperatorDTO is one row of roster() (columns id, name, employee_no, photo_updated_at, is_roster).
type RosterOperatorDTO struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	EmployeeNo     *string      `json:"employeeNo"`
	PhotoUpdatedAt *jsjson.Time `json:"photoUpdatedAt"`
	IsRoster       bool         `json:"isRoster"`
}

// RosterOtherDTO is one row of crewOperatorsElsewhere() (columns id, name, employee_no, photo_updated_at, unit_id).
type RosterOtherDTO struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	EmployeeNo     *string      `json:"employeeNo"`
	PhotoUpdatedAt *jsjson.Time `json:"photoUpdatedAt"`
	UnitID         string       `json:"unitId"`
}

// RosterDTO is the rosterFor literal (tablet.service.ts:160): shiftName, crew, operators, others, timeZone, tzLabel.
type RosterDTO struct {
	ShiftName string              `json:"shiftName"`
	Crew      string              `json:"crew"`
	Expected  *string             `json:"expected" doc:"Id of the operator the control room picked for this unit: the first row of operators, select it on the login screen. Null when nobody was picked."`
	Operators []RosterOperatorDTO `json:"operators"`
	Others    []RosterOtherDTO    `json:"others"`
	TimeZone  string              `json:"timeZone" doc:"Time zone of the site (IANA). Show every time in this zone."`
	TzLabel   string              `json:"tzLabel" doc:"Short label of the zone, for example WITA."`
}

// TabletLoginOperatorDTO is `operator: { id, name }` of the login result.
type TabletLoginOperatorDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TabletLoginDTO is the login literal (tablet.service.ts:284): unitId, operator, sessionId. Token is the D-P4-3
// addition, sent only to a client with `X-FMS-Client: android`.
type TabletLoginDTO struct {
	UnitID    string                 `json:"unitId"`
	Operator  TabletLoginOperatorDTO `json:"operator"`
	SessionID int64                  `json:"sessionId"`
	Token     *string                `json:"token,omitempty" doc:"Session token for Authorization: Bearer; only with X-FMS-Client: android."`
}

// TabletLogoutDTO is `{ loggedOut: true }`.
type TabletLogoutDTO struct {
	LoggedOut bool `json:"loggedOut"`
}
