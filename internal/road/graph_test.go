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
	c := NewGraphCache(pool)
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	at := func(d time.Duration) *GraphCache { now = time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC).Add(d); return c }
	g1, err := c.Get(t.Context())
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
	if g, _ := at(graphCheckEvery - time.Millisecond).Get(t.Context()); g != g1 {
		t.Fatal("rebuilt within 5 s")
	}
	g2, err := at(graphCheckEvery).Get(t.Context())
	if err != nil || g2 == g1 {
		t.Fatalf("not rebuilt after the roads changed (err %v)", err)
	}
	// unchanged roads: same graph, and the check time moves on
	if g, _ := at(3 * graphCheckEvery).Get(t.Context()); g != g2 {
		t.Fatal("rebuilt without a change")
	}
	c.Reset()
	if g, _ := c.Get(t.Context()); g == g2 || g == nil {
		t.Fatal("not rebuilt after reset")
	}
}
