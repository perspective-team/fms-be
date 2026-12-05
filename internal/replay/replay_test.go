package replay

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestShiftDays(t *testing.T) {
	first := "2026-11-04T22:01:00.000Z"
	cases := []struct {
		name, anchor string
		want         int
	}{
		{"anchor before first clock", "2026-11-01T22:01:00Z", 0},
		{"anchor 1 h before first clock", "2026-11-04T21:01:00Z", 1},
		{"anchor equal to first clock", first, 1},
		{"anchor after first clock, part day", "2026-12-02T18:28:06Z", 29},
		{"anchor after first clock, whole days", "2026-11-06T22:01:00Z", 3},
	}
	for _, c := range cases {
		if got := ShiftDays(mustTime(t, c.anchor), mustTime(t, first)); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestShiftValues(t *testing.T) {
	in := `{"type":"x","ts":"2026-11-04T22:00:01.000Z","day":"2026-11-30","off":"2026-11-05T06:00:01+08:00",` +
		`"n":20261105,"f":1.50,"id":"DT-101","bad":"2026-13-45","nested":{"a":["2026-11-30T23:59:59.5Z",null,true]},` +
		`"2026-11-05":"key stays","esc":"2026-11-05\n","note":"at 2026-11-05"}`
	want := `{"type":"x","ts":"2026-11-06T22:00:01.000Z","day":"2026-12-02","off":"2026-11-07T06:00:01+08:00",` +
		`"n":20261105,"f":1.50,"id":"DT-101","bad":"2026-13-45","nested":{"a":["2026-12-02T23:59:59.5Z",null,true]},` +
		`"2026-11-05":"key stays","esc":"2026-11-05\n","note":"at 2026-11-05"}`
	if got := ShiftJSON(in, 2); got != want {
		t.Errorf("ShiftJSON:\n got %s\nwant %s", got, want)
	}
	if got := ShiftJSON(in, 0); got != in {
		t.Errorf("ShiftJSON with 0 days changed the text: %s", got)
	}
	c := Clock{SimTime: "2026-11-04T22:01:00.000Z", Speed: "1", Weather: "cerah"}
	if got := c.Shift(29).SimTime; got != "2026-12-03T22:01:00.000Z" {
		t.Errorf("clock shift: got %s", got)
	}
}

const recordingText = `{"k":"meta","v":1,"profile":"bka","date":"2026-11-05","shift":"DS","hours":null}
{"k":"ops","d":"{\"type\":\"o1\"}"}
{"k":"tlm","d":"{\"n\":1}"}
{"k":"tlm","d":"{\"n\":2}"}
{"k":"clock","simTime":"2026-11-04T22:01:00.000Z","speed":1,"paused":false,"weather":"cerah"}
{"k":"tlm","d":"{\"n\":3}"}
{"k":"tlm","d":"{\"n\":4}"}
{"k":"clock","simTime":"2026-11-04T22:02:00.000Z","speed":1,"paused":false,"weather":"hujan"}
{"k":"clock","simTime":"2026-11-04T22:03:00.000Z","speed":1,"paused":true,"weather":"hujan"}
{"k":"tlm","d":"{\"n\":5}"}
{"k":"clock","simTime":"2026-11-04T22:04:00.000Z","speed":1,"paused":false,"weather":"cerah"}
`

func readChunks(t *testing.T, until time.Time, size int) []Chunk {
	t.Helper()
	r, err := NewReader(strings.NewReader(recordingText))
	if err != nil {
		t.Fatal(err)
	}
	if r.Meta().Profile != "bka" {
		t.Fatalf("meta profile %q", r.Meta().Profile)
	}
	r.Until = until
	var out []Chunk
	for {
		tick, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, Chunks(tick, size)...)
	}
}

func TestChunking(t *testing.T) {
	chunks := readChunks(t, time.Time{}, 2)
	type shape struct {
		data  []string
		clock string
	}
	var got []shape
	for _, c := range chunks {
		s := shape{clock: c.Clock.SimTime}
		for _, e := range c.Entries {
			s.data = append(s.data, e.Kind+":"+e.Data)
		}
		got = append(got, s)
	}
	want := []shape{
		{[]string{`ops:{"type":"o1"}`, `tlm:{"n":1}`}, "2026-11-04T22:01:00.000Z"},
		{[]string{`tlm:{"n":2}`}, "2026-11-04T22:01:00.000Z"}, // never runs past the clock line
		{[]string{`tlm:{"n":3}`, `tlm:{"n":4}`}, "2026-11-04T22:02:00.000Z"},
		{nil, "2026-11-04T22:03:00.000Z"}, // a tick without entries still moves the clock
		{[]string{`tlm:{"n":5}`}, "2026-11-04T22:04:00.000Z"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d chunks %+v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if !slices.Equal(got[i].data, want[i].data) || got[i].clock != want[i].clock {
			t.Errorf("chunk %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	if f := chunks[3].Clock.Fields(); f["paused"] != "1" || f["speed"] != "1" || f["weather"] != "hujan" {
		t.Errorf("clock fields %v", f)
	}

	until := readChunks(t, mustTime(t, "2026-11-04T22:02:00Z"), 500)
	if len(until) != 2 || until[1].Clock.SimTime != "2026-11-04T22:02:00.000Z" {
		t.Errorf("--until: got %+v", until)
	}
}

func TestRecordingWithoutClockAtEnd(t *testing.T) {
	r, err := NewReader(strings.NewReader(`{"k":"meta","v":1,"profile":"bka"}` + "\n" + `{"k":"tlm","d":"{}"}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Next(); err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("want an error for entries after the last clock line, got %v", err)
	}
}

func TestDiffEvents(t *testing.T) {
	ev := func(p string) []Event { return []Event{{Seq: 0, Channel: "ui:events", Payload: p}} }
	allow := &AllowList{Events: []AllowEvent{{Type: "kpi", Path: "data.at", Reason: "test"}}}
	cases := []struct {
		name, old, new string
		allow          *AllowList
		ok             bool
	}{
		{"byte equal", `{"type":"kpi","data":{"a":1}}`, `{"type":"kpi","data":{"a":1}}`, &AllowList{}, true},
		{"key order without allow", `{"type":"x","data":{"a":1,"b":2}}`, `{"type":"x","data":{"b":2,"a":1}}`, &AllowList{}, false},
		{"key order with allow", `{"type":"kpi","data":{"at":1,"a":1,"b":2}}`, `{"type":"kpi","data":{"at":2,"b":2,"a":1}}`, allow, false},
		{"allowed path differs", `{"type":"kpi","data":{"at":"t1","v":[1,2]}}`, `{"type":"kpi","data":{"at":"t2","v":[1,2]}}`, allow, true},
		{"allowed path, other field differs", `{"type":"kpi","data":{"at":"t1","v":1}}`, `{"type":"kpi","data":{"at":"t2","v":2}}`, allow, false},
		{"number text 1.0 vs 1", `{"type":"kpi","data":{"at":"t1","v":1.0}}`, `{"type":"kpi","data":{"at":"t2","v":1}}`, allow, false},
		{"string vs number", `{"type":"kpi","data":{"at":"t1","v":"1"}}`, `{"type":"kpi","data":{"at":"t1","v":1}}`, allow, false},
		{"allow for another type", `{"type":"units","data":{"at":"t1"}}`, `{"type":"units","data":{"at":"t2"}}`, allow, false},
	}
	for _, c := range cases {
		d := NewDiffer(c.allow)
		d.Events(ev(c.old), ev(c.new))
		if got := len(d.Diffs) == 0; got != c.ok {
			t.Errorf("%s: ok=%v, want %v (diffs %v)", c.name, got, c.ok, d.Diffs)
		}
	}

	d := NewDiffer(&AllowList{})
	d.Events(ev(`{"type":"a"}`), append(ev(`{"type":"a"}`), Event{Seq: 1, Channel: "ui:events", Payload: `{"type":"b"}`}))
	if len(d.Diffs) != 1 {
		t.Errorf("extra event: diffs %v", d.Diffs)
	}
	d = NewDiffer(&AllowList{})
	d.Events(ev(`{"type":"a"}`), []Event{{Channel: "ui:unit:DT-101", Payload: `{"type":"a"}`}})
	if len(d.Diffs) != 1 {
		t.Errorf("channel differs: diffs %v", d.Diffs)
	}
}

func TestDiffTables(t *testing.T) {
	head := "id\tunit_id\tcreated_at\n"
	old := head + "1\tDT-101\t2026-12-03 10:00:00+00\n2\tDT-102\t\\N\n"
	allow := &AllowList{Tables: []AllowTable{{Table: "alert", Column: "created_at", Reason: "test"}}}
	cases := []struct {
		name, new string
		ok        bool
	}{
		{"equal", old, true},
		{"allowed column differs", head + "1\tDT-101\t2026-12-03 10:00:09+00\n2\tDT-102\t\\N\n", true},
		{"other column differs", head + "1\tDT-101\t2026-12-03 10:00:00+00\n2\tDT-103\t\\N\n", false},
		{"id differs", head + "1\tDT-101\t2026-12-03 10:00:00+00\n3\tDT-102\t\\N\n", false},
		{"row missing", head + "1\tDT-101\t2026-12-03 10:00:00+00\n", false},
		{"column list differs", "id\tunit_id\n1\tDT-101\n2\tDT-102\n", false},
	}
	for _, c := range cases {
		d := NewDiffer(allow)
		d.Table("alert", []byte(old), []byte(c.new))
		if got := len(d.Diffs) == 0; got != c.ok {
			t.Errorf("%s: ok=%v, want %v (diffs %v)", c.name, got, c.ok, d.Diffs)
		}
	}
	d := NewDiffer(allow)
	d.Table("cycle", []byte(old), []byte(head+"1\tDT-101\t2026-12-03 10:00:09+00\n2\tDT-102\t\\N\n"))
	if len(d.Diffs) != 1 {
		t.Errorf("allow entry of another table used: %v", d.Diffs)
	}
}

func TestDiffRedis(t *testing.T) {
	allow := &AllowList{Redis: []AllowRedis{{Key: "live:unit:*", Path: "ts", Reason: "test"}}}
	d := NewDiffer(allow)
	d.Redis(
		[]KV{{"live:unit:DT-1", `{"id":"DT-1","ts":1}`}, {"worker:state", `{"now":5,"units":[{"id":"a"}]}`}},
		[]KV{{"live:unit:DT-1", `{"id":"DT-1","ts":2}`}, {"worker:state", `{"units":[{"id":"a","x":null}],"now":5,"gone":null}`}},
	)
	if len(d.Diffs) != 0 {
		t.Errorf("want no diffs, got %v", d.Diffs)
	}
	d = NewDiffer(&AllowList{})
	d.Redis([]KV{{"worker:state", `{"now":5}`}, {"live:snapshot", "[]"}}, []KV{{"worker:state", `{"now":5.0}`}})
	if len(d.Diffs) != 2 {
		t.Errorf("want 2 diffs (number text, missing key), got %v", d.Diffs)
	}
}

func TestCheckRun(t *testing.T) {
	const pg = "postgres://fms:pw@127.0.0.1:5442/postgres?sslmode=disable"
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	none := env(nil)
	cases := []struct {
		name, side, pg, redis string
		chunk                 int
		getenv                func(string) string
		ok                    bool
	}{
		{"old defaults", "old", pg, "redis://127.0.0.1:6391/0", 500, none, true},
		{"new defaults", "new", pg, "redis://localhost:6392/0", 999, none, true},
		{"new on the old port", "new", pg, "redis://127.0.0.1:6391/0", 500, none, false},
		{"dev redis 6390", "old", pg, "redis://127.0.0.1:6390/0", 500, none, false},
		{"demo redis 6380", "old", pg, "redis://127.0.0.1:6380/0", 500, env(map[string]string{"REPLAY_OLD_REDIS_PORT": "6380"}), false},
		{"port from env", "old", pg, "redis://127.0.0.1:7001/0", 500, env(map[string]string{"REPLAY_OLD_REDIS_PORT": "7001"}), true},
		{"remote redis", "old", pg, "redis://10.0.0.5:6391/0", 500, none, false},
		{"remote postgres", "old", "postgres://fms:pw@db.example.com:5442/postgres", "redis://127.0.0.1:6391/0", 500, none, false},
		{"postgres host param", "old", pg + "&host=10.0.0.5", "redis://127.0.0.1:6391/0", 500, none, false},
		{"demo postgres 5433", "old", "postgres://fms:pw@127.0.0.1:5433/postgres", "redis://127.0.0.1:6391/0", 500, none, false},
		{"ipv6 loopback", "old", "postgres://fms:pw@[::1]:5442/postgres", "redis://[::1]:6391/0", 500, none, true},
		{"chunk 1000 leaves live mode", "old", pg, "redis://127.0.0.1:6391/0", 1000, none, false},
		{"chunk 0", "old", pg, "redis://127.0.0.1:6391/0", 0, none, false},
		{"unknown side", "mid", pg, "redis://127.0.0.1:6391/0", 500, none, false},
	}
	for _, c := range cases {
		if err := CheckRun(c.side, c.pg, c.redis, c.chunk, c.getenv); (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestReadGroupCalls(t *testing.T) {
	info := "# Commandstats\r\ncmdstat_xadd:calls=9,usec=1\r\ncmdstat_xreadgroup:calls=42,usec=7,rejected_calls=0\r\n"
	if n, err := xreadgroupCalls(info); err != nil || n != 42 {
		t.Errorf("got %d %v", n, err)
	}
	if n, err := xreadgroupCalls("# Commandstats\r\n"); err != nil || n != 0 {
		t.Errorf("no xreadgroup yet: got %d %v", n, err)
	}
}

// A Redis/Postgres read error must not pass for a dead worker: it names the wait and the worker's state.
func TestPollUntilNamesConnError(t *testing.T) {
	for _, tc := range []struct {
		alive error
		want  string
	}{
		{nil, "worker tidak diam: unexpected EOF (worker: masih jalan)"},
		{errors.New("worker berhenti: exit status 137"), "worker tidak diam: unexpected EOF (worker: worker berhenti: exit status 137)"},
	} {
		err := pollUntil(t.Context(), func() error { return tc.alive }, "worker tidak diam",
			func() (bool, error) { return false, io.ErrUnexpectedEOF })
		if !errors.Is(err, io.ErrUnexpectedEOF) || err.Error() != tc.want {
			t.Errorf("got %v, want %q", err, tc.want)
		}
	}
}

func TestAllowPaths(t *testing.T) {
	if matchPath("*", "") {
		t.Error("* must not match the root")
	}
	if !matchPath("data.*", "data.a") || matchPath("data.*", "data") {
		t.Error("data.* matching")
	}
	for _, bad := range []string{"data..at", ".at", "data.", ""} {
		if _, err := ParseAllow([]byte("events:\n  - {type: kpi, path: '" + bad + "', reason: r}\n")); err == nil {
			t.Errorf("path %q must be refused", bad)
		}
	}
	// a worker:state allow entry is used only when its path really differed
	d := NewDiffer(&AllowList{Redis: []AllowRedis{{"worker:state", "now", "r"}, {"worker:state", "at", "r"}}})
	d.Redis([]KV{{"worker:state", `{"now":1,"at":2}`}}, []KV{{"worker:state", `{"now":5,"at":2,"x":null}`}})
	if len(d.Diffs) != 0 || len(d.Unmatched()) != 1 || !strings.Contains(d.Unmatched()[0], " at") {
		t.Errorf("diffs %v unmatched %v", d.Diffs, d.Unmatched())
	}
}

func TestAllowUnmatchedWarns(t *testing.T) {
	allow, err := ParseAllow([]byte(`
tables:
  - {table: alert, column: created_at, reason: set by now()}
  - {table: audit_log, column: ts, reason: set by now()}
events:
  - {type: kpi, path: data.at, reason: wall clock}
redis: []
`))
	if err != nil {
		t.Fatal(err)
	}
	d := NewDiffer(allow)
	d.Table("alert", []byte("id\tcreated_at\n1\ta\n"), []byte("id\tcreated_at\n1\tb\n"))
	warn := d.Unmatched()
	if len(warn) != 2 || !strings.Contains(warn[0], "audit_log") || !strings.Contains(warn[1], "kpi") {
		t.Errorf("unmatched: %v", warn)
	}
	if _, err := ParseAllow([]byte("tables:\n  - {table: alert, column: created_at}\n")); err == nil {
		t.Error("an entry without reason must be refused")
	}
	if _, err := ParseAllow([]byte("tabels: []\n")); err == nil {
		t.Error("an unknown field must be refused")
	}
}
