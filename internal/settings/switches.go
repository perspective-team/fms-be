package settings

import (
	"context"
	"math"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/zodx"
)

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

// fleetLimitText is the message of the first check of fleetLimitSchema that v fails, "" when v is fine.
func fleetLimitText(v float64) string {
	switch {
	case v != math.Trunc(v):
		return "Batas hauler harus angka bulat."
	case v < 1:
		return "Batas hauler minimal 1."
	case v > fleetTrucksCeiling:
		return "Batas hauler maksimal 200."
	}
	return ""
}

// Resolve is fleetLimitSchema.
func (in *FleetLimitInput) Resolve(ctx huma.Context) []error {
	if in.Body.MaxTrucks == nil {
		return zodx.InvalidType(zodx.TypeNumber, zodx.MissingKey).At(ctx.Context(), zodx.Body, "maxTrucks")
	}
	if msg := fleetLimitText(*in.Body.MaxTrucks); msg != "" {
		return zodx.BodyIssue(ctx, "maxTrucks", msg)
	}
	return nil
}

// FleetLimit is GET /api/settings/fleet-limit (developer).
func (h *Handler) FleetLimit(ctx context.Context, _ *struct{}) (*FleetLimitOutput, error) {
	n, err := FleetLimit(ctx, h.svc.pool)
	if err != nil {
		return nil, err
	}
	out := &FleetLimitOutput{}
	out.Body.Data.MaxTrucks = n
	return out, nil
}

// SaveFleetLimit is PUT /api/settings/fleet-limit (developer).
func (h *Handler) SaveFleetLimit(ctx context.Context, in *FleetLimitInput) (*FleetLimitOutput, error) {
	n := int(*in.Body.MaxTrucks)
	if err := h.svc.saveFleetLimit(ctx, n, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	out := &FleetLimitOutput{}
	out.Body.Data.MaxTrucks = n
	return out, nil
}

// fleetLimitAudit is `data` of the fleet_limit_update audit row.
type fleetLimitAudit struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// saveFleetLimit stores the limit with its audit row (nothing when it did not change), then the open Dispatch board and
// Setting fleet load the new one.
func (s *Service) saveFleetLimit(ctx context.Context, maxTrucks int, actor string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockFleetLimit(ctx, tx); err != nil {
			return err
		}
		from, err := FleetLimit(ctx, tx)
		if err != nil || from == maxTrucks {
			return err
		}
		value, err := jsjson.Marshal(FleetLimitDTO{MaxTrucks: maxTrucks})
		if err != nil {
			return err
		}
		if err := saveSetting(ctx, tx, keyFleetLimit, value, actor); err != nil {
			return err
		}
		data, err := jsjson.Marshal(fleetLimitAudit{From: from, To: maxTrucks})
		if err != nil {
			return err
		}
		return auditFleetLimit(ctx, tx, actor, data)
	})
	if err != nil {
		return err
	}
	s.afterCommit(ctx, func(ctx context.Context) error {
		return realtime.Publish(ctx, s.rdb, realtime.Event{Type: uiSiteChanged, Data: siteChangedData{Kind: kindFleets}}, "")
	})
	return nil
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
	Enabled bool `json:"enabled"`
}

// QuickLoginInput is PUT /api/settings/quick-login.
type QuickLoginInput struct{ Body QuickLoginBody }
