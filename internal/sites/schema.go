// Package sites serves the site cards and the Sites overview wall (old modules/sites): figures of every site the
// account may open, each read from its own Redis and schema within a time limit.
package sites

import "github.com/perspective-team/fms-be/internal/jsjson"

// SiteUnitCountsDTO is `units` of the live shift KPI: the number of units per status.
type SiteUnitCountsDTO struct {
	Operating   int `json:"operating"`
	Delay       int `json:"delay"`
	Standby     int `json:"standby"`
	Breakdown   int `json:"breakdown"`
	Maintenance int `json:"maintenance"`
	Offline     int `json:"offline"`
}

// SiteProductionDTO is one material of the running shift.
type SiteProductionDTO struct {
	Label  string     `json:"label"`
	Unit   string     `json:"unit"`
	Actual jsjson.Num `json:"actual"`
	Target jsjson.Num `json:"target"`
}

// SiteSummaryDTO is the old SiteSummary.
type SiteSummaryDTO struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Href       *string             `json:"href" doc:"Home page of the role on that site; null for a role without a menu."`
	State      string              `json:"state" enum:"live,stale,empty,unavailable" doc:"stale: telemetry stopped; empty: no data yet; unavailable: the site did not answer."`
	AgeS       *int64              `json:"ageS" doc:"Age of the last telemetry in seconds."`
	Units      *SiteUnitCountsDTO  `json:"units" doc:"Only while live."`
	Production []SiteProductionDTO `json:"production"`
	OpenAlerts *int                `json:"openAlerts"`
}

// SitesDTO is `{ sites }`.
type SitesDTO struct {
	Sites []SiteSummaryDTO `json:"sites"`
}

// SitesOutput is GET /api/sites.
type SitesOutput struct {
	Body struct {
		Data SitesDTO `json:"data"`
	}
}

// TVHourDTO is one hour of the wall chart; Volume is null while the hour is not over.
type TVHourDTO struct {
	Hour   string      `json:"hour"`
	Volume *jsjson.Num `json:"volume"`
}

// TVHourlyDTO is the first material per hour of the shift.
type TVHourlyDTO struct {
	Label string      `json:"label"`
	Unit  string      `json:"unit"`
	Plan  jsjson.Num  `json:"plan"`
	Hours []TVHourDTO `json:"hours"`
}

// TVLiveDTO is what a site card shows only while the site is live.
type TVLiveDTO struct {
	Now       jsjson.Time  `json:"now" doc:"Site clock."`
	Clock     string       `json:"clock" doc:"The site clock as text in the zone of the site."`
	TZ        string       `json:"tz"`
	ShiftName string       `json:"shiftName"`
	Progress  jsjson.Num   `json:"progress" doc:"Part of the shift that has passed, 0 to 1."`
	Units     [][]any      `json:"units" doc:"[unit id, lon, lat, status] per unit."`
	Hourly    *TVHourlyDTO `json:"hourly"`
}

// TVAlertDTO is one of the most important open alerts of a site.
type TVAlertDTO struct {
	ID       int64   `json:"id"`
	Severity string  `json:"severity" enum:"critical,warning"`
	Title    string  `json:"title"`
	Location *string `json:"location"`
	AgeS     int64   `json:"ageS" doc:"Age by the site clock, in seconds."`
}

// TVSiteDTO is the old TvSite: the summary plus the card of the wall.
type TVSiteDTO struct {
	SiteSummaryDTO
	Live   *TVLiveDTO   `json:"live"`
	Alerts []TVAlertDTO `json:"alerts" nullable:"true" doc:"null: could not be read."`
}

// TVSitesDTO is `{ sites }` of the wall.
type TVSitesDTO struct {
	Sites []TVSiteDTO `json:"sites"`
}

// TVOutput is GET /api/sites/tv.
type TVOutput struct {
	SetCookie string `header:"Set-Cookie" doc:"Only for an account that can look only: the wall stays logged in."`
	Body      struct {
		Data TVSitesDTO `json:"data"`
	}
}
