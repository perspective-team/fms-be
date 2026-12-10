package overlay

// overlay.service.test.ts one to one (preview through PostGIS, save with the checks again, show, hide, delete), plus
// the error body of a wrong zone and the announce.

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const testActor = "admin"

type env struct {
	svc *Service
	rec *redisrec.Recorder
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	return &env{svc: NewService(pool, rdb), rec: redisrec.Attach(rdb)}
}

func (e *env) reset(t *testing.T) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	for _, q := range []string{`DELETE FROM site_overlay`, `DELETE FROM audit_log WHERE entity = 'site_overlay'`} {
		if _, err := e.svc.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	e.rec.Reset()
}

func sample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../parity/cases/data/overlay-design-sample.dxf")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func dxfWithPoint(x, y string) string {
	return "0\nSECTION\n2\nENTITIES\n0\nPOINT\n8\nP\n10\n" + x + "\n20\n" + y + "\n30\n10\n0\nENDSEC\n0\nEOF\n"
}

func wantCode(t *testing.T, err error, code apperr.Code) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
	return ae
}

func line(elev *float64, coords ...[2]float64) Feature {
	return Feature{Elev: elev, Geometry: Geometry{Type: geomLine, Coords: coords}}
}

func input(features ...Feature) CreateInput {
	return CreateInput{Name: "Desain", Epsg: 32750, FileName: "desain.dxf", Features: features}
}

var site = [2]float64{116.8487, -0.6186}

type group []struct {
	name string
	fn   func(*testing.T, *env)
}

func TestService(t *testing.T) {
	e := newEnv(t)
	for _, c := range (group{
		{"PreviewTransformsWithEpsg", testPreviewTransforms},
		{"WrongZoneSuggests", testWrongZoneSuggests},
		{"PreviewRejectsOutOfRegion", testPreviewOutOfRegion},
		{"PreviewRejectsUnprojectable", testPreviewUnprojectable},
		{"SaveValidates", testSaveValidates},
		{"SaveStoresAuditsAnnounces", testSaveStores},
		{"HiddenNotOnMap", testHiddenNotOnMap},
		{"SuggestZoneErrorBody", testSuggestZoneErrorBody},
	}) {
		t.Run(c.name, func(t *testing.T) {
			e.reset(t)
			c.fn(t, e)
		})
	}
}

func testPreviewTransforms(t *testing.T, e *env) {
	p, err := e.svc.Preview(t.Context(), sample(t), "design-sample.dxf", 32750)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "design-sample" || p.Epsg != 32750 || p.Sum.LineCount != 6 || p.Sum.PointCount != 5 ||
		*p.Sum.ElevMin != 260 || *p.Sum.ElevMax != 305.2 || p.OutsideSite || p.SuggestedEpsg != nil {
		t.Errorf("preview = %+v", p)
	}
	if !slices.Contains(p.Layers, "BENCH_300") || len(p.Features) != 11 {
		t.Errorf("layers %v, %d features", p.Layers, len(p.Features))
	}
	checkFirstFeature(t, p)
}

// checkFirstFeature: the first vertex of bench 300 was drawn 20 m east of SITE_ORIGIN.
func checkFirstFeature(t *testing.T, p Preview) {
	t.Helper()
	first := p.Features[0]
	c := first.Geometry.Coords[0]
	if d := geo.Dist(geo.NewProjection(geo.SiteOrigin).ToXY(c[0], c[1]), geo.XY{X: 20, Y: 0}); d >= 1 {
		t.Errorf("first vertex %v is %v m from the drawn point", c, d)
	}
	if first.Geometry.Type != geomLine || *first.Elev != 300 || !(p.Sum.Bounds[0] < p.Sum.Bounds[2]) {
		t.Errorf("first feature %+v bounds %v", first, p.Sum.Bounds)
	}
	// a closed ring repeats its first vertex: 5 vertices + 1
	if n := len(first.Geometry.Coords); n != 6 || first.Geometry.Coords[5] != c {
		t.Errorf("ring has %d vertices", n)
	}
}

