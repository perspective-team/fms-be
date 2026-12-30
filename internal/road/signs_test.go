package road

// Tests of the road sign service over the bka seed (E01 to E07 of the hauling roads, no sign yet): port of
// road-signs.test.ts and dxf-import.service.test.ts. The roadsGeo checks of the old tests read through the tablet read
// (Service.Tablet), the only reader of signs in this package.

import (
	"context"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	signSimNow     = "2026-12-03T02:00:00.000Z"
	signActor      = "dispatcher"
	segE03         = "E03"
	signEpsgSite   = 32750
	signEpsgWrong  = 32650
	signTestLogoID = "LOGO_KONTRAKTOR"
)

type signEnv struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	graph *GraphCache
	svc   *SignService
}

func newSignEnv(t *testing.T) *signEnv {
	t.Helper()
	pool := migratetest.Migrated(t)
	loadBka(t, pool)
	rdb := testenv.Redis(t)
	ctx := context.WithoutCancel(t.Context())
	clean := func() { rdb.Del(ctx, realtime.StreamOps, realtime.KeySimClock) }
	clean()
	t.Cleanup(clean)
	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", signSimNow).Err(); err != nil {
		t.Fatal(err)
	}
	e := &signEnv{pool: pool, rdb: rdb, rec: redisrec.Attach(rdb), graph: NewGraphCache(pool)}
	e.svc = NewSignService(pool, rdb, e.graph)
	return e
}

// reset gives a test the state of a new env: no point, no audit row of the road, an empty ops stream, nothing recorded,
// a graph cache that builds again, the real clock. Migrating a database and loading the bka seed takes seconds, so the
// tests of one group share an env and call reset first.
func (e *signEnv) reset(t *testing.T) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	for _, q := range []string{`DELETE FROM road_point`, `DELETE FROM audit_log WHERE action LIKE 'road_%'`} {
		if _, err := e.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	e.rdb.Del(ctx, realtime.StreamOps)
	e.rec.Reset()
	e.graph.Reset()
	e.svc.now = time.Now
}

// signGroup is a list of tests that share one env.
type signGroup[E any] []struct {
	name string
	fn   func(*testing.T, E)
}

func (g signGroup[E]) run(t *testing.T, env E, reset func(*testing.T)) {
	t.Helper()
	for _, c := range g {
		t.Run(c.name, func(t *testing.T) {
			reset(t)
			c.fn(t, env)
		})
	}
}

// TestSignsService: the sign tests (road-signs.test.ts) on one env.
func TestSignsService(t *testing.T) {
	e := newSignEnv(t)
	signGroup[*signEnv]{
		{"CreateSignSticksToRoad", testCreateSignSticksToRoad},
		{"CreateSignTwiceReusesTheSign", testCreateSignTwiceReusesTheSign},
		{"CreateSignRules", testCreateSignRules},
		{"SignsReachTheTabletMap", testSignsReachTheTabletMap},
		{"UpdateAndRemoveSign", testUpdateAndRemoveSign},
		{"SignWriteResetsRoadGraph", testSignWriteResetsRoadGraph},
	}.run(t, e, e.reset)
}

// TestDxfService: the DXF preview and import tests (dxf-import.service.test.ts) on one env.
func TestDxfService(t *testing.T) {
	e := newSignEnv(t)
	signGroup[*signEnv]{
		{"PreviewDxfSample", testPreviewDxfSample},
		{"PreviewDxfWrongEPSG", testPreviewDxfWrongEPSG},
		{"PreviewDxfFarFile", testPreviewDxfFarFile},
		{"PreviewDxfOtherSite", testPreviewDxfOtherSite},
		{"ImportDxfSample", testImportDxfSample},
		{"ImportDxfTwiceMakesNoTwins", testImportDxfTwiceMakesNoTwins},
		{"ImportDxfRemembersBlockMapping", testImportDxfRemembersBlockMapping},
		{"ImportDxfRowInvalid", testImportDxfRowInvalid},
		{"ImportDxfRowRules", testImportDxfRowRules},
	}.run(t, e, e.reset)
}

func (e *signEnv) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

