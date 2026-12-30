package main

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/accessadmin"
	"github.com/perspective-team/fms-be/internal/activity"
	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/attendance"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/brand"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/corrective"
	"github.com/perspective-team/fms-be/internal/cutover"
	"github.com/perspective-team/fms-be/internal/demo"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/fleet"
	"github.com/perspective-team/fms-be/internal/geofence"
	"github.com/perspective-team/fms-be/internal/haulplan"
	"github.com/perspective-team/fms-be/internal/health"
	"github.com/perspective-team/fms-be/internal/live"
	"github.com/perspective-team/fms-be/internal/master"
	"github.com/perspective-team/fms-be/internal/material"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/overlay"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/replacement"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/route"
	"github.com/perspective-team/fms-be/internal/settings"
	"github.com/perspective-team/fms-be/internal/shiftplan"
	"github.com/perspective-team/fms-be/internal/sitemap"
	"github.com/perspective-team/fms-be/internal/siteprofile"
	"github.com/perspective-team/fms-be/internal/sites"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/sse"
	"github.com/perspective-team/fms-be/internal/tablet"
	"github.com/perspective-team/fms-be/internal/trail"
	"github.com/perspective-team/fms-be/internal/unit"
	"github.com/perspective-team/fms-be/internal/unitcontrol"
	"github.com/perspective-team/fms-be/internal/useradmin"
	"github.com/perspective-team/fms-be/internal/weather"
)

// coreDeps is what the routes without a site need.
type coreDeps struct {
	cfg  config.Config
	core *auth.Core
	rdb  *redis.Client // Redis number 0
	open sites.Open    // the database and Redis of one site, for the site cards
}

// registerCoreRoutes registers the routes without a site in the address, except GET /api/ui/context, which a site has too.
func registerCoreRoutes(api huma.API, d coreDeps) {
	health.RegisterRoutes(api, health.NewHandler(
		func(ctx context.Context) error { return d.core.Pool().Ping(ctx) }, func(ctx context.Context) error { return d.rdb.Ping(ctx).Err() }))
	auth.RegisterRoutes(api, auth.NewHandler(auth.NewService(d.core, d.rdb), d.core, d.cfg.TrustProxy))
	brand.RegisterRoutes(api) // logos of the active brand (open)
	useradmin.RegisterRoutes(api, useradmin.NewHandler(useradmin.NewService(d.core)), auth.RequireSession(d.core))
	sites.RegisterRoutes(api, sites.NewHandler(sites.NewService(d.core.Access(), d.open), d.core), auth.RequireSession(d.core))
}

// brandOnly gives the routes without a site the brand of the server; they have no site state.
func brandOnly(id string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		next(huma.WithContext(ctx, sitestate.WithState(ctx.Context(), sitestate.State{Brand: id})))
	}
}

// deps is what the route registrations of one site need. Each domain takes the fields it uses.
type deps struct {
	pool  *pgxpool.Pool // the account of the site
	rdb   *redis.Client // the Redis number of the site
	cfg   config.Config
	maps  string // folder of the base maps of the site
	site  *sitestate.Provider
	store *auth.Store
	hub   *sse.Hub         // the one Redis subscriber of the SSE streams of the site; closed by srv.Shutdown
	roads *road.GraphCache // the road graph cache of the site
	ui    *shiftplan.UIContext
}

