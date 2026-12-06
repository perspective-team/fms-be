package main

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/attendance"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/geofence"
	"github.com/perspective-team/fms-be/internal/health"
	"github.com/perspective-team/fms-be/internal/live"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/settings"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/sse"
	"github.com/perspective-team/fms-be/internal/tablet"
	"github.com/perspective-team/fms-be/internal/weather"
)

// deps is what the route registrations need. Each domain takes the fields it uses.
type deps struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	cfg   config.Config
	site  *sitestate.Provider
	store *auth.Store      // the one session store (and role access cache) of the process
	hub   *sse.Hub         // the one Redis subscriber of the SSE streams; closed by srv.Shutdown
	roads *road.GraphCache // the one road graph cache of the process
}

// registerRoutes registers every API route. Huma binds the API middlewares when an operation is registered, so
// the order is the contract: routes above sitestate.Middleware get no site state (the old code served them without
// handle()), routes below get it in the context (sitestate.From). One line per domain.
func registerRoutes(api huma.API, mux *http.ServeMux, d deps) {
	health.RegisterRoutes(api, health.NewHandler(d.pool.Ping, func(ctx context.Context) error { return d.rdb.Ping(ctx).Err() }))
	live.RegisterRoutes(mux, live.NewHandler(d.store, d.hub, d.rdb)) // plain SSE handler, outside handle() like the old route
	tablet.RegisterStream(mux, tablet.NewStreamHandler(d.pool, d.rdb, d.store, d.hub))

	api.UseMiddleware(sitestate.Middleware(d.site))
	auth.RegisterRoutes(api, auth.NewHandler(auth.NewService(d.pool, d.rdb), d.store, d.cfg.TrustProxy))

	// Shared services for every domain.
	requireTablet := auth.RequireTablet(d.store)
	// The tablet service needs the breakdown service and the breakdown resolve path needs the tablet service
	// (EndSessionsAfterRepair): the breakdown one gets it through a function that reads tabletSvc once it is built.
	var tabletSvc *tablet.Service
	breakdowns := breakdown.NewService(d.pool, d.rdb, breakdown.WithEndSessions(
		func(ctx context.Context, unitID string, at time.Time, actor string) (bool, error) {
			return tabletSvc.EndSessionsAfterRepair(ctx, unitID, at, actor)
		}))
	photos := operator.NewService(d.pool)
	settingsSvc := settings.NewService(d.pool, d.rdb) // one per process: the effective config is cached 10 s
	reports := report.NewService(report.NewRepository(d.pool), settingsSvc, weather.NewService(d.pool), d.rdb)
	tabletSvc = tablet.NewService(d.pool, d.rdb, d.store, breakdowns, photos, d.roads)

	road.RegisterRoutes(api, road.NewHandler(road.NewService(d.pool)), requireTablet)
	geofence.RegisterRoutes(api, geofence.NewHandler(d.pool), requireTablet)
	tablet.RegisterRoutes(api, tablet.NewHandler(tabletSvc, d.store), requireTablet)
	report.RegisterRoutes(api, report.NewHandler(reports, d.rdb), d.store)

	// Control room domains (Phase 5).
	dispatchSvc := dispatch.NewAPIService(d.pool, d.rdb, breakdowns.OpenForUnit).WithRoads(d.roads)
	dispatch.RegisterRoutes(api, dispatch.NewHandler(dispatchSvc), d.store)
	operator.RegisterRoutes(api, operator.NewHandler(photos), d.store)
	attendance.RegisterRoutes(api, attendance.NewHandler(attendance.NewService(d.pool, d.rdb)), d.store)
	breakdown.RegisterRoutes(api, breakdown.NewHandler(breakdowns), d.store)
	chat.RegisterRoutes(api, chat.NewHandler(chat.NewService(d.pool, d.rdb)), d.store)

	// Last: the hand-written spec parts (security, the two SSE streams, tablet errors), cmd/api/apidoc.go.
	documentAPI(api.OpenAPI())
}