func testWrongZoneSuggests(t *testing.T, e *env) {
	// 52S: the design moves 12 degrees east (Maluku), still Indonesia but outside the site
	p, err := e.svc.Preview(t.Context(), sample(t), "design-sample.dxf", 32752)
	if err != nil || !p.OutsideSite || p.SuggestedEpsg == nil || *p.SuggestedEpsg != 32750 {
		t.Fatalf("52S: %+v %v", p.SuggestedEpsg, err)
	}
	// 50N: northing 9.9 million read north is near the pole, out of Indonesia; the zone rides in the error body
	_, err = e.svc.Preview(t.Context(), sample(t), "design-sample.dxf", 32650)
	ae := wantCode(t, err, apperr.CodeOutOfRegion)
	if len(ae.Extra) != 1 || ae.Extra[0].Key != "suggestedEpsg" || *ae.Extra[0].Value.(*int) != 32750 {
		t.Errorf("extra = %+v", ae.Extra)
	}
	_, err = e.svc.Preview(t.Context(), dxfWithPoint("1e15", "1e15"), "ngawur.dxf", 32750)
	ae = wantCode(t, err, apperr.CodeOutOfRegion)
	if v, ok := ae.Extra[0].Value.(*int); !ok || v != nil {
		t.Errorf("extra = %+v, want suggestedEpsg null", ae.Extra)
	}
}

func testPreviewOutOfRegion(t *testing.T, e *env) {
	_, err := e.svc.Preview(t.Context(), dxfWithPoint("900000", "500000"), "jauh.dxf", 32750)
	_ = wantCode(t, err, apperr.CodeOutOfRegion)
}

func testPreviewUnprojectable(t *testing.T, e *env) {
	for _, xy := range [][2]string{{"1e15", "1e15"}, {"1e9", "5e5"}} {
		_, err := e.svc.Preview(t.Context(), dxfWithPoint(xy[0], xy[1]), "x.dxf", 32750)
		_ = wantCode(t, err, apperr.CodeOutOfRegion)
	}
}

func testSaveValidates(t *testing.T, e *env) {
	big := make([][2]float64, 100_001)
	for i := range big {
		big[i] = [2]float64{116.8 + float64(i)*1e-7, -0.6}
	}
	_, err := e.svc.Create(t.Context(), input(line(nil, big...)), testActor)
	_ = wantCode(t, err, apperr.CodeDxfTooMany)
	_, err = e.svc.Create(t.Context(), input(line(nil, site, [2]float64{10, 10})), testActor)
	_ = wantCode(t, err, apperr.CodeOutOfRegion)
	_, err = e.svc.Create(t.Context(), input(), testActor)
	_ = wantCode(t, err, apperr.CodeDxfEmpty)
	var n int
	if err := e.svc.pool.QueryRow(t.Context(), `SELECT count(*) FROM site_overlay`).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows %d %v", n, err)
	}
	if lines := e.rec.Lines(); len(lines) != 0 {
		t.Errorf("published %q", lines)
	}
}

var idPattern = regexp.MustCompile(`^OV-\d{4,}$`)

