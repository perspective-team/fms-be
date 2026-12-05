package road

import (
	"context"
	"sync"
	"time"

	"github.com/perspective-team/fms-be/internal/geo"
)

// graphCheckEvery: another api instance also edits roads (#36), so the fingerprint is checked at most every 5 s.
const graphCheckEvery = 5 * time.Second

// graphCache is the per-process cache of M:routes/road-graph.ts. A built graph is never changed, so callers share it.
type graphCache struct {
	mu    sync.Mutex // held while loading, so concurrent callers wait for one load (the old shared promise)
	key   string
	at    time.Time
	graph *geo.RoadGraph
}

// cache is the one package-level state allowed here: the road graph of this process, like the old module `cache`.
var cache graphCache

// Graph is roadGraph(): the road graph from the DB, cached per process and rebuilt when the road tables changed.
func Graph(ctx context.Context, db DBTX) (*geo.RoadGraph, error) {
	return cache.get(ctx, db, time.Now())
}

// ResetGraph is resetRoadGraph(): the roads changed in this process, rebuild on the next use without waiting 5 s.
func ResetGraph() { cache.reset() }

func (c *graphCache) get(ctx context.Context, db DBTX, now time.Time) (*geo.RoadGraph, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.graph != nil && now.Sub(c.at) < graphCheckEvery {
		return c.graph, nil
	}
	key, err := networkKey(ctx, db)
	if err != nil {
		return nil, err
	}
	if c.graph != nil && c.key == key {
		c.at = now
		return c.graph, nil
	}
	g, err := buildGraph(ctx, db)
	if err != nil {
		c.graph = nil // the old cache was replaced by the failed load, then cleared
		return nil, err
	}
	c.key, c.at, c.graph = key, now, g
	return g, nil
}

func (c *graphCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.graph = nil
}
