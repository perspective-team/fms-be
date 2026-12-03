package interp

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Replays the recordings of tools/replay (format: testdata/replay/README.md) through the Go
// interpreter and compares every sample with the TS output, then the check.ts aggregates.

const (
	replayDir = "../../testdata/replay"
	// raceSampleLimit: under -race (make check) the replay is about 4x slower and the full BKA shift
	// plus WBN would pass the 10 min go test timeout, so only the first ~2 h of BKA are compared.
	raceSampleLimit = 150_000
)

// raceBuild reports a test binary built with -race.
func raceBuild() bool {
	bi, ok := debug.ReadBuildInfo()
	return ok && slices.ContainsFunc(bi.Settings, func(s debug.BuildSetting) bool {
		return s.Key == "-race" && s.Value == "true"
	})
}

func TestReplayBka(t *testing.T) {
	limit := 0
	if raceBuild() {
		limit = raceSampleLimit
	}
	replayDiff(t, "bka-2026-11-05-DS", limit)
}

func TestReplayWbn(t *testing.T) {
	if testing.Short() || raceBuild() {
		t.Skip("long replay, skipped with -short and -race (run go test ./internal/interp/ without them)")
	}
	replayDiff(t, "wbn-2026-11-05-DS-2h", 0)
}

func TestSimCheck(t *testing.T) {
	if raceBuild() {
		t.Skip("needs a full replay, skipped with -race (run go test ./internal/interp/ without it)")
	}
	names := []string{"bka-2026-11-05-DS"}
	if !testing.Short() {
		names = append(names, "wbn-2026-11-05-DS-2h")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			res := replay(t, name, 0)
			got := res.check
			reportDiffs(t, "check", diffJSON(t, res.wantCheck, got))
			for _, f := range got.Fleets {
				t.Logf("%-6s rit %4d  payload %9.1f  CT %5.1f min  queue %4.1f min  load %4.1f min  trucks %d",
					f.ID, f.Rit, f.Payload, f.MedianTotalS/60, f.MedianQueueS/60, f.MedianLoadS/60, len(f.Trucks))
			}
			t.Logf("samples %d, overspeed %d, idle %d, suspect %v, restricted %v, ops %v",
				got.Samples, got.Overspeed, got.Idle, got.Suspect, got.Restricted, got.Ops)
		})
	}
}

func replayDiff(t *testing.T, name string, limit int) {
	res := replay(t, name, limit)
	if res.samples == 0 {
		t.Fatal("no samples")
	}
	t.Logf("%s: %d samples, %d not byte-equal, %d diffs", name, res.samples, res.slow, len(res.diffs))
	reportDiffs(t, "", res.diffs)
}

// world is line 1 of the interp file.
type world struct {
	Geofences  []gfJSON        `json:"geofences"`
	Roads      []RoadInput     `json:"roads"`
	DumpPoints []LoaderPos     `json:"dumpPoints"`
	Signs      []geo.SpeedSign `json:"signs"`
	Rules      Rules           `json:"rules"`
	IsPaired   bool            `json:"isPaired"`
}

type tlmJSON struct {
	UnitID     string   `json:"unitId"`
	TS         string   `json:"ts"`
	Lat        float64  `json:"lat"`
	Lon        float64  `json:"lon"`
	SpeedKmh   float64  `json:"speedKmh"`
	HeadingDeg float64  `json:"headingDeg"`
	Ignition   bool     `json:"ignition"`
	FuelInLph  *float64 `json:"fuelInLph"`
	FuelOutLph *float64 `json:"fuelOutLph"`
	FuelTotalL *float64 `json:"fuelTotalL"`
	Payload    *float64 `json:"payload"`
}

// checkFleet and check are the `check` trailer of the interp file.
type checkFleet struct {
	ID           string   `json:"id"`
	Rit          int      `json:"rit"`
	Payload      float64  `json:"payload"`
	MedianTotalS float64  `json:"medianTotalS"`
	MedianQueueS float64  `json:"medianQueueS"`
	MedianLoadS  float64  `json:"medianLoadS"`
	Trucks       []string `json:"trucks"`
}

type check struct {
	K          string         `json:"k"`
	Samples    int            `json:"samples"`
	Fleets     []checkFleet   `json:"fleets"`
	Overspeed  int            `json:"overspeed"`
	Idle       int            `json:"idle"`
	Suspect    map[string]int `json:"suspect"`
	Restricted map[string]int `json:"restricted"`
	Ops        map[string]int `json:"ops"`
	FuelByUnit [][2]any       `json:"fuelByUnit"`
}

type replayResult struct {
	samples   int
	slow      int // samples whose bytes differ (compared field by field)
	diffs     []string
	check     check
	wantCheck json.RawMessage
}

var replayCache sync.Map // name/limit -> *replayResult (TestReplay* and TestSimCheck share one run)