// signAnnounced is what a saved road change publishes (announce): the worker, the screens, the simulator.
func signAnnounced(segments string) []string {
	return []string{
		`XADD evt:ops {"ts":"` + signSimNow + `","actor":"dispatcher","type":"road_changed","segmentIds":` + segments + `}`,
		`PUBLISH ui:events {"type":"site_changed","data":{"kind":"road"}}`,
		`PUBLISH cmd:sim {"cmd":"roads_changed"}`,
	}
}

func (e *signEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// along is a point at fraction f of a segment, moved sideM metres to the left of the road (UTM 50S, metres).
func (e *signEnv) along(t *testing.T, segment string, f, sideM float64) (lon, lat float64) {
	t.Helper()
	const q = `
WITH s AS (SELECT ST_Transform(geom, 32750) AS g FROM road_segment WHERE id = $1),
a AS (SELECT ST_LineInterpolatePoint(g, $2::float8) AS p, ST_LineInterpolatePoint(g, $2::float8 - 0.001) AS p0,
             ST_LineInterpolatePoint(g, $2::float8 + 0.001) AS p1 FROM s),
v AS (SELECT p, ST_X(p1) - ST_X(p0) AS dx, ST_Y(p1) - ST_Y(p0) AS dy FROM a),
n AS (SELECT p, dx / sqrt(dx * dx + dy * dy) AS ux, dy / sqrt(dx * dx + dy * dy) AS uy FROM v),
q AS (SELECT ST_Transform(ST_SetSRID(ST_MakePoint(ST_X(p) - uy * $3::float8, ST_Y(p) + ux * $3::float8), 32750), 4326) AS g FROM n)
SELECT ST_X(g), ST_Y(g) FROM q`
	if err := e.pool.QueryRow(t.Context(), q, segment, f, sideM).Scan(&lon, &lat); err != nil {
		t.Fatal(err)
	}
	return lon, lat
}

func signErr(t *testing.T, err error, code apperr.Code) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want code %s", err, code)
	}
	return ae
}

// signWant is signErr for a call that does not look at the message.
func signWant(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	_ = signErr(t, err, code)
}

func (e *signEnv) create(t *testing.T, lon, lat float64, signType string, opts ...func(*signCreate)) SignCreated {
	t.Helper()
	in := signCreate{Lon: lon, Lat: lat, SignType: signType, Direction: signDirBoth}
	for _, o := range opts {
		o(&in)
	}
	r, err := e.svc.Create(t.Context(), in, signActor)
	if err != nil {
		t.Fatalf("Create %s: %v", signType, err)
	}
	return r
}

func withLimit(n int) func(*signCreate)     { return func(in *signCreate) { in.SpeedLimitKmh = &n } }
func withDir(d string) func(*signCreate)    { return func(in *signCreate) { in.Direction = d } }
func withLabel(s string) func(*signCreate)  { return func(in *signCreate) { in.Label = &s } }
func (e *signEnv) tablet(t *testing.T) *Geo { return mustTablet(t, e.pool) }

func mustTablet(t *testing.T, pool *pgxpool.Pool) *Geo {
	t.Helper()
	g, err := NewService(pool).Tablet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (g *Geo) sign(id string) *Sign {
	for i := range g.Signs {
		if g.Signs[i].ID == id {
			return &g.Signs[i]
		}
	}
	return nil
}

// road-signs.test.ts "tikungan 8 m di samping E03": the sign sticks to the road, both directions, announced once.
func testCreateSignSticksToRoad(t *testing.T, e *signEnv) {
	lon, lat := e.along(t, segE03, 0.5, 8)
	r := e.create(t, lon, lat, "sharp_curve")
	if r.ID != "RS-0001" || r.SegmentID != segE03 {
		t.Fatalf("created %+v, want RS-0001 on E03", r)
	}
	var dist float64
	var dir, src, by string
	err := e.pool.QueryRow(t.Context(), `SELECT ST_Distance(p.geom::geography, s.geom::geography), p.direction, p.source, p.created_by
	  FROM road_point p JOIN road_segment s ON s.id = p.segment_id WHERE p.id = $1`, r.ID).Scan(&dist, &dir, &src, &by)
	if err != nil {
		t.Fatal(err)
	}
	if dist >= 0.5 || dir != "both" || src != "editor" || by != signActor {
		t.Errorf("dist %v dir %s source %s by %s", dist, dir, src, by)
	}
	if want := math.Round(r.OffsetM*10) / 10; r.OffsetM != want || r.OffsetM <= 0 {
		t.Errorf("offset %v is not a positive one-decimal number", r.OffsetM)
	}
	e.lines(t, signAnnounced(`["E03"]`)...)
	if n := e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'road_sign_create' AND entity = 'road_segment' AND entity_id = 'E03'
	  AND data = '{"id":"RS-0001","signType":"sharp_curve"}'::jsonb AND actor = 'dispatcher'`); n != 1 {
		t.Errorf("audit rows = %d, want 1", n)
	}
}

// road-signs.test.ts "klik dua kali di titik yang sama": the same type within 1 m is reused (#35), another type is not.
func testCreateSignTwiceReusesTheSign(t *testing.T, e *signEnv) {
	lon, lat := e.along(t, segE03, 0.5, 8)
	a := e.create(t, lon, lat, "sharp_curve")
	b := e.create(t, lon, lat, "sharp_curve")
	c := e.create(t, lon, lat, "stop")
	if b.ID != a.ID || c.ID == a.ID || c.ID != "RS-0002" {
		t.Errorf("ids %s %s %s", a.ID, b.ID, c.ID)
	}
	if got := len(e.rec.Lines()); got != 6 { // two announces of three lines: the second click announced nothing
		t.Errorf("%d lines published, want 6: %q", got, e.rec.Lines())
	}
	if n := e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'road_sign_create'`); n != 2 {
		t.Errorf("audit rows = %d, want 2", n)
	}
}

