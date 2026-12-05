package road

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/geo"
)

// graphCheckEvery: another api instance also edits roads (#36), so the fingerprint is checked at most every 5 s.
const graphCheckEvery = 5 * time.Second

// GraphCache is the road graph cache of M:routes/road-graph.ts. cmd/api builds one per process and shares it, like
// the old module `cache`. A built graph is never changed, so callers share it. Safe for concurrent use.
type GraphCache struct {
	pool  *pgxpool.Pool
	now   func() time.Time
	mu    sync.Mutex // held while loading, so concurrent callers wait for one load (the old shared promise)
	key   string
	at    time.Time
	graph *geo.RoadGraph
}

// NewGraphCache returns an empty cache on the pool.
func NewGraphCache(pool *pgxpool.Pool) *GraphCache {
	return &GraphCache{pool: pool, now: time.Now}
}

// Get is roadGraph(): the road graph from the DB, rebuilt when the road tables changed.
func (c *GraphCache) Get(ctx context.Context) (*geo.RoadGraph, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.graph != nil && now.Sub(c.at) < graphCheckEvery {
		return c.graph, nil
	}
	key, err := networkKey(ctx, c.pool)
	if err != nil {
		return nil, err
	}
	if c.graph != nil && c.key == key {
		c.at = now
		return c.graph, nil
	}
	g, err := buildGraph(ctx, c.pool)
	if err != nil {
		c.graph = nil // the old cache was replaced by the failed load, then cleared
		return nil, err
	}
	c.key, c.at, c.graph = key, now, g
	return g, nil
}

// Reset is resetRoadGraph(): the roads changed in this process, rebuild on the next use without waiting 5 s.
func (c *GraphCache) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.graph = nil
}
