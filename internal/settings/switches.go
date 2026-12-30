package settings

import "github.com/perspective-team/fms-be/internal/jsjson"

// The two developer switches of Pengaturan: the fleet limit of the site and the quick login of every site.

// FleetLimitDTO is the old FleetLimit.
type FleetLimitDTO struct {
	MaxTrucks int `json:"maxTrucks"`
}

// FleetLimitOutput is GET and PUT /api/settings/fleet-limit.
type FleetLimitOutput struct {
	Body struct {
		Data FleetLimitDTO `json:"data"`
	}
}

// FleetLimitBody is fleetLimitSchema.
type FleetLimitBody struct {
	MaxTrucks *float64 `json:"maxTrucks,omitempty" doc:"Required. Whole number 1 to 200."`
}

// FleetLimitInput is PUT /api/settings/fleet-limit.
type FleetLimitInput struct {
	RawBody []byte
	Body    FleetLimitBody
}

// QuickLoginDTO is the old QuickLogin.
type QuickLoginDTO struct {
	Enabled   bool         `json:"enabled"`
	UpdatedBy *string      `json:"updatedBy"`
	UpdatedAt *jsjson.Time `json:"updatedAt"`
}

// QuickLoginOutput is GET and PUT /api/settings/quick-login.
type QuickLoginOutput struct {
	Body struct {
		Data QuickLoginDTO `json:"data"`
	}
}

// QuickLoginBody is quickLoginSchema.
type QuickLoginBody struct {
	Enabled *bool `json:"enabled,omitempty" doc:"Required."`
}

// QuickLoginInput is PUT /api/settings/quick-login.
type QuickLoginInput struct {
	RawBody []byte
	Body    QuickLoginBody
}