// replay runs a recording; limit > 0 stops after that many samples (no check trailer then).
func replay(t *testing.T, name string, limit int) *replayResult {
	t.Helper()
	key := fmt.Sprintf("%s/%d", name, limit)
	if r, ok := replayCache.Load(key); ok {
		return r.(*replayResult) //nolint:forcetypeassert // only *replayResult is stored
	}
	streamPath := filepath.Join(replayDir, name+".stream.ndjson.gz")
	interpPath := filepath.Join(replayDir, name+".interp.ndjson.gz")
	for _, p := range []string{streamPath, interpPath} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("%s missing: run make replay-data (release asset, see testdata/replay/README.md)", p)
		}
	}
	stream := openLines(t, streamPath)
	lines := openLines(t, interpPath)
	res := run(t, stream, lines, limit)
	replayCache.Store(key, res)
	return res
}

type lineReader struct {
	sc *bufio.Scanner
	n  int
}

func openLines(t *testing.T, path string) *lineReader {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // test data path built from a constant directory
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	return &lineReader{sc: sc}
}

func (r *lineReader) next(t *testing.T) ([]byte, bool) {
	t.Helper()
	if !r.sc.Scan() {
		if err := r.sc.Err(); err != nil {
			t.Fatal(err)
		}
		return nil, false
	}
	r.n++
	return r.sc.Bytes(), true
}

// tlmSource hands out the stream file's tlm lines by index (each is used once) and counts ops.
type tlmSource struct {
	r       *lineReader
	next    int
	pending map[int]tlmJSON
	ops     map[string]int
}

func (s *tlmSource) get(t *testing.T, i int) tlmJSON {
	t.Helper()
	for {
		if m, ok := s.pending[i]; ok {
			delete(s.pending, i)
			return m
		}
		b, ok := s.r.next(t)
		if !ok {
			t.Fatalf("stream has no tlm %d", i)
		}
		var line struct {
			K string `json:"k"`
			D string `json:"d"`
		}
		if err := json.Unmarshal(b, &line); err != nil {
			t.Fatalf("stream line %d: %v", s.r.n, err)
		}
		switch line.K {
		case "tlm":
			var m tlmJSON
			if err := json.Unmarshal([]byte(line.D), &m); err != nil {
				t.Fatalf("stream line %d: %v", s.r.n, err)
			}
			s.pending[s.next] = m
			s.next++
		case "ops":
			var e struct{ Type string }
			if err := json.Unmarshal([]byte(line.D), &e); err != nil {
				t.Fatalf("stream line %d: %v", s.r.n, err)
			}
			s.ops[e.Type]++
		}
	}
}

// drain counts the ops after the last telemetry.
func (s *tlmSource) drain(t *testing.T) {
	t.Helper()
	for {
		b, ok := s.r.next(t)
		if !ok {
			return
		}
		var line struct {
			K string `json:"k"`
			D string `json:"d"`
		}
		if err := json.Unmarshal(b, &line); err != nil {
			t.Fatalf("stream line %d: %v", s.r.n, err)
		}
		if line.K == "ops" {
			var e struct{ Type string }
			if err := json.Unmarshal([]byte(line.D), &e); err != nil {
				t.Fatal(err)
			}
			s.ops[e.Type]++
		}
	}
}

func (m tlmJSON) sample(t *testing.T) Sample {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, m.TS)
	if err != nil {
		t.Fatal(err)
	}
	return Sample{
		TS: ts.UnixMilli(), Lon: m.Lon, Lat: m.Lat, SpeedKmh: m.SpeedKmh, HeadingDeg: m.HeadingDeg, Ignition: m.Ignition,
		FuelInLph: m.FuelInLph, FuelOutLph: m.FuelOutLph, FuelTotalL: m.FuelTotalL, Payload: m.Payload,
	}
}

// fleetAgg is check.ts's per-fleet aggregate.
type fleetAgg struct {
	rit                int
	payload            float64
	total, queue, load []float64
	trucks             []string
}

