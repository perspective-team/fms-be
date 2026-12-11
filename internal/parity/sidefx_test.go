package parity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/realtime"
)

// Slot environment: A is the slot of the task (TEST_DATABASE_URL, TEST_REDIS_URL). The tests compare A against a
// second side B (TEST_DATABASE_URL_B, TEST_REDIS_URL_B) and skip with a message when B is not set.
func slotEnv(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Skipf("%s is not set: the side effect tests need a slot A and a slot B (see CLAUDE.md, Tests: test slots)", name)
	}
	return v
}

func randName(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "parity_probe_" + hex.EncodeToString(b)
}

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func exec(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func okServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":{}}`)) }))
}

func TestSetupSQLRunsOnBothDBs(t *testing.T) {
	urlA, urlB := slotEnv(t, "TEST_DATABASE_URL"), slotEnv(t, "TEST_DATABASE_URL_B")
	table := randName(t)
	var conns []*pgx.Conn
	for _, u := range []string{urlA, urlB} {
		c := connect(t, u)
		exec(t, c, "CREATE TABLE "+table+" (id serial PRIMARY KEY, name text NOT NULL)")
		t.Cleanup(func() { _, _ = c.Exec(context.Background(), "DROP TABLE IF EXISTS "+table) })
		conns = append(conns, c)
	}
	fxA, err := OpenEffects(t.Context(), urlA, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fxA.Close(context.Background()) }()
	fxB, err := OpenEffects(t.Context(), urlB, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fxB.Close(context.Background()) }()
	srv := okServer()
	defer srv.Close()
	oldT, newT := NewTarget(srv.URL, Roles{}).WithEffects(fxA), NewTarget(srv.URL, Roles{}).WithEffects(fxB)

	c := Case{
		Name: "s", Role: RoleNone, Method: "GET", Path: "/api/x", ExpectStatus: 200, Tables: []string{table},
		// two statements in one string: the simple protocol runs both
		SetupSQL: []string{"INSERT INTO " + table + "(name) VALUES ('a'); INSERT INTO " + table + "(name) VALUES ('b')"},
	}
	r := Check(t.Context(), c, oldT, newT, nil)
	if r.Err != nil || len(r.Diffs) != 0 {
		t.Fatalf("got %+v %v", r.Diffs, r.Err)
	}
	for i, conn := range conns {
		var n int
		if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 2 {
			t.Fatalf("db %d: setup_sql must run once on each database, rows %d err %v", i, n, err)
		}
	}
	// A broken statement names itself and stops the case.
	c.SetupSQL = []string{"SELECT 1", "INSERT INTO no_such_table VALUES (1)"}
	if r := Check(t.Context(), c, oldT, newT, nil); r.Err == nil || !strings.Contains(r.Err.Error(), "setup_sql 2") {
		t.Fatalf("got %v", r.Err)
	}
}

func TestTableDiffIgnoresListedColumns(t *testing.T) {
	urlA, urlB := slotEnv(t, "TEST_DATABASE_URL"), slotEnv(t, "TEST_DATABASE_URL_B")
	table := randName(t)
	for i, u := range []string{urlA, urlB} {
		c := connect(t, u)
		exec(t, c, "CREATE TABLE "+table+" (id integer PRIMARY KEY, name text, amount numeric, stamp timestamptz)")
		t.Cleanup(func() { _, _ = c.Exec(context.Background(), "DROP TABLE IF EXISTS "+table) })
		// same rows, inserted in another order, with a different stamp and the same number written differently
		stamp, amount := "2026-01-01T00:00:00Z", "12.5"
		if i == 1 {
			stamp, amount = "2026-01-02T00:00:00Z", "12.50"
		}
		ids := []int{1, 2}
		if i == 1 {
			ids = []int{2, 1}
		}
		for _, id := range ids {
			exec(t, c, "INSERT INTO "+table+" VALUES ($1, $2, $3, $4)", id, "n", amount, stamp)
		}
	}
	diff := func(tables Tables) []Diff {
		a, err := OpenEffects(t.Context(), urlA, "", tables)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a.Close(context.Background()) }()
		b, err := OpenEffects(t.Context(), urlB, "", tables)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = b.Close(context.Background()) }()
		ca, err := a.Collect(t.Context(), Mark{}, Case{Tables: []string{table}})
		if err != nil {
			t.Fatal(err)
		}
		cb, err := b.Collect(t.Context(), Mark{}, Case{Tables: []string{table}})
		if err != nil {
			t.Fatal(err)
		}
		return CompareEffects(ca, cb, nil)
	}
	d := diff(nil)
	if len(d) != 2 || d[0].Path != "table:"+table+" $[0].stamp" {
		t.Fatalf("without an ignore list only the stamps differ (rows are ordered by key, 12.5 equals 12.50): %+v", d)
	}
	if d := diff(Tables{table: {{Column: "stamp", Reason: "now()"}}}); len(d) != 0 {
		t.Fatalf("a listed column must be left out: %+v", d)
	}
	// An unknown table is an error naming it, not an empty compare.
	a, err := OpenEffects(t.Context(), urlA, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close(context.Background()) }()
	if _, err := a.Collect(t.Context(), Mark{}, Case{Tables: []string{"no_such_table"}}); err == nil || !strings.Contains(err.Error(), "no_such_table") {
		t.Fatalf("got %v", err)
	}
}

