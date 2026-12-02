// Package health serves GET /api/health for Docker and monitoring: it probes Postgres and Redis.
package health

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	probeTimeout   = 1500 * time.Millisecond
	statusOK       = "ok"
	statusDown     = "down"
	statusDegraded = "degraded"
	// Same layout as JavaScript toISOString(): UTC, milliseconds, literal Z.
	isoMillis = "2006-01-02T15:04:05.000Z"
)

// Probe checks one dependency; a nil error means it is up.
type Probe func(ctx context.Context) error

// Handler holds the dependency probes.
type Handler struct {
	db, redis Probe
}

// NewHandler builds a Handler from the Postgres and Redis probes.
func NewHandler(db, redis Probe) *Handler { return &Handler{db: db, redis: redis} }

// Data is the payload inside {"data": ...}; field order matches the old backend's JSON.
type Data struct {
	Status string `json:"status" enum:"ok,degraded"`
	DB     string `json:"db" enum:"ok,down"`
	Redis  string `json:"redis" enum:"ok,down"`
	TS     string `json:"ts"`
}

// Output carries the status code and no-store header next to the body, so a degraded check still returns {data}.
type Output struct {
	Status       int
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data Data `json:"data"`
	}
}

// Check runs both probes in parallel, each limited to 1.5 s.
func (h *Handler) Check(ctx context.Context, _ *struct{}) (*Output, error) {
	var dbState, redisState string
	var wg sync.WaitGroup
	wg.Go(func() { dbState = run(ctx, "db", h.db) })
	wg.Go(func() { redisState = run(ctx, "redis", h.redis) })
	wg.Wait()

	out := &Output{Status: http.StatusOK, CacheControl: "no-store"}
	out.Body.Data = Data{
		Status: statusOK, DB: dbState, Redis: redisState,
		TS: time.Now().UTC().Format(isoMillis),
	}
	if dbState != statusOK || redisState != statusOK {
		out.Status = http.StatusServiceUnavailable
		out.Body.Data.Status = statusDegraded
	}
	return out, nil
}

func run(ctx context.Context, name string, p Probe) string {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if err := p(ctx); err != nil {
		slog.WarnContext(ctx, "health probe failed", "probe", name, "err", err)
		return statusDown
	}
	return statusOK
}
