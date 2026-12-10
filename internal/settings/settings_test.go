package settings

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

func newService(t *testing.T) (*Service, *pgxpool.Pool) {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	return NewService(pool, rdb, sitestate.NewProvider(pool, rdb)), pool
}

func setSetting(t *testing.T, pool *pgxpool.Pool, key, value string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_setting (key, value) VALUES ($1, $2::jsonb)
	  ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, value); err != nil {
		t.Fatal(err)
	}
}

func profileCtx(ctx context.Context, profile string) context.Context {
	return sitestate.WithState(ctx, sitestate.State{Profile: profile})
}

func targetMap(c siteconfig.Config) map[string]float64 {
	m := map[string]float64{}
	for _, tg := range c.Targets.PerShift {
		m[tg.Code] = tg.Value
	}
	return m
}

// effectiveConfig of the old backend (M:settings/settings.service.ts:18): site.json of the active profile with the
// `site_setting` rows laid over it. One rule changes, every other rule and target stays the site.json value.
func TestEffectiveConfigOverrides(t *testing.T) {
	s, pool := newService(t)
	base, err := siteconfig.Load("bka")
	if err != nil {
		t.Fatal(err)
	}
	setSetting(t, pool, "rules", `{"overspeed":{"tolerance_kmh":7},"idle":{}}`)
	setSetting(t, pool, "targets", `{"OB":9000,"NEWM":100}`)
	got, err := s.EffectiveConfig(profileCtx(t.Context(), "bka"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Rules.Overspeed.ToleranceKmh != 7 {
		t.Errorf("tolerance_kmh = %v, want 7", got.Rules.Overspeed.ToleranceKmh)
	}
	if got.Rules.Overspeed.MinDurationS != base.Rules.Overspeed.MinDurationS ||
		got.Rules.Idle.MinMinutes != base.Rules.Idle.MinMinutes ||
		got.Rules.Fuel != base.Rules.Fuel || got.Rules.Offline != base.Rules.Offline {
		t.Errorf("a rule outside the override changed: %+v", got.Rules)
	}
	checkOverriddenTargets(t, base, got)
	if got.Site != base.Site {
		t.Errorf("site changed: %+v", got.Site)
	}
}

// OB is overridden in its own place, COAL stays the site.json value, NEWM is appended.
func checkOverriddenTargets(t *testing.T, base, got siteconfig.Config) {
	t.Helper()
	var codes []string
	for _, tg := range got.Targets.PerShift {
		codes = append(codes, tg.Code)
	}
	if len(codes) != 3 || codes[0] != "OB" || codes[1] != "COAL" || codes[2] != "NEWM" {
		t.Fatalf("target order %v, want [OB COAL NEWM]", codes)
	}
	m := targetMap(got)
	if m["OB"] != 9000 || m["COAL"] != targetMap(base)["COAL"] || m["NEWM"] != 100 {
		t.Errorf("targets %v", m)
	}
}

// No rows: the config is site.json as it is. A broken value (out of bounds) is ignored as a whole, the other key still
// applies (DB:settings.ts loadSettings: safeParse per key).
func TestEffectiveConfigNoRowsAndBrokenRow(t *testing.T) {
	s, pool := newService(t)
	base, err := siteconfig.Load("bka")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.EffectiveConfig(profileCtx(t.Context(), "bka"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, base) {
		t.Errorf("no rows: config differs from site.json:\n got  %+v\n want %+v", got, base)
	}
	s.Invalidate()
	setSetting(t, pool, "rules", `{"overspeed":{"tolerance_kmh":99}}`)
	setSetting(t, pool, "targets", `{"OB":9000}`)
	got, err = s.EffectiveConfig(profileCtx(t.Context(), "bka"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Rules.Overspeed.ToleranceKmh != base.Rules.Overspeed.ToleranceKmh {
		t.Errorf("a broken rules value was applied: %v", got.Rules.Overspeed.ToleranceKmh)
	}
	if targetMap(got)["OB"] != 9000 {
		t.Errorf("the valid targets value was dropped: %v", targetMap(got))
	}
}

// The base is the active profile's site.json: the profile comes from the request state, bka when there is none.
func TestEffectiveConfigProfile(t *testing.T) {
	s, _ := newService(t)
	wbn, err := siteconfig.Load("wbn")
	if err != nil {
		t.Fatal(err)
	}
	bka, err := siteconfig.Load("bka")
	if err != nil {
		t.Fatal(err)
	}
	if wbn.Site.Name == bka.Site.Name {
		t.Fatal("test needs two profiles with different site names")
	}
	got, err := s.EffectiveConfig(profileCtx(t.Context(), "wbn"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Site.Name != wbn.Site.Name {
		t.Errorf("wbn: site %q, want %q", got.Site.Name, wbn.Site.Name)
	}
	// another profile is not served from the wbn copy
	if got, err = s.EffectiveConfig(t.Context()); err != nil || got.Site.Name != bka.Site.Name {
		t.Errorf("default profile: site %q (%v), want %q", got.Site.Name, err, bka.Site.Name)
	}
}

// The old cache: 10 s, dropped by save (here Invalidate).
func TestEffectiveConfigCache(t *testing.T) {
	s, pool := newService(t)
	clock := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	ctx := profileCtx(t.Context(), "bka")
	tolerance := func() float64 {
		c, err := s.EffectiveConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return c.Rules.Overspeed.ToleranceKmh
	}
	setSetting(t, pool, "rules", `{"overspeed":{"tolerance_kmh":4}}`)
	if got := tolerance(); got != 4 {
		t.Fatalf("first read %v, want 4", got)
	}
	setSetting(t, pool, "rules", `{"overspeed":{"tolerance_kmh":6}}`)
	clock = clock.Add(cacheTTL - time.Millisecond)
	if got := tolerance(); got != 4 {
		t.Errorf("within 10 s: %v, want the cached 4", got)
	}
	clock = clock.Add(time.Millisecond)
	if got := tolerance(); got != 6 {
		t.Errorf("after 10 s: %v, want 6", got)
	}
	setSetting(t, pool, "rules", `{"overspeed":{"tolerance_kmh":8}}`)
	s.Invalidate()
	if got := tolerance(); got != 8 {
		t.Errorf("after Invalidate: %v, want 8", got)
	}
}