// actingBackend does what a backend does for the case: one evt:ops entry, one message per captured channel and a
// key. n is the number inside the ui:events message, so a test can make the two sides differ.
func actingBackend(rdb *redis.Client, n string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		rdb.XAdd(ctx, &redis.XAddArgs{Stream: "evt:ops", Values: map[string]any{"d": `{"type":"order_ack","unitId":"DT-101"}`}})
		rdb.Publish(ctx, "ui:events", `{"type":"alert","n":`+n+`}`)
		rdb.Publish(ctx, "ui:unit:DT-101", `{"type":"message"}`)
		rdb.Publish(ctx, "cmd:sim", `{"cmd":"speed"}`)
		rdb.Set(ctx, "parity:t:out", `{"v":1}`, 0)
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
}

// redisSide is a slot Redis for a test: cleaned before and after, with the listener of the harness open.
func redisSide(t *testing.T, url string) (*redis.Client, *Effects) {
	t.Helper()
	opt, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(opt)
	clean := func() { rdb.Del(context.Background(), "evt:ops", "mapconv:jobs", "parity:t:out", "parity:t:setup") }
	clean()
	fx, err := OpenEffects(t.Context(), "", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fx.Close(context.Background()); clean(); _ = rdb.Close() })
	return rdb, fx
}

func TestRedisCaptureOpsAndPubSub(t *testing.T) {
	rdbA, fxA := redisSide(t, slotEnv(t, "TEST_REDIS_URL"))
	rdbB, fxB := redisSide(t, slotEnv(t, "TEST_REDIS_URL_B"))
	// an entry from before the case must not show up in it
	rdbA.XAdd(t.Context(), &redis.XAddArgs{Stream: "evt:ops", Values: map[string]any{"d": `{"type":"old"}`}})

	srvA, srvB := actingBackend(rdbA, "1"), actingBackend(rdbB, "1")
	defer srvA.Close()
	defer srvB.Close()
	c := Case{
		Name: "r", Role: RoleNone, Method: "GET", Path: "/api/act", ExpectStatus: 200,
		RedisSetup: [][]string{{"SET", "parity:t:setup", "from-setup"}}, RedisKeys: []string{"parity:t:*"},
	}
	oldT, newT := NewTarget(srvA.URL, Roles{}).WithEffects(fxA), NewTarget(srvB.URL, Roles{}).WithEffects(fxB)
	o, err := oldT.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Effects.Streams["evt:ops"]) != 1 || len(o.Effects.Streams) != 1 || len(o.Effects.Pub["ui:events"]) != 1 || len(o.Effects.Pub["ui:unit:DT-101"]) != 1 || len(o.Effects.Pub["cmd:sim"]) != 1 {
		t.Fatalf("want one evt:ops entry (the one before the case is excluded) and one message per channel, got %+v", o.Effects)
	}
	if o.Effects.Keys["parity:t:setup"] != "from-setup" || len(o.Effects.Keys) != 2 {
		t.Fatalf("redis_setup must run and redis_keys must capture both keys: %+v", o.Effects.Keys)
	}
	if r := Check(t.Context(), c, oldT, newT, nil); r.Err != nil || len(r.Diffs) != 0 {
		t.Fatalf("two sides that did the same: %+v %v", r.Diffs, r.Err)
	}

	// the other side publishes another payload on ui:events
	srvB2 := actingBackend(rdbB, "2")
	defer srvB2.Close()
	newT2 := NewTarget(srvB2.URL, Roles{}).WithEffects(fxB)
	r := Check(t.Context(), c, oldT, newT2, nil)
	if r.Err != nil || len(r.Diffs) != 1 || r.Diffs[0].Path != "redis:pubsub ui:events $[0].n" {
		t.Fatalf("want one diff on ui:events, got %+v %v", r.Diffs, r.Err)
	}
	checkChannelAllow(t, c, oldT, newT2)
}

