package road

import (
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

// The cache of M:routes/road-graph.ts: within 5 s the cached graph is served unchecked, after that the fingerprint
// decides, and a reset rebuilds at once.
func TestGraphCacheFingerprint(t *testing.T) {
	pool := migratetest.Migrated(t)
	seed(t, pool)
	var c graphCache
	t0 := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	g1, err := c.get(t.Context(), pool, t0)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := g1.Edge("E2"); !ok || e.Active == nil || *e.Active || e.TwoWay == nil || *e.TwoWay {
		t.Fatalf("inactive one-way E2 not kept as such: %+v", e)
	}
	if _, _, ok := g1.Node("N3"); !ok {
		t.Fatal("node N3 missing")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE road_segment SET updated_at = now() + interval '1 minute' WHERE id = 'E1'`); err != nil {
		t.Fatal(err)
	}
	if g, _ := c.get(t.Context(), pool, t0.Add(graphCheckEvery-time.Millisecond)); g != g1 {
		t.Fatal("rebuilt within 5 s")
	}
	g2, err := c.get(t.Context(), pool, t0.Add(graphCheckEvery))
	if err != nil || g2 == g1 {
		t.Fatalf("not rebuilt after the roads changed (err %v)", err)
	}
	// unchanged roads: same graph, and the check time moves on
	if g, _ := c.get(t.Context(), pool, t0.Add(3*graphCheckEvery)); g != g2 {
		t.Fatal("rebuilt without a change")
	}
	c.reset()
	if g, _ := c.get(t.Context(), pool, t0.Add(3*graphCheckEvery)); g == g2 || g == nil {
		t.Fatal("not rebuilt after reset")
	}
}