// road-signs.test.ts "aturan": a limit sign needs its number, a text sign its text, and a sign far from every road is
// refused. Nothing is written or published.
func testCreateSignRules(t *testing.T, e *signEnv) {
	lon, lat := e.along(t, segE03, 0.5, 4)
	_, err := e.svc.Create(t.Context(), signCreate{Lon: lon, Lat: lat, SignType: "speed_limit", Direction: "both"}, signActor)
	signWant(t, err, apperr.CodeSignLimitRequired)
	_, err = e.svc.Create(t.Context(), signCreate{Lon: lon, Lat: lat, SignType: "text", Direction: "both"}, signActor)
	signWant(t, err, apperr.CodeSignTextRequired)
	blank := "   "
	_, err = e.svc.Create(t.Context(), signCreate{Lon: lon, Lat: lat, SignType: "text", Label: &blank, Direction: "both"}, signActor)
	signWant(t, err, apperr.CodeSignTextRequired)
	flon, flat := e.along(t, segE03, 0.5, 60)
	_, err = e.svc.Create(t.Context(), signCreate{Lon: flon, Lat: flat, SignType: "stop", Direction: "both"}, signActor)
	ae := signErr(t, err, apperr.CodeSignNoRoad)
	if ae.Message != "Rambu lebih dari 30 m dari jalan. Klik lebih dekat ke jalan." {
		t.Errorf("message %q", ae.Message)
	}
	// 30 m is the limit: a point 29 m away sticks, 31 m does not
	nlon, nlat := e.along(t, segE03, 0.5, 29)
	e.create(t, nlon, nlat, "dust")
	flon, flat = e.along(t, segE03, 0.5, 31)
	_, err = e.svc.Create(t.Context(), signCreate{Lon: flon, Lat: flat, SignType: "stop", Direction: "both"}, signActor)
	signWant(t, err, apperr.CodeSignNoRoad)
	if n := e.count(t, `SELECT count(*)::int FROM road_point WHERE kind = 'sign'`); n != 1 {
		t.Errorf("%d signs, want only the one 29 m away", n)
	}
	e.lines(t, signAnnounced(`["E03"]`)...)
}

