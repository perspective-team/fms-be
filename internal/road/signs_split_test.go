package road

// Port of the two tests of road-signs.test.ts that need createRoad: "rambu ikut pindah saat ruas dipecah" and "ruas dipecah:
// batas speed tetap berlaku di potongan lain". A sign made by the sign service, then a road drawn to the middle of its
// segment (the editor splits it). Each test has its own env because the split changes the roads for good.

import (
	"testing"

	"github.com/perspective-team/fms-be/internal/geo"
)

// splitSegE05 draws JC-01 from 150 m beside the middle of E05 to 2 m beside it, so E05 is split in the middle; it
// returns the new piece (after the cut).
func (e *signEnv) splitSegE05(t *testing.T) string {
	t.Helper()
	lon0, lat0 := e.along(t, "E05", 0.5, 150)
	lon1, lat1 := e.along(t, "E05", 0.5, 2)
	r, err := NewEditorService(e.pool, e.rdb, e.graph).Create(t.Context(),
		edRoad2("JC-01", geo.LonLat{lon0, lat0}, geo.LonLat{lon1, lat1}), signActor)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Split) != 2 || r.Split[0] != "E05" {
		t.Fatalf("split %v, want E05 and its new piece", r.Split)
	}
	return r.Split[1]
}

// speedLimitsOf are the active speed limit signs on the segments, as the road graph and the worker read them.
func (e *signEnv) speedLimitsOf(t *testing.T, segments ...string) []geo.SpeedSign {
	t.Helper()
	rows, err := speedSignsOn(t.Context(), e.pool, segments)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]geo.SpeedSign, len(rows))
	for i, r := range rows {
		out[i] = r.SpeedSign
	}
	return out
}

func (e *signEnv) segLen(t *testing.T, id string) float64 {
	t.Helper()
	var m float64
	if err := e.pool.QueryRow(t.Context(), `SELECT length_m::float8 FROM road_segment WHERE id = $1`, id).Scan(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// road-signs.test.ts "rambu ikut pindah saat ruas dipecah": the sign past the cut goes to the new piece, in the same
// place, and the speed limit read for the new piece is still 20.
func TestSignMovesWhenSegmentIsSplit(t *testing.T) {
	e := newSignEnv(t)
	lon, lat := e.along(t, "E05", 0.8, 3)
	r := e.create(t, lon, lat, "speed_limit", withLimit(20), withDir("both"))
	const q = `SELECT segment_id, ST_AsGeoJSON(geom) FROM road_point WHERE id = $1`
	var seg, before string
	if err := e.pool.QueryRow(t.Context(), q, r.ID).Scan(&seg, &before); err != nil || seg != "E05" {
		t.Fatalf("before the split: segment %q (%v), want E05", seg, err)
	}
	piece := e.splitSegE05(t)
	var after string
	if err := e.pool.QueryRow(t.Context(), q, r.ID).Scan(&seg, &after); err != nil {
		t.Fatal(err)
	}
	if seg != piece || after != before {
		t.Errorf("after the split: segment %q point %s, want %s and %s", seg, after, piece, before)
	}
	var found *geo.SpeedSign
	for _, s := range e.speedLimitsOf(t, "E05", piece) {
		if s.ID == r.ID {
			found = &s
		}
	}
	if found == nil || found.SegmentID != piece || found.Kmh != 20 {
		t.Errorf("speed sign %+v, want %s on %s with 20", found, r.ID, piece)
	}
}

// road-signs.test.ts "ruas dipecah: batas speed tetap berlaku di potongan lain": a 20 forward sign before the cut and a
// 15 reverse sign after it; once split, the new piece (past the cut) still has 20 forward and E05 (before the cut) 15
// reverse, because the split copies the limit in force at the cut.
func TestSpeedLimitsHoldAfterSplit(t *testing.T) {
	e := newSignEnv(t)
	flon, flat := e.along(t, "E05", 0.2, 3)
	e.create(t, flon, flat, "speed_limit", withLimit(20), withDir("forward"))
	rlon, rlat := e.along(t, "E05", 0.8, 3)
	e.create(t, rlon, rlat, "speed_limit", withLimit(15), withDir("reverse"))
	piece := e.splitSegE05(t)
	all := e.speedLimitsOf(t, "E05", piece)
	if s := geo.SignLimit(all, piece, e.segLen(t, piece)*0.5, geo.SignForward); s == nil || s.Kmh != 20 {
		t.Errorf("new piece forward: %+v, want 20", s)
	}
	if s := geo.SignLimit(all, "E05", e.segLen(t, "E05")*0.5, geo.SignReverse); s == nil || s.Kmh != 15 {
		t.Errorf("E05 reverse: %+v, want 15", s)
	}
}