func (e *env) saved(t *testing.T) Row {
	t.Helper()
	p, err := e.svc.Preview(t.Context(), sample(t), "design-sample.dxf", 32750)
	if err != nil {
		t.Fatal(err)
	}
	row, err := e.svc.Create(t.Context(), input(p.Features...), testActor)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (e *env) actions(t *testing.T, id string) []string {
	t.Helper()
	rows, err := e.svc.pool.Query(t.Context(), `SELECT action FROM audit_log WHERE entity_id = $1 ORDER BY id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func testSaveStores(t *testing.T, e *env) {
	row := e.saved(t)
	if row.Name != "Desain" || row.Epsg != 32750 || row.LineCount != 6 || row.PointCount != 5 ||
		*row.ElevMin != 260 || *row.ElevMax != 305.2 || !row.IsVisible || !idPattern.MatchString(row.ID) {
		t.Errorf("row = %+v", row)
	}
	if l, err := e.svc.List(t.Context()); err != nil || len(l) != 1 {
		t.Errorf("list %d %v", len(l), err)
	}
	if a := e.actions(t, row.ID); !slices.Equal(a, []string{actionCreate}) {
		t.Errorf("audit %v", a)
	}
	want := `PUBLISH ui:events {"type":"site_changed","data":{"kind":"overlay","id":"` + row.ID + `"}}`
	if got := e.rec.Lines(); !slices.Equal(got, []string{want}) {
		t.Errorf("published %q, want %q", got, want)
	}
}

func testHiddenNotOnMap(t *testing.T, e *env) {
	ctx := t.Context()
	row := e.saved(t)
	shown, err := e.svc.Visible(ctx)
	if err != nil || len(shown) != 1 || shown[0].ID != row.ID || shown[0].Name != "Desain" || len(shown[0].Features) != 11 {
		t.Fatalf("visible %+v %v", shown, err)
	}
	if err := e.svc.SetVisible(ctx, row.ID, false, testActor); err != nil {
		t.Fatal(err)
	}
	if shown, _ := e.svc.Visible(ctx); len(shown) != 0 {
		t.Errorf("hidden still shown")
	}
	if l, _ := e.svc.List(ctx); len(l) != 1 || l[0].IsVisible {
		t.Errorf("list %+v", l)
	}
	if err := e.svc.SetVisible(ctx, row.ID, true, testActor); err != nil {
		t.Fatal(err)
	}
	if shown, _ := e.svc.Visible(ctx); len(shown) != 1 {
		t.Errorf("shown again: %d", len(shown))
	}
	checkRemove(t, e, row)
}

func checkRemove(t *testing.T, e *env, row Row) {
	t.Helper()
	ctx := t.Context()
	if err := e.svc.Remove(ctx, row.ID, testActor); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.svc.List(ctx); len(l) != 0 {
		t.Errorf("list after delete %+v", l)
	}
	if a := e.actions(t, row.ID); !slices.Equal(a, []string{actionCreate, actionHide, actionShow, actionDelete}) {
		t.Errorf("audit %v", a)
	}
	_ = wantCode(t, e.svc.Remove(ctx, row.ID, testActor), apperr.CodeNotFound)
	if n := len(e.rec.Lines()); n != 4 { // create, hide, show, delete; the 404 announces nothing
		t.Errorf("%d publishes", n)
	}
}

// The error body of a wrong zone: {suggestedEpsg, code, message}, the extra first like `{...extra, code, message}`.
func testSuggestZoneErrorBody(t *testing.T, e *env) {
	_, err := e.svc.Preview(t.Context(), sample(t), "design-sample.dxf", 32650)
	b, _ := wantCode(t, err, apperr.CodeOutOfRegion).MarshalJSON()
	want := `{"error":{"suggestedEpsg":32750,"code":"OUT_OF_REGION","message":"Koordinat di luar Indonesia. Cek zona UTM (mis. 52S) lalu pratinjau lagi."}}`
	if string(b) != want {
		t.Errorf("body\n got  %s\n want %s", b, want)
	}
}

// previewName and layers without a database.
func TestPreviewNameAndLayers(t *testing.T) {
	for in, want := range map[string]string{
		"design-sample.dxf": "design-sample", "A.DXF": "A", "x.dxf.dxf": "x.dxf", " pit .dxf": "pit", ".dxf": "Desain",
		"": "Desain", "nodxf": "nodxf", "a.dxf ": "a.dxf", "dir/b.dxf": "dir/b",
	} {
		if got := previewName(in); got != want {
			t.Errorf("previewName(%q) = %q, want %q", in, got, want)
		}
	}
	long := ""
	for range 90 {
		long += "\U0001F6A7"
	}
	if got := previewName(long); len([]rune(got)) != 40 { // 80 UTF-16 units
		t.Errorf("long name has %d runes", len([]rune(got)))
	}
	var d road.DesignResult
	for _, l := range []string{"b", "a", "Ａ"} {
		d.Lines = append(d.Lines, road.DesignLine{Layer: l})
	}
	for _, l := range []string{"\U0001F600", "a", "B"} {
		d.Points = append(d.Points, road.DesignPoint{Layer: l})
	}
	if got := layers(d); !slices.Equal(got, []string{"B", "a", "b", "\U0001F600", "Ａ"}) {
		t.Errorf("layers = %q", got)
	}
}
