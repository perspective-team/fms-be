package auth

import (
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

var testMap = access.Map{"safety": {FullAccess: false, HomeKey: "live", Keys: []string{"live"}}}

// fakeAccess is the port of the mocks in A:server/auth/access.test.ts: loadAccessMap counted and failable,
// Date.now() under the test's control, the version in the slot's Redis.
type fakeAccess struct {
	cache *AccessCache
	rdb   *redis.Client
	loads atomic.Int32
	fail  atomic.Bool
	clock time.Time
	mu    sync.Mutex
}

func newFakeAccess(t *testing.T, rdb *redis.Client) *fakeAccess {
	t.Helper()
	f := &fakeAccess{rdb: rdb, clock: time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)}
	f.cache = NewAccessCache(nil, rdb)
	f.cache.load = func(context.Context) (access.Map, []Role, error) {
		f.loads.Add(1)
		if f.fail.Swap(false) {
			return nil, nil, errors.New("db mati")
		}
		return testMap, nil, nil
	}
	f.cache.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.clock
	}
	return f
}

func (f *fakeAccess) advance(d time.Duration) {
	f.mu.Lock()
	f.clock = f.clock.Add(d)
	f.mu.Unlock()
}

func (f *fakeAccess) get(t *testing.T) access.Map {
	t.Helper()
	m, err := f.cache.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f *fakeAccess) wantLoads(t *testing.T, n int32) {
	t.Helper()
	if got := f.loads.Load(); got != n {
		t.Fatalf("loadAccessMap called %d times, want %d", got, n)
	}
}

func liveRedis(t *testing.T, version string) *redis.Client {
	t.Helper()
	rdb := testenv.Redis(t)
	ctx := t.Context()
	rdb.Set(ctx, realtime.KeyAccessVersion, version, 0)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), realtime.KeyAccessVersion) })
	return rdb
}

func closedRedis() *redis.Client {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	_ = rdb.Close()
	return rdb
}

func TestAccessConstants(t *testing.T) {
	if accessFallback != 30*time.Second || accessVersionTimeout != 300*time.Millisecond {
		t.Fatal(accessFallback, accessVersionTimeout)
	}
}

func TestAccessSameVersionReadsDBOnce(t *testing.T) {
	f := newFakeAccess(t, liveRedis(t, "1"))
	if m := f.get(t); !reflect.DeepEqual(m, testMap) {
		t.Fatal(m)
	}
	f.get(t)
	f.get(t)
	f.wantLoads(t, 1)
}

func TestAccessVersionBumpReloads(t *testing.T) {
	f := newFakeAccess(t, liveRedis(t, "1"))
	f.get(t)
	f.rdb.Set(t.Context(), realtime.KeyAccessVersion, "2", 0)
	f.get(t)
	f.wantLoads(t, 2)
}

func TestAccessRedisDownCacheThenReloadAfter30s(t *testing.T) {
	f := newFakeAccess(t, closedRedis())
	f.get(t)
	f.advance(29 * time.Second)
	f.get(t)
	f.wantLoads(t, 1)
	f.advance(time.Second)
	f.get(t)
	f.wantLoads(t, 2)
}

func TestAccessHangingGetUsesCacheWithin300ms(t *testing.T) {
	f := newFakeAccess(t, liveRedis(t, "1"))
	f.get(t)
	stalled := redis.NewClient(&redis.Options{Addr: stalledServer(t)})
	t.Cleanup(func() { _ = stalled.Close() })
	f.cache.rdb = stalled
	start := time.Now()
	if m := f.get(t); !reflect.DeepEqual(m, testMap) {
		t.Fatal(m)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Get took %v with a stalled Redis, want the 300 ms give-up", d)
	}
	f.wantLoads(t, 1)
}

func TestAccessRedisBackReloadsOnce(t *testing.T) {
	f := newFakeAccess(t, closedRedis())
	f.get(t)
	live := testenv.Redis(t)
	live.Del(t.Context(), realtime.KeyAccessVersion) // version null
	f.cache.rdb = live
	f.get(t)
	f.wantLoads(t, 2)
	f.get(t)
	f.wantLoads(t, 2)
}