func TestCaptureCmdWorker(t *testing.T) {
	rdbA, fxA := redisSide(t, slotEnv(t, "TEST_REDIS_URL"))
	rdbB, fxB := redisSide(t, slotEnv(t, "TEST_REDIS_URL_B"))
	// the harness is the one receiver of cmd:worker on each side (D-P5-6): the publisher sees a count of 1
	for _, rdb := range []*redis.Client{rdbA, rdbB} {
		if n, err := rdb.Publish(t.Context(), "cmd:worker", `{"probe":1}`).Result(); err != nil || n != 1 {
			t.Fatalf("receivers of cmd:worker: %d %v", n, err)
		}
	}
	worker := func(rdb *redis.Client, job string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rdb.Publish(r.Context(), "cmd:worker", `{"cmd":"site-profile","job":`+job+`}`)
			_, _ = w.Write([]byte(`{"data":{}}`))
		}))
	}
	srvA, srvB := worker(rdbA, "1"), worker(rdbB, "1")
	defer srvA.Close()
	defer srvB.Close()
	c := Case{Name: "w", Role: RoleNone, Method: "POST", Path: "/api/settings/site-profile", ExpectStatus: 200}
	oldT, newT := NewTarget(srvA.URL, Roles{}).WithEffects(fxA), NewTarget(srvB.URL, Roles{}).WithEffects(fxB)
	o, err := oldT.Execute(t.Context(), c)
	if err != nil || len(o.Effects.Pub["cmd:worker"]) != 1 {
		t.Fatalf("one cmd:worker message in the case (the probe before it is excluded): %+v %v", o.Effects, err)
	}
	if r := Check(t.Context(), c, oldT, newT, nil); r.Err != nil || len(r.Diffs) != 0 {
		t.Fatalf("same cmd:worker on both sides: %+v %v", r.Diffs, r.Err)
	}
	srvB2 := worker(rdbB, "2")
	defer srvB2.Close()
	r := Check(t.Context(), c, oldT, NewTarget(srvB2.URL, Roles{}).WithEffects(fxB), nil)
	if r.Err != nil || len(r.Diffs) != 1 || r.Diffs[0].Path != "redis:pubsub cmd:worker $[0].job" {
		t.Fatalf("a different cmd:worker payload must differ: %+v %v", r.Diffs, r.Err)
	}
}

// TestCaptureMapconvJobs: an upload complete XADDs {"basemapId": ...} to mapconv:jobs; the entries of the case are
// captured per side and compared, an entry from before the case is not, and an allow entry for the stream applies.
func TestCaptureMapconvJobs(t *testing.T) {
	rdbA, fxA := redisSide(t, slotEnv(t, "TEST_REDIS_URL"))
	rdbB, fxB := redisSide(t, slotEnv(t, "TEST_REDIS_URL_B"))
	rdbA.XAdd(t.Context(), &redis.XAddArgs{Stream: realtime.StreamMapconvJobs, Values: map[string]any{"d": `{"basemapId":"BM-0000"}`}})
	complete := func(rdb *redis.Client, id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rdb.XAdd(r.Context(), &redis.XAddArgs{Stream: realtime.StreamMapconvJobs, MaxLen: 1000, Approx: true, Values: map[string]any{"d": `{"basemapId":"` + id + `"}`}})
			_, _ = w.Write([]byte(`{"data":{"id":"` + id + `","status":"queued"}}`))
		}))
	}
	srvA, srvB := complete(rdbA, "BM-0001"), complete(rdbB, "BM-0001")
	defer srvA.Close()
	defer srvB.Close()
	c := Case{Name: "mc", Role: RoleNone, Method: "POST", Path: "/api/site/basemaps/BM-0001/complete", ExpectStatus: 200}
	oldT, newT := NewTarget(srvA.URL, Roles{}).WithEffects(fxA), NewTarget(srvB.URL, Roles{}).WithEffects(fxB)
	o, err := oldT.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if got := o.Effects.Streams[realtime.StreamMapconvJobs]; len(got) != 1 || show(got[0]) != `{"basemapId":"BM-0001"}` {
		t.Fatalf("want the one job of the case (BM-0000 from before is excluded), got %+v", o.Effects.Streams)
	}
	if r := Check(t.Context(), c, oldT, newT, nil); r.Err != nil || len(r.Diffs) != 0 {
		t.Fatalf("same job on both sides: %+v %v", r.Diffs, r.Err)
	}
	srvB2 := complete(rdbB, "BM-0002")
	defer srvB2.Close()
	newT2 := NewTarget(srvB2.URL, Roles{}).WithEffects(fxB)
	r := Check(t.Context(), c, oldT, newT2, nil)
	var paths []string
	for _, d := range r.Diffs {
		paths = append(paths, d.Path)
	}
	if r.Err != nil || !slices.Contains(paths, "redis:mapconv:jobs $[0].basemapId") {
		t.Fatalf("a different job must differ on the stream: %+v %v", r.Diffs, r.Err)
	}
	allow := AllowList{
		{CaseGlob: "mc", JSONPath: "$[0].basemapId", Rule: RuleIgnoreValue, Reason: "r", Source: SourceRedis, Channel: realtime.StreamMapconvJobs},
		{CaseGlob: "mc", JSONPath: "$.data.id", Rule: RuleIgnoreValue, Reason: "r"},
	}
	if r := Check(t.Context(), c, oldT, newT2, allow); r.Err != nil || len(r.Diffs) != 0 {
		t.Fatalf("allowed on the stream and the body: %+v %v", r.Diffs, r.Err)
	}
	// a job that lands between two cases is reported as late, named after the stream
	rdbA.XAdd(t.Context(), &redis.XAddArgs{Stream: realtime.StreamMapconvJobs, Values: map[string]any{"d": `{"basemapId":"BM-0009"}`}})
	fin, err := FinalCheck(t.Context(), oldT, newT2)
	if err != nil || fin == nil || len(fin.Diffs) != 1 || fin.Diffs[0].Path != "late old redis:mapconv:jobs" {
		t.Fatalf("late job: %+v %v", fin, err)
	}
}