// road-signs.test.ts "roadsGeo: rambu ikut, has_speed_sign, arah rambu": through the tablet read.
func testSignsReachTheTabletMap(t *testing.T, e *signEnv) {
	lon, lat := e.along(t, "E02", 0.5, 3)
	fwd := e.create(t, lon, lat, "speed_limit", withLimit(25), withDir("forward"))
	rev := e.create(t, lon, lat, "dust", withDir("reverse"))
	both := e.create(t, lon, lat, "stop")
	g := e.tablet(t)
	if s := g.sign(fwd.ID); s == nil || s.SignType != "speed_limit" || s.SpeedLimitKmh == nil || *s.SpeedLimitKmh != 25 || s.Road != "HR-01" {
		t.Fatalf("forward sign = %+v", s)
	}
	for _, seg := range g.Segments {
		if want := seg.ID == "E02"; seg.HasSpeedSign != want {
			t.Errorf("segment %s HasSpeedSign = %v, want %v", seg.ID, seg.HasSpeedSign, want)
		}
	}
	// the bearing follows the road through the sign (azimuth of the segment 49 % to 51 %), +180 for the reverse sign
	var road float64
	err := e.pool.QueryRow(t.Context(), `SELECT degrees(ST_Azimuth(ST_LineInterpolatePoint(geom, 0.49)::geography,
	  ST_LineInterpolatePoint(geom, 0.51)::geography)) FROM road_segment WHERE id = 'E02'`).Scan(&road)
	if err != nil {
		t.Fatal(err)
	}
	diff := func(x, y float64) float64 { d := math.Mod(math.Abs(x-y), 360); return math.Min(d, 360-d) }
	if b := g.sign(fwd.ID).Bearing; b == nil || diff(*b, road) > 5 {
		t.Errorf("forward bearing %v, road %v", b, road)
	}
	if b := g.sign(rev.ID).Bearing; b == nil || diff(*b, math.Mod(road+180, 360)) > 5 {
		t.Errorf("reverse bearing %v, road %v", b, road)
	}
	if b := g.sign(both.ID).Bearing; b != nil {
		t.Errorf("two-way sign has a bearing %v", *b)
	}
}