func run(t *testing.T, stream, lines *lineReader, limit int) *replayResult {
	t.Helper()
	b, ok := lines.next(t)
	if !ok {
		t.Fatal("empty interp file")
	}
	var w world
	if err := json.Unmarshal(b, &w); err != nil {
		t.Fatalf("world line: %v", err)
	}
	// interpreterFromWorld: the simulator's world projection (SITE_ORIGIN for every profile)
	proj := geo.NewProjection(geo.SiteOrigin)
	it := New(proj, geo.NewGeofenceIndex(proj, geofenceInputs(t, w.Geofences)), PrepareRoads(proj, w.Roads), dumpPointsOf(w.DumpPoints), w.Rules)
	it.SetSpeedSigns(w.Signs)

	src := &tlmSource{r: stream, pending: map[int]tlmJSON{}, ops: map[string]int{}}
	res := &replayResult{}
	agg := newCheckAgg()
	for limit == 0 || res.samples < limit {
		b, ok := lines.next(t)
		if !ok {
			t.Fatal("interp file has no check trailer")
		}
		var line struct {
			K    string          `json:"k"`
			I    int             `json:"i"`
			Meta UnitMeta        `json:"meta"`
			Out  json.RawMessage `json:"out"`
		}
		if err := json.Unmarshal(b, &line); err != nil {
			t.Fatalf("interp line %d: %v", lines.n, err)
		}
		if line.K == "check" {
			res.wantCheck = append(json.RawMessage(nil), b...)
			break
		}
		m := src.get(t, line.I)
		r := it.Process(m.sample(t), m.UnitID, line.Meta)
		res.samples++
		if r != nil {
			agg.add(r, m.UnitID, line.Meta)
		}
		got, err := jsjson.Marshal(outJSON(r))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(got, line.Out) {
			continue // same bytes: nothing to diff (the field diff is the slow path)
		}
		res.slow++
		for _, d := range diffJSON(t, line.Out, outJSON(r)) {
			if len(res.diffs) < 20 {
				d = fmt.Sprintf("line %d (%s)%s", lines.n, m.UnitID, d)
			}
			res.diffs = append(res.diffs, d)
		}
	}
	if res.wantCheck != nil {
		src.drain(t)
		res.check = agg.result(res.samples, src.ops)
	}
	return res
}

// checkAgg is the check.ts aggregation, unchanged (fleets and fuel in Map insertion order).
type checkAgg struct {
	c         check
	aggOrder  []string
	agg       map[string]*fleetAgg
	fuelOrder []string
	fuel      map[string]float64
}

func newCheckAgg() *checkAgg {
	return &checkAgg{
		c:   check{K: "check", Suspect: map[string]int{}, Restricted: map[string]int{}, Fleets: []checkFleet{}},
		agg: map[string]*fleetAgg{}, fuel: map[string]float64{},
	}
}

func (x *checkAgg) add(r *Interpretation, unitID string, meta UnitMeta) {
	for _, g := range r.Entered {
		if g.Type == geo.GeofenceRestricted {
			x.c.Restricted[fmt.Sprintf("%s (%s)", g.Name, unitID)]++
		}
	}
	if r.Fuel != nil {
		if _, ok := x.fuel[unitID]; !ok {
			x.fuelOrder = append(x.fuelOrder, unitID)
		}
		x.fuel[unitID] += r.Fuel.UsedL
	}
	if r.Overspeed != nil {
		x.c.Overspeed++
	}
	if r.Idle != nil && r.Idle.Kind == "idle_start" {
		x.c.Idle++
	}
	if r.LeftLoaded != nil {
		x.c.Suspect["left_dump_loaded"]++
	}
	fid := "?"
	if meta.FleetID != nil {
		fid = *meta.FleetID
	}
	if r.Cycle != nil {
		if r.Cycle.Status != "valid" {
			reason := "?"
			if r.Cycle.SuspectReason != nil {
				reason = *r.Cycle.SuspectReason
			}
			x.c.Suspect[reason]++
			return // check.ts `continue`: the cycleClose of this sample is skipped
		}
		x.addCycle(r, fid, unitID)
	}
	if r.CycleClose != nil {
		if a := x.agg[fid]; a != nil {
			a.total = append(a.total, r.CycleClose.TotalS)
		}
	}
}

func (x *checkAgg) addCycle(r *Interpretation, fid, unitID string) {
	a := x.agg[fid]
	if a == nil {
		a = &fleetAgg{}
		x.agg[fid] = a
		x.aggOrder = append(x.aggOrder, fid)
	}
	a.rit++
	if r.Cycle.MeasuredPayload != nil {
		a.payload += *r.Cycle.MeasuredPayload
	}
	if r.Cycle.QueueLoadS != nil {
		a.queue = append(a.queue, *r.Cycle.QueueLoadS)
	}
	if r.Cycle.LoadS != nil {
		a.load = append(a.load, *r.Cycle.LoadS)
	}
	if !slices.Contains(a.trucks, unitID) {
		a.trucks = append(a.trucks, unitID)
	}
}

func (x *checkAgg) result(samples int, ops map[string]int) check {
	c := x.c
	c.Samples = samples
	c.Ops = ops
	for _, id := range x.aggOrder {
		a := x.agg[id]
		c.Fleets = append(c.Fleets, checkFleet{
			ID: id, Rit: a.rit, Payload: a.payload, MedianTotalS: median(a.total), MedianQueueS: median(a.queue),
			MedianLoadS: median(a.load), Trucks: a.trucks,
		})
	}
	c.FuelByUnit = [][2]any{}
	for _, id := range x.fuelOrder {
		c.FuelByUnit = append(c.FuelByUnit, [2]any{id, x.fuel[id]})
	}
	return c
}

// median is check.ts `avg`: the upper median, 0 when empty.
func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[int(math.Floor(float64(len(s))/2))]
}