// registerSiteRoutes registers every route under the address of a site. Huma binds the API middlewares when an operation is
// registered, so the order is the contract: routes above sitestate.Middleware get no site state (the old code served them
// without handle()), routes below get it in the context (sitestate.From). One line per domain.
func registerSiteRoutes(api huma.API, mux *http.ServeMux, d deps) {
	live.RegisterRoutes(mux, live.NewHandler(d.store, d.hub, d.rdb))
	tablet.RegisterStream(mux, tablet.NewStreamHandler(d.pool, d.rdb, d.store, d.hub))
	overlaySvc := overlay.NewService(d.pool, d.rdb)
	siteMaps := sitemap.NewService(d.pool, d.rdb, d.maps, overlaySource{overlaySvc})
	sitemap.RegisterTileRoute(api, sitemap.NewTileHandler(siteMaps), d.store) // outside handle() like the old tile route

	api.UseMiddleware(sitestate.Middleware(d.site))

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
	settingsSvc := settings.NewService(d.pool, d.rdb) // the one effective config cache (10 s), shared with the reports
	weatherSvc := weather.NewService(d.pool, d.rdb)   // shared with the reports and the demo
	reportRepo := report.NewRepository(d.pool)
	reports := report.NewService(reportRepo, settingsSvc, weatherSvc, d.rdb)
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
	// A route is sent as follow_route orders; route cannot import dispatch (dispatch reads routes), so it gets this function.
	route.RegisterRoutes(api, route.NewHandler(route.NewService(d.pool, d.rdb, d.roads, dispatchSvc.FollowRoute())), d.store)
	chat.RegisterRoutes(api, chat.NewHandler(chat.NewService(d.pool, d.rdb)), d.store)
	fleetSvc := fleet.NewService(d.pool, d.rdb, dispatchSvc, d.roads) // shared with the geofence editor (stop points) and Cari pengganti
	fleet.RegisterRoutes(api, fleet.NewHandler(fleetSvc), auth.RequireAccess(d.store), auth.RequireAccess(d.store, access.KeyDispatch))
	replacement.RegisterRoutes(api, replacement.NewHandler(replacement.NewService(d.pool, d.rdb, dispatchSvc, fleetSvc, d.roads, breakdowns.OpenForUnit)), d.store)
	alert.RegisterRoutes(api, alert.NewHandler(alert.NewService(d.pool, d.rdb, breakdowns.ForAlerts())), d.store)
	corrective.RegisterRoutes(api, corrective.NewHandler(corrective.NewService(d.pool, reportRepo), d.rdb), d.store)
	road.RegisterSignRoutes(api, road.NewSignHandler(road.NewSignService(d.pool, d.rdb, d.roads)), d.store) // Task 22: signs and DXF import
	overlay.RegisterRoutes(api, overlay.NewHandler(overlaySvc), d.store)                                    // C4b: pit design overlays

	// Pengaturan, the map files of the site and weather.
	settings.RegisterRoutes(api, settings.NewHandler(settingsSvc, d.store.Core()), auth.RequireAccess(d.store, access.KeySettings),
		auth.RequireRole(d.store, access.RoleDeveloper))
	siteprofile.RegisterRoutes(api, siteprofile.NewHandler(siteprofile.NewService()), d.store)
	weather.RegisterRoutes(api, weather.NewHandler(weatherSvc), auth.RequireAccess(d.store), auth.RequireAccess(d.store, access.KeyDispatch))
	shiftplan.RegisterRoutes(api, shiftplan.NewHandler(shiftplan.NewService(d.pool, d.rdb, d.site)), d.store, d.ui)
	material.RegisterRoutes(api, material.NewHandler(material.NewAdminService(d.pool, d.rdb)), auth.RequireAccess(d.store), auth.RequireAccess(d.store, access.KeyMaster))
	master.RegisterRoutes(api, master.NewHandler(master.NewService(d.pool), master.NewAdminService(d.pool, d.rdb)), auth.RequireAccess(d.store), auth.RequireAccess(d.store, access.KeyMaster))
	accessadmin.RegisterRoutes(api, accessadmin.NewHandler(accessadmin.NewService(d.store.Core(), d.pool)), d.store)
	activity.RegisterRoutes(api, activity.NewHandler(activity.NewService(d.pool, d.store)), d.store)

	// Units (list, detail tabs, history, track, Excel) and the haul trail of the site editor.
	unit.RegisterRoutes(api, unit.NewHandler(unit.NewService(d.pool, d.rdb, master.NewService(d.pool), weatherSvc), d.store, d.rdb), d.store)
	trail.RegisterRoutes(api, trail.NewHandler(trail.NewService(d.pool), d.rdb), d.store)

	// Site editor: roads and road points (any login reads, `site_editor` writes).
	roadEditor := road.NewEditorService(d.pool, d.rdb, d.roads)
	road.RegisterEditorRoutes(api, road.NewEditorHandler(roadEditor),
		auth.RequireAccess(d.store), auth.RequireAccess(d.store, access.KeySiteEditor))
	sitemap.RegisterRoutes(api, sitemap.NewHandler(siteMaps), d.store, requireTablet) // base maps, site and tablet map

	// Site editor: geofences and destination boxes (any login reads, `site_editor` or `master` writes).
	geofence.RegisterEditorRoutes(api, geofence.NewEditorHandler(geofence.NewEditorService(d.pool, d.rdb, roadEditor, fleetSvc)),
		auth.RequireAccess(d.store), auth.RequireAccess(d.store, access.KeySiteEditor, access.KeyMaster))
	// Demo Panel: 404 when DEMO_PANEL_ENABLED is false, before the session check.
	demo.RegisterRoutes(api, demo.NewHandler(demo.NewService(d.pool, d.rdb, dispatchSvc, chat.NewService(d.pool, d.rdb), weatherSvc, d.roads)),
		demo.Enabled(d.cfg.DemoPanelEnabled), auth.RequireUser(d.store), auth.RequireAccess(d.store, access.KeyDispatch))

	// Koreksi & tutup shift, and the status, operator and HM of a unit set from the control room.
	cutover.RegisterRoutes(api, cutover.NewHandler(cutover.NewService(d.pool, d.store.Core().Pool(), d.rdb, reportRepo)), d.store)
	haulplan.RegisterRoutes(api, haulplan.NewHandler(haulplan.NewService(d.pool, d.rdb)), d.store)
	unitcontrol.RegisterRoutes(api, unitcontrol.NewHandler(
		unitcontrol.NewService(d.pool, d.rdb, tabletSvc, chat.NewService(d.pool, d.rdb), breakdowns.OpenForUnit)), d.store)
}