// road-signs.test.ts "ubah dan hapus": the rule holds on the merged sign, an inactive sign leaves the map, an unknown id
// is 404.
func testUpdateAndRemoveSign(t *testing.T, e *signEnv) {
	lon, lat := e.along(t, segE03, 0.3, 4)
	r := e.create(t, lon, lat, "stop")
	e.rec.Reset()
	ctx := t.Context()
	typ := "speed_limit"
	signWant(t, e.svc.Update(ctx, r.ID, signPatch{SignType: &typ, Keys: []string{"signType"}}, signActor), apperr.CodeSignLimitRequired)
	e.lines(t) // a refused change announces nothing
	n := 30
	if err := e.svc.Update(ctx, r.ID, signPatch{SignType: &typ, SpeedLimitKmh: &n, SpeedSet: true, Keys: []string{"signType", "speedLimitKmh"}}, signActor); err != nil {
		t.Fatal(err)
	}
	s := e.tablet(t).sign(r.ID)
	if s == nil || s.SignType != "speed_limit" || s.SpeedLimitKmh == nil || *s.SpeedLimitKmh != 30 {
		t.Fatalf("sign after the change = %+v", s)
	}
	if got := e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'road_sign_update' AND entity_id = 'E03'
	  AND data = '{"id":"RS-0001","fields":["signType","speedLimitKmh"]}'::jsonb`); got != 1 {
		t.Errorf("audit rows = %d, want 1", got)
	}
	e.lines(t, signAnnounced(`["E03"]`)...)
	off := false
	if err := e.svc.Update(ctx, r.ID, signPatch{IsActive: &off, Keys: []string{"isActive"}}, signActor); err != nil {
		t.Fatal(err)
	}
	if e.tablet(t).sign(r.ID) != nil {
		t.Error("an inactive sign is still on the map")
	}
	// the type goes back to one without a limit: the limit is dropped
	stop := "stop"
	if err := e.svc.Update(ctx, r.ID, signPatch{SignType: &stop, Keys: []string{"signType"}}, signActor); err != nil {
		t.Fatal(err)
	}
	if got := e.count(t, `SELECT count(*)::int FROM road_point WHERE id = $1 AND speed_limit_kmh IS NULL AND sign_type = 'stop' AND NOT is_active`, r.ID); got != 1 {
		t.Error("the limit of a stop sign was kept")
	}
	if err := e.svc.Remove(ctx, r.ID, signActor); err != nil {
		t.Fatal(err)
	}
	if got := e.count(t, `SELECT count(*)::int FROM road_point WHERE id = $1`, r.ID); got != 0 {
		t.Error("the sign is still there after the delete")
	}
	signWant(t, e.svc.Remove(ctx, "RS-9999", signActor), apperr.CodeNotFound)
	signWant(t, e.svc.Update(ctx, "RS-9999", signPatch{IsActive: &off, Keys: []string{"isActive"}}, signActor), apperr.CodeNotFound)
	// a STA point is not a sign: the id is not found for a sign write
	if _, err := e.pool.Exec(ctx, `INSERT INTO road_point (id, kind, segment_id, offset_m, label, geom)
	  VALUES ('STA-9001', 'sta', 'E03', 10, 'STA', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326))`); err != nil {
		t.Fatal(err)
	}
	signWant(t, e.svc.Remove(ctx, "STA-9001", signActor), apperr.CodeNotFound)
}

// A sign write drops the road graph (resetRoadGraph): the next Get builds a new one, and without a write it is shared.
func testSignWriteResetsRoadGraph(t *testing.T, e *signEnv) {
	g1, err := e.graph.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if g2, _ := e.graph.Get(t.Context()); g2 != g1 {
		t.Fatal("the graph is rebuilt without a write")
	}
	lon, lat := e.along(t, segE03, 0.5, 4)
	r := e.create(t, lon, lat, "stop")
	g3, err := e.graph.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if g3 == g1 {
		t.Error("the road graph was not dropped after a new sign")
	}
	// the reused sign changes nothing, so the graph stays
	e.create(t, lon, lat, "stop")
	if g4, _ := e.graph.Get(t.Context()); g4 != g3 {
		t.Error("the road graph was dropped by a click that created nothing")
	}
	if err := e.svc.Remove(t.Context(), r.ID, signActor); err != nil {
		t.Fatal(err)
	}
	if g5, _ := e.graph.Get(t.Context()); g5 == g3 {
		t.Error("the road graph was not dropped after a delete")
	}
}

// ------------------------------------------------------------------ DXF

func (e *signEnv) preview(t *testing.T, file string, epsg int) DxfPreview {
	t.Helper()
	p, err := e.svc.PreviewDxf(t.Context(), readDxf(t, file), epsg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (p DxfPreview) row(block string) *DxfPreviewRow {
	for i := range p.Rows {
		if p.Rows[i].Block != nil && *p.Rows[i].Block == block {
			return &p.Rows[i]
		}
	}
	return nil
}

// importItems are the rows the user keeps: the ones with status ok, as the client sends them back.
func importItems(p DxfPreview) []importItem {
	var items []importItem
	for _, r := range p.Rows {
		if r.Status != DxfStatusOK {
			continue
		}
		it := importItem{Kind: r.Kind, Block: r.Block, SignType: r.SignType, SpeedLimitKmh: r.SpeedLimitKmh, Lon: r.Lon, Lat: r.Lat}
		if r.Label != nil {
			it.Label = r.Label
		}
		items = append(items, it)
	}
	return items
}

// dxf-import.service.test.ts "pratinjau contoh": 14 rows, one far, one unmapped, the rest ok near a road.
func testPreviewDxfSample(t *testing.T, e *signEnv) {
	p := e.preview(t, "dxf-near-site.dxf", signEpsgSite)
	if len(p.Rows) != 14 || p.Outside || p.Skipped != 1 {
		t.Fatalf("rows %d outside %v skipped %d, want 14 false 1", len(p.Rows), p.Outside, p.Skipped)
	}
	signs, stas, speeds := previewTally(t, p)
	if signs != 10 || stas != 2 || !slices.Equal(speeds, []int{20, 30}) {
		t.Errorf("signs %d stas %d speeds %v, want 10 2 [20 30]", signs, stas, speeds)
	}
	if r := p.row(signTestLogoID); r == nil || r.Status != DxfStatusNoType || r.SignType != nil {
		t.Errorf("logo row = %+v, want unmapped", r)
	}
	checkPreviewShape(t, p)
	if i := slices.IndexFunc(p.Blocks, func(b DxfBlock) bool { return b.Block == signTestLogoID }); i < 0 ||
		p.Blocks[i].SignType != nil || p.Blocks[i].Count != 1 {
		t.Errorf("logo block = %+v", p.Blocks)
	}
	// the preview wrote nothing and told nobody
	if n := e.count(t, `SELECT count(*)::int FROM road_point`); n != 0 {
		t.Errorf("%d points after a preview", n)
	}
	e.lines(t)
}

// checkPreviewShape: exactly one row is far from every road (more than 30 m), and the rows are numbered from 1 in file
// order with lon and lat in 7 decimals.
func checkPreviewShape(t *testing.T, p DxfPreview) {
	t.Helper()
	var far []DxfPreviewRow
	for i, r := range p.Rows {
		if r.Status == DxfStatusFar {
			far = append(far, r)
		}
		if r.N != i+1 || r.Lon != math.Round(r.Lon*1e7)/1e7 || r.Lat != math.Round(r.Lat*1e7)/1e7 {
			t.Errorf("row %d: n %d lon %v lat %v", i, r.N, r.Lon, r.Lat)
		}
	}
	if len(far) != 1 || far[0].DistM == nil || *far[0].DistM <= SignSnapM {
		t.Errorf("far rows = %+v, want one more than 30 m away", far)
	}
}

// previewTally counts the ok rows by kind (each within 10 m of a road) and lists the limits read from the texts.
func previewTally(t *testing.T, p DxfPreview) (signs, stas int, speeds []int) {
	t.Helper()
	for _, r := range p.Rows {
		if r.Status == DxfStatusOK {
			if r.Kind == DxfKindSign {
				signs++
			} else {
				stas++
			}
			if r.DistM == nil || *r.DistM >= 10 {
				t.Errorf("row %d: distance %v", r.N, r.DistM)
			}
		}
		if r.SignType != nil && *r.SignType == signSpeedLimit && r.SpeedLimitKmh != nil {
			speeds = append(speeds, *r.SpeedLimitKmh)
		}
	}
	slices.Sort(speeds)
	return signs, stas, speeds
}

// siteRadiusM: half the diagonal of the map, never below 2 km, and 4 x 4 km when the file has no size.
func TestSignSiteRadius(t *testing.T) {
	for _, c := range []struct {
		size *[2]float64
		want float64
	}{{&[2]float64{6400, 4725}, 3977.6}, {&[2]float64{100, 100}, 2000}, {nil, 2828.4}} {
		if got := signSiteRadius(siteconfig.SiteMeta{SizeM: c.size}); math.Abs(got-c.want) > 0.1 {
			t.Errorf("%v: %.1f, want %.1f", c.size, got, c.want)
		}
	}
}

// dxf-import.service.test.ts "EPSG salah": every row is outside the site.
func testPreviewDxfWrongEPSG(t *testing.T, e *signEnv) {
	p := e.preview(t, "dxf-near-site.dxf", signEpsgWrong)
	if !p.Outside {
		t.Error("a wrong coordinate system is not flagged")
	}
	for _, r := range p.Rows {
		if r.Status == DxfStatusOK {
			t.Errorf("row %d is ok in the wrong coordinate system", r.N)
		}
	}
}

// The coordinates of mini.dxf are 16 km from the site: far, outside.
func testPreviewDxfFarFile(t *testing.T, e *signEnv) {
	p := e.preview(t, "mini.dxf", signEpsgSite)
	if !p.Outside || len(p.Rows) != 3 || p.Skipped != 1 {
		t.Fatalf("outside %v rows %d skipped %d", p.Outside, len(p.Rows), p.Skipped)
	}
	speed := p.row("RAMBU_BATAS_KECEPATAN")
	if speed == nil || speed.SpeedLimitKmh == nil || *speed.SpeedLimitKmh != 20 || speed.Label != nil || speed.Text == nil || *speed.Text != "20" {
		t.Errorf("speed row = %+v", speed)
	}
	for _, r := range p.Rows {
		if r.Status != DxfStatusFar {
			t.Errorf("row %d status %s, want far", r.N, r.Status)
		}
	}
}

// The site circle is around the map center of the active profile (meta.Center), not a fixed bka point: the bka sample
// that is inside on bka is outside when the site is mbma (Morowali).
func testPreviewDxfOtherSite(t *testing.T, e *signEnv) {
	ctx := sitestate.WithState(t.Context(), sitestate.State{Profile: "mbma"})
	p, err := e.svc.PreviewDxf(ctx, readDxf(t, "dxf-near-site.dxf"), signEpsgSite)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Outside || len(p.Rows) != 14 {
		t.Errorf("mbma: outside %v rows %d, want true 14", p.Outside, len(p.Rows))
	}
}

// savedDxfPoints reads the points the import made: how many of each kind, the batches seen, the labels by id.
func (e *signEnv) savedDxfPoints(t *testing.T) (kinds map[string]int, batches map[string]bool, labels map[string]string) {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT kind, props->>'batch', id, label FROM road_point WHERE source = 'dxf' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	kinds, batches, labels = map[string]int{}, map[string]bool{}, map[string]string{}
	for rows.Next() {
		var kind, batch, id string
		var label *string
		if err := rows.Scan(&kind, &batch, &id, &label); err != nil {
			t.Fatal(err)
		}
		kinds[kind]++
		batches[batch] = true
		if label != nil {
			labels[id] = *label
		}
	}
	return kinds, batches, labels
}

// savedLimits is the speed limit of every speed limit sign, ascending.
func (e *signEnv) savedLimits(t *testing.T) []int {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT speed_limit_kmh::int FROM road_point WHERE kind = 'sign' AND sign_type = 'speed_limit' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var limits []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		limits = append(limits, n)
	}
	return limits
}

// dxf-import.service.test.ts "simpan baris oke": ten signs and two STA in one batch, limits loaded, announced once.
func testImportDxfSample(t *testing.T, e *signEnv) {
	p := e.preview(t, "dxf-near-site.dxf", signEpsgSite)
	r, err := e.svc.ImportDxf(t.Context(), importItems(p), signActor)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^DXF-\d{14}$`).MatchString(r.Batch) || len(r.IDs) != 12 {
		t.Fatalf("batch %q ids %v", r.Batch, r.IDs)
	}
	kinds, batches, labels := e.savedDxfPoints(t)
	if kinds["sign"] != 10 || kinds["sta"] != 2 || len(batches) != 1 || !batches[r.Batch] {
		t.Errorf("kinds %v batches %v", kinds, batches)
	}
	if labels["STA-0001"] != "STA PATOK A" || labels["STA-0002"] != "STA PATOK B" {
		t.Errorf("STA labels %v, want the nearest CAD texts", labels)
	}
	if limits := e.savedLimits(t); !slices.Equal(limits, []int{20, 30}) {
		t.Errorf("limits %v, want [20 30]", limits)
	}
	if lines := e.rec.Lines(); len(lines) != 3 || !strings.Contains(lines[0], `"type":"road_changed"`) {
		t.Errorf("published %q, want one announce", lines)
	}
	if n := e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'road_dxf_import' AND data->>'batch' = $1 AND (data->>'count')::int = 12`, r.Batch); n != 1 {
		t.Errorf("audit rows = %d, want 1", n)
	}
}

// dxf-import.service.test.ts "import ulang file yang sama (#35)": no twin, the old ids come back, and nothing is announced
// with a segment (the old code announced an empty list).
func testImportDxfTwiceMakesNoTwins(t *testing.T, e *signEnv) {
	items := importItems(e.preview(t, "dxf-near-site.dxf", signEpsgSite))
	first, err := e.svc.ImportDxf(t.Context(), items, signActor)
	if err != nil {
		t.Fatal(err)
	}
	e.rec.Reset()
	again, err := e.svc.ImportDxf(t.Context(), items, signActor)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again.IDs, first.IDs) {
		t.Errorf("second ids %v, first %v", again.IDs, first.IDs)
	}
	if n := e.count(t, `SELECT count(*)::int FROM road_point WHERE source = 'dxf'`); n != 12 {
		t.Errorf("%d points after two imports, want 12", n)
	}
	e.lines(t, signAnnounced(`[]`)...)
	if n := e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'road_dxf_import' AND entity_id = ''`); n != 1 {
		t.Errorf("the second import audit row (empty entity id) = %d, want 1", n)
	}
}

