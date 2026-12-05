package main

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/geofence"
	"github.com/perspective-team/fms-be/internal/health"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// deps is what the route registrations need. Each domain takes the fields it uses.
type deps struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	cfg  config.Config
	site *sitestate.Provider
	// hub is the SSE hub (Task 6 sets it and its shutdown hook); nil until then.
	hub interface{ Close() }
}

// registerRoutes registers every API route. Huma binds the API middlewares when an operation is registered, so
// the order is the contract: routes above sitestate.Middleware get no site state (the old code served them without
// handle()), routes below get it in the context (sitestate.From). One line per domain.
func registerRoutes(api huma.API, mux *http.ServeMux, d deps) {
	_ = mux // plain handlers (SSE) register here
	health.RegisterRoutes(api, health.NewHandler(d.pool.Ping, func(ctx context.Context) error { return d.rdb.Ping(ctx).Err() }))

	api.UseMiddleware(sitestate.Middleware(d.site))

	tablet := auth.RequireTablet(auth.NewStore(d.pool, d.rdb, d.cfg))
	road.RegisterRoutes(api, road.NewHandler(road.NewService(d.pool)), tablet)
	geofence.RegisterRoutes(api, geofence.NewHandler(d.pool), tablet)
}