func TestAccessInvalidateForcesReload(t *testing.T) {
	f := newFakeAccess(t, liveRedis(t, "1"))
	f.get(t)
	f.cache.Invalidate()
	f.get(t)
	f.wantLoads(t, 2)
}

func TestAccessDBFailKeepsOldCopy(t *testing.T) {
	f := newFakeAccess(t, liveRedis(t, "1"))
	f.get(t)
	f.rdb.Set(t.Context(), realtime.KeyAccessVersion, "2", 0)
	f.fail.Store(true)
	if m := f.get(t); !reflect.DeepEqual(m, testMap) {
		t.Fatal(m)
	}
}

func TestAccessDBFailWithoutCacheErrors(t *testing.T) {
	f := newFakeAccess(t, liveRedis(t, "1"))
	f.fail.Store(true)
	if _, err := f.cache.Get(t.Context()); err == nil || err.Error() != "db mati" {
		t.Fatalf("err = %v, want db mati", err)
	}
}

// Old g.__fmsAccessLoading: concurrent callers share one load.
func TestAccessConcurrentCallersShareOneLoad(t *testing.T) {
	f := newFakeAccess(t, liveRedis(t, "1"))
	release := make(chan struct{})
	inner := f.cache.load
	f.cache.load = func(ctx context.Context) (access.Map, []Role, error) {
		<-release
		return inner(ctx)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := f.cache.Get(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	f.wantLoads(t, 1)
}

// LoadRoles over the migration defaults (DB:repo/access.test.ts): keys in catalog order, unknown keys ignored, a deleted
// role is not in the map, an unknown home key becomes 'live'.
func TestLoadRoles(t *testing.T) {
	pool := migratetest.Migrated(t)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO test_role_access (role_id, access_key) VALUES ('safety', 'attendance_x')`,
		`UPDATE test_role SET home_key = 'nope' WHERE id = 'admin'`,
		`DELETE FROM test_role WHERE id = 'maintenance'`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	m, roles, err := LoadRoles(ctx, migratetest.Core(t, pool))
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 7 || roles[0] != (Role{ID: "dispatcher", Name: "Dispatcher", BaseRole: "dispatcher", IsBuiltin: true, Sort: 1}) {
		t.Errorf("roles = %+v", roles)
	}
	for role, w := range map[string]access.Entry{
		"developer": {FullAccess: true, HomeKey: "live", Keys: []string{}},
	} {
		if !reflect.DeepEqual(m[role], w) {
			t.Errorf("%s = %+v, want %+v", role, m[role], w)
		}
	}
	if len(m) != 7 || m["admin"].HomeKey != "live" || m["manager"].HomeKey != "overview" {
		t.Errorf("map = %+v", m)
	}
	// keys: the role's rows that are in the catalog, in catalog order
	for _, role := range []string{"safety", "dispatcher", "manager", "admin"} {
		if want := catalogKeysInDB(t, pool, role); !reflect.DeepEqual(m[role].Keys, want) || len(want) == 0 {
			t.Errorf("%s keys = %v, want %v", role, m[role].Keys, want)
		}
	}
	if slices.Contains(m["safety"].Keys, "attendance_x") {
		t.Error("unknown key kept")
	}
}

// catalogKeysInDB is the role's role_access rows that are in the catalog, in catalog order.
func catalogKeysInDB(t *testing.T, pool *pgxpool.Pool, role string) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT access_key FROM role_access WHERE role_id = $1`, role)
	if err != nil {
		t.Fatal(err)
	}
	inDB, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	want := []string{}
	for _, k := range access.Catalog {
		if slices.Contains(inDB, k) {
			want = append(want, k)
		}
	}
	return want
}

// stalledServer accepts connections and never replies: a Redis that hangs, without touching a shared server.
func stalledServer(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}