// dxf-import.service.test.ts "ingat pemetaan blok": a block imported once with a type keeps that type in the next preview.
func testImportDxfRemembersBlockMapping(t *testing.T, e *signEnv) {
	p := e.preview(t, "dxf-near-site.dxf", signEpsgSite)
	logo := p.row(signTestLogoID)
	if logo == nil {
		t.Fatal("no logo row")
	}
	equip := "equipment_area"
	_, err := e.svc.ImportDxf(t.Context(), []importItem{{Kind: DxfKindSign, Block: logo.Block, SignType: &equip, Lon: logo.Lon, Lat: logo.Lat}}, signActor)
	if err != nil {
		t.Fatal(err)
	}
	again := e.preview(t, "dxf-near-site.dxf", signEpsgSite)
	if r := again.row(signTestLogoID); r == nil || r.SignType == nil || *r.SignType != equip || r.Status != DxfStatusOK {
		t.Errorf("logo row after the import = %+v", r)
	}
}

// dxf-import.service.test.ts "satu baris 200 m dari jalan": all rejected with the row number, nothing saved or announced.
func testImportDxfRowInvalid(t *testing.T, e *signEnv) {
	items := importItems(e.preview(t, "dxf-near-site.dxf", signEpsgSite))
	stop := "stop"
	bad := importItem{Kind: DxfKindSign, Block: strPtr("RAMBU_STOP"), SignType: &stop, Lon: 116.8564, Lat: -0.6358}
	_, err := e.svc.ImportDxf(t.Context(), append(slices.Clone(items), bad), signActor)
	ae := signErr(t, err, apperr.CodeDxfRowInvalid)
	want := "Baris " + strconv.Itoa(len(items)+1) + " tidak valid: lebih dari 30 m dari jalan. Pratinjau ulang lalu simpan."
	if len(items) != 12 || ae.Message != want {
		t.Errorf("%d rows, message %q, want %q", len(items), ae.Message, want)
	}
	if n := e.count(t, `SELECT count(*)::int FROM road_point`); n != 0 {
		t.Errorf("%d points saved by a rejected import", n)
	}
	e.lines(t)
}