// checkChannelAllow: an allow rule for ui:events clears the n diff, one for another channel does not.
func checkChannelAllow(t *testing.T, c Case, oldT, newT *Target) {
	t.Helper()
	allow := AllowList{{CaseGlob: "r", JSONPath: "$[0].n", Rule: RuleIgnoreValue, Reason: "r", Source: SourceRedis, Channel: "ui:events"}}
	if r := Check(t.Context(), c, oldT, newT, allow); len(r.Diffs) != 0 {
		t.Fatalf("allowed: %+v", r.Diffs)
	}
	allow[0].Channel = "cmd:sim"
	if r := Check(t.Context(), c, oldT, newT, allow); len(r.Diffs) == 0 {
		t.Fatal("an allow entry for cmd:sim must not clear a ui:events diff")
	}
}

func TestLateEffectsAreReported(t *testing.T) {
	rdbA, fxA := redisSide(t, slotEnv(t, "TEST_REDIS_URL"))
	rdbB, fxB := redisSide(t, slotEnv(t, "TEST_REDIS_URL_B"))
	srvA, srvB := actingBackend(rdbA, "1"), actingBackend(rdbB, "1")
	defer srvA.Close()
	defer srvB.Close()
	c := Case{Name: "first", Role: RoleNone, Method: "GET", Path: "/api/act", ExpectStatus: 200}
	oldT, newT := NewTarget(srvA.URL, Roles{}).WithEffects(fxA), NewTarget(srvB.URL, Roles{}).WithEffects(fxB)

	if r := Check(t.Context(), c, oldT, newT, nil); len(r.Diffs) != 0 {
		t.Fatalf("a clean first case: %+v", r.Diffs)
	}
	if r, err := FinalCheck(t.Context(), oldT, newT); err != nil || r != nil {
		t.Fatalf("nothing arrived after the case: %+v %v", r, err)
	}

	// something reaches the old side after case "first" ended and before the next case starts
	c.Name = "second"
	if r := Check(t.Context(), c, oldT, newT, nil); len(r.Diffs) != 0 {
		t.Fatalf("second case: %+v", r.Diffs)
	}
	rdbA.XAdd(t.Context(), &redis.XAddArgs{Stream: "evt:ops", Values: map[string]any{"d": `{"type":"late"}`}})
	rdbA.Publish(t.Context(), "ui:events", `{"type":"late"}`)
	c.Name = "third"
	r := Check(t.Context(), c, oldT, newT, nil)
	if len(r.Diffs) != 2 {
		t.Fatalf("want one diff for evt:ops and one for ui:events, got %+v", r.Diffs)
	}
	for _, d := range r.Diffs {
		if !strings.HasPrefix(d.Path, "late old redis:") || !strings.Contains(d.Reason, "arrived after case second finished") {
			t.Fatalf("diff names the side and the case it came after: %+v", d)
		}
	}

	// ... and after the last case: the final check reports it once
	rdbB.Publish(t.Context(), "cmd:sim", `{"cmd":"late"}`)
	checkFinalLate(t, oldT, newT)
}

func checkFinalLate(t *testing.T, oldT, newT *Target) {
	t.Helper()
	fin, err := FinalCheck(t.Context(), oldT, newT)
	if err != nil || fin == nil || fin.Case != FinalCase || len(fin.Diffs) != 1 || fin.Diffs[0].Path != "late new redis:pubsub cmd:sim" {
		t.Fatalf("got %+v %v", fin, err)
	}
	if fin, err := FinalCheck(t.Context(), oldT, newT); err != nil || fin != nil {
		t.Fatalf("a reported point is forgotten: %+v %v", fin, err)
	}
}