func strPtr(s string) *string { return &s }

// The other ways a row is invalid: no sign type, a limit sign without its number (the old message ends in two dots, copied).
func testImportDxfRowRules(t *testing.T, e *signEnv) {
	items := importItems(e.preview(t, "dxf-near-site.dxf", signEpsgSite))
	sign := func() importItem {
		for _, it := range items {
			if it.Kind == DxfKindSign {
				return it
			}
		}
		t.Fatal("no sign row")
		return importItem{}
	}
	noType := sign()
	noType.SignType = nil
	_, err := e.svc.ImportDxf(t.Context(), []importItem{noType}, signActor)
	if ae := signErr(t, err, apperr.CodeDxfRowInvalid); ae.Message != "Baris 1 tidak valid: jenis rambu belum dipilih. Pratinjau ulang lalu simpan." {
		t.Errorf("message %q", ae.Message)
	}
	limit := sign()
	speed := signSpeedLimit
	limit.SignType, limit.SpeedLimitKmh = &speed, nil
	_, err = e.svc.ImportDxf(t.Context(), []importItem{noType, limit}, signActor)
	signWant(t, err, apperr.CodeDxfRowInvalid)
	_, err = e.svc.ImportDxf(t.Context(), []importItem{limit}, signActor)
	if ae := signErr(t, err, apperr.CodeDxfRowInvalid); ae.Message !=
		"Baris 1 tidak valid: Rambu batas kecepatan butuh angka batas (5 sampai 80 km/jam).. Pratinjau ulang lalu simpan." {
		t.Errorf("message %q", ae.Message)
	}
	text := sign()
	txt := signText
	text.SignType, text.Label = &txt, nil
	_, err = e.svc.ImportDxf(t.Context(), []importItem{text}, signActor)
	signWant(t, err, apperr.CodeDxfRowInvalid)
}

// The block list is sorted by name like localeCompare, once per block, with the type of its first row.
func TestPreviewBlocksSorted(t *testing.T) {
	stop, dust := "stop", "dust"
	rows := []DxfPreviewRow{
		{Kind: DxfKindSign, Block: strPtr("b_two"), SignType: &stop},
		{Kind: DxfKindSign, Block: strPtr("A_ONE"), SignType: &dust},
		{Kind: DxfKindSign, Block: strPtr("b_two")},
		{Kind: DxfKindSta},
		{Kind: DxfKindSign, Block: strPtr("")},
		{Kind: DxfKindSign},
		{Kind: DxfKindSign, Block: strPtr("RAMBU_10")},
		{Kind: DxfKindSign, Block: strPtr("RAMBU_9")},
	}
	got := previewBlocks(rows)
	var names []string
	for _, b := range got {
		names = append(names, b.Block)
	}
	if want := []string{"A_ONE", "b_two", "RAMBU_10", "RAMBU_9"}; !slices.Equal(names, want) {
		t.Fatalf("blocks %v, want %v", names, want)
	}
	if got[1].Count != 2 || got[1].SignType == nil || *got[1].SignType != "stop" {
		t.Errorf("b_two = %+v, want count 2 and the type of the first row", got[1])
	}
}
