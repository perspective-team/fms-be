package road

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	edUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	edForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	edNotJSON      = `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`
)

// edWeb is the api of the eight routes as cmd/api registers them, with a session for a dispatcher (who has
// `site_editor`) and for a safety user (who has not).
type edWeb struct {
	h        http.Handler
	env      *edEnv
	dispatch string
	safety   string
}

func edNewWeb(t *testing.T) *edWeb {
	t.Helper()
	e := edNewEnv(t)
	store := auth.NewStore(e.pool, e.rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterEditorRoutes(api, NewEditorHandler(e.svc), auth.RequireAccess(store), auth.RequireAccess(store, access.KeySiteEditor))
	w := &edWeb{h: httpx.Wrap(mux), env: e}
	var err error
	if w.dispatch, err = store.IssueControl(t.Context(), "dispatcher"); err != nil {
		t.Fatal(err)
	}
	if w.safety, err = store.IssueControl(t.Context(), "sfty"); err != nil {
		t.Fatal(err)
	}
	return w
}

type edReq struct{ method, path, token, body, lang string }

func (w *edWeb) do(t *testing.T, r edReq) (int, http.Header, string) {
	t.Helper()
	rq := httptest.NewRequestWithContext(t.Context(), r.method, r.path, strings.NewReader(r.body))
	if r.body != "" {
		rq.Header.Set("Content-Type", "application/json")
	}
	if r.token != "" {
		rq.Header.Set("Authorization", "Bearer "+r.token)
	}
	if r.lang != "" {
		rq.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: r.lang})
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, rq)
	return rec.Code, rec.Header(), strings.TrimSpace(rec.Body.String())
}

func (w *edWeb) expect(t *testing.T, r edReq, status int, body string) {
	t.Helper()
	if code, _, got := w.do(t, r); code != status || got != body {
		t.Errorf("%s %s %s\n got  %d %s\n want %d %s", r.method, r.path, r.body, code, got, status, body)
	}
}

func TestEditorOutputTypesEncodeLikeJS(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[EditorGeoOutput](), reflect.TypeFor[EditorRoadCreatedOutput](), reflect.TypeFor[EditorIDOutput](),
		reflect.TypeFor[EditorStaListOutput](), reflect.TypeFor[EditorStaCreatedOutput](),
	} {
		jsjson.CheckType(t, typ)
	}
}

// Old requireAccess ran before the id and the body were read: no session is 401, a role without `site_editor` is 403,
// both with a body that would be a 400, and never the 400.
func TestAccessRoadEditor(t *testing.T) {
	w := edNewWeb(t)
	writes := []edReq{
		{method: http.MethodPost, path: "/api/site/roads", body: `{`},
		{method: http.MethodPatch, path: "/api/site/roads/E02", body: `{`},
		{method: http.MethodPatch, path: "/api/site/roads/nope", body: `{`},
		{method: http.MethodDelete, path: "/api/site/roads/nope"},
		{method: http.MethodDelete, path: "/api/site/roads/E18"},
		{method: http.MethodPost, path: "/api/site/road-points", body: `{`},
		{method: http.MethodPatch, path: "/api/site/road-points/STA-0001", body: `{`},
		{method: http.MethodPatch, path: "/api/site/road-points/nope", body: `{`},
		{method: http.MethodDelete, path: "/api/site/road-points/nope"},
		{method: http.MethodDelete, path: "/api/site/road-points/STA-0001"},
	}
	for _, r := range writes {
		w.expect(t, r, http.StatusUnauthorized, edUnauthorized)
		r.token = "not-a-session"
		w.expect(t, r, http.StatusUnauthorized, edUnauthorized)
		r.token = w.safety
		w.expect(t, r, http.StatusForbidden, edForbidden)
		r.lang = "en"
		w.expect(t, r, http.StatusForbidden,
			`{"error":{"code":"FORBIDDEN","message":"This account has no access to that feature. Ask an admin to add access."}}`)
	}
	for _, p := range []string{"/api/site/roads", "/api/site/road-points"} {
		w.expect(t, edReq{method: http.MethodGet, path: p}, http.StatusUnauthorized, edUnauthorized)
		// the two lists need a login only (requireAccess() without a key)
		for name, token := range map[string]string{"safety": w.safety, "dispatcher": w.dispatch} {
			if code, h, _ := w.do(t, edReq{method: http.MethodGet, path: p, token: token}); code != http.StatusOK || h.Get("Cache-Control") != "no-store" {
				t.Errorf("GET %s as %s: %d, Cache-Control %q", p, name, code, h.Get("Cache-Control"))
			}
		}
	}
	// nothing was written or published
	edEqualLines(t, w.env.lines(), nil)
	if n := w.env.count(t, `SELECT count(*)::int FROM audit_log`); n != 0 {
		t.Errorf("%d audit rows", n)
	}
}

// GET /api/site/roads: key order of roadsGeo, nodes as stored, automatic STA (no id, with rot) before manual ones.
func TestEditorListShape(t *testing.T) {
	w := edNewWeb(t)
	g := w.env.graph(t)
	p := edAlong(t, g, "E02", 0.3, 3)
	if _, err := w.env.svc.CreateSta(t.Context(), CreateStaInput{Lon: p[0], Lat: p[1], Label: new("STA Pos")}, edActor); err != nil {
		t.Fatal(err)
	}
	code, _, body := w.do(t, edReq{method: http.MethodGet, path: "/api/site/roads", token: w.dispatch})
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	// segments are ordered by road code, then id: AC-01 (E18) first
	if !strings.HasPrefix(body, `{"data":{"segments":{"type":"FeatureCollection","features":[{"type":"Feature","id":"E18",`) {
		t.Errorf("segments first: %.200s", body)
	}
	// ROM: coordinates as stored (116.85, -0.62), properties id, kind, name, source, color, degree (E02 and E21)
	const rom = `{"type":"Feature","id":"ROM","geometry":{"type":"Point","coordinates":[116.85,-0.62]},"properties":{"id":"ROM","kind":"facility","name":"ROM","source":"site","color":null,"degree":2}}`
	if !strings.Contains(body, `"nodes":{"type":"FeatureCollection","features":[`+`{"type":"Feature","id":"FS",`) || !strings.Contains(body, rom) {
		t.Errorf("nodes: %s", body)
	}
	// the first automatic STA is the start of E18 (road AC-01 comes first, it starts at JA heading west: label angle 0)
	if !strings.Contains(body, `"sta":{"type":"FeatureCollection","features":[{"type":"Feature","geometry":{"type":"Point","coordinates":[116.85,-0.616]},`+
		`"properties":{"label":"STA 0+000","m":0,"m100":true,"road":"AC-01","segment_id":"E18","rot":0,"source":"auto"}}`) {
		t.Errorf("first automatic STA: %s", body)
	}
	manual := `{"type":"Feature","id":"STA-0001","geometry":{"type":"Point","coordinates":[`
	i := strings.Index(body, manual)
	if i < 0 || !strings.Contains(body[i:], `"properties":{"id":"STA-0001","label":"STA Pos","m":`) ||
		!strings.Contains(body[i:], `"m100":false,"road":"HR-01","segment_id":"E02","source":"manual"}}]},"signs":{"type":"FeatureCollection","features":[]}}}`) {
		t.Errorf("manual STA: %s", body[max(i, 0):])
	}
	if strings.Contains(body[:max(i, 0)], `"source":"manual"`) {
		t.Error("a manual STA before the automatic ones")
	}
	// the count of automatic features is what the domain counts
	segs, err := w.env.svc.Geo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Count(body, `"source":"auto"`), len(segs.Sta)-1; got != want {
		t.Errorf("%d automatic STA, want %d", got, want)
	}
}

func TestEditorStaListShape(t *testing.T) {
	w := edNewWeb(t)
	w.expect(t, edReq{method: http.MethodGet, path: "/api/site/road-points", token: w.dispatch}, http.StatusOK, `{"data":[]}`)
	g := w.env.graph(t)
	p := edAlong(t, g, "E02", 0.3, 3)
	r, err := w.env.svc.CreateSta(t.Context(), CreateStaInput{Lon: p[0], Lat: p[1]}, edActor)
	if err != nil {
		t.Fatal(err)
	}
	_, _, body := w.do(t, edReq{method: http.MethodGet, path: "/api/site/road-points", token: w.dispatch})
	prefix := `{"data":[{"id":"STA-0001","label":"` + r.Label + `","segmentId":"E02","road":"HR-01","offsetM":`
	if !strings.HasPrefix(body, prefix) || !strings.HasSuffix(body, `,"isActive":true,"lon":`+ftoa(r.lonOf(t, w.env))+`,"lat":`+ftoa(r.latOf(t, w.env))+`}]}`) {
		t.Errorf("body %s", body)
	}
}

func (r CreatedSta) lonOf(t *testing.T, e *edEnv) float64 {
	var v float64
	if err := e.pool.QueryRow(t.Context(), `SELECT ST_X(geom) FROM road_point WHERE id = $1`, r.ID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (r CreatedSta) latOf(t *testing.T, e *edEnv) float64 {
	var v float64
	if err := e.pool.QueryRow(t.Context(), `SELECT ST_Y(geom) FROM road_point WHERE id = $1`, r.ID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestEditorHTTPFlow(t *testing.T) {
	w := edNewWeb(t)
	ws := w.env.nodeLonLat(t, "WS")
	create := `{"roadCode":" jc-01 ","roadName":" Jalan Uji ","coordinates":[[` + ftoa(ws[0]) + `,` + ftoa(ws[1]) + `],[` + ftoa(edFreeLon) + `,` + ftoa(edFreeLat) + `]]}`
	tok := w.dispatch
	w.expect(t, edReq{method: http.MethodPost, path: "/api/site/roads", token: tok, body: create}, http.StatusCreated,
		`{"data":{"id":"E-001","roadCode":"JC-01","fromNode":"WS","toNode":"N-001","split":[]}}`)
	edEqualLines(t, w.env.lines(), edAnnounced(edActor, "E-001"))
	w.expect(t, edReq{method: http.MethodPost, path: "/api/site/roads", token: tok, body: create}, http.StatusConflict,
		`{"error":{"code":"ROAD_CODE_EXISTS","message":"Kode road JC-01 sudah dipakai. Pakai kode lain."}}`)
	w.expect(t, edReq{method: http.MethodPatch, path: "/api/site/roads/E-001", token: tok, body: `{"roadName":"Baru","widthM":20,"foo":1}`},
		http.StatusOK, `{"data":{"id":"E-001"}}`)
	edEqualLines(t, w.env.lines(), edAnnounced(edActor, "E-001"))
	w.expect(t, edReq{method: http.MethodPatch, path: "/api/site/roads/E-404", token: tok, body: `{"roadName":"Baru"}`},
		http.StatusNotFound, `{"error":{"code":"NOT_FOUND","message":"Ruas jalan tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	w.expect(t, edReq{method: http.MethodPatch, path: "/api/site/roads/E-001", token: tok, body: `{"roadName":"Baru"}`, lang: "en"},
		http.StatusOK, `{"data":{"id":"E-001"}}`)
	w.env.lines()
	w.expect(t, edReq{method: http.MethodDelete, path: "/api/site/roads/E18", token: tok, lang: "en"}, http.StatusConflict,
		`{"error":{"code":"ROAD_SITE","message":"Built-in site roads cannot be deleted. Deactivate it if unused."}}`)
	w.expect(t, edReq{method: http.MethodDelete, path: "/api/site/roads/E-001", token: tok}, http.StatusOK, `{"data":{"id":"E-001"}}`)
	edEqualLines(t, w.env.lines(), edAnnounced(edActor, "E-001"))
	w.expect(t, edReq{method: http.MethodDelete, path: "/api/site/roads/E-001", token: tok}, http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Ruas jalan tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)

	// STA: create 201, the same point again answers the same (201 too, like ok(..., 201)), patch, delete
	g := w.env.graph(t)
	p := edAlong(t, g, "E02", 0.5, 4)
	sta := `{"lon":` + ftoa(p[0]) + `,"lat":` + ftoa(p[1]) + `,"label":" STA Pos "}`
	code, _, body := w.do(t, edReq{method: http.MethodPost, path: "/api/site/road-points", token: tok, body: sta})
	if code != http.StatusCreated || !strings.HasPrefix(body, `{"data":{"id":"STA-0001","segmentId":"E02","offsetM":`) || !strings.HasSuffix(body, `,"label":"STA Pos"}}`) {
		t.Errorf("sta create: %d %s", code, body)
	}
	edEqualLines(t, w.env.lines(), edAnnounced(edActor, "E02"))
	w.expect(t, edReq{method: http.MethodPatch, path: "/api/site/road-points/STA-0001", token: tok, body: `{"isActive":false}`}, http.StatusOK, `{"data":{"id":"STA-0001"}}`)
	w.expect(t, edReq{method: http.MethodPatch, path: "/api/site/road-points/STA-0009", token: tok, body: `{"isActive":false}`}, http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"STA tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	w.expect(t, edReq{method: http.MethodDelete, path: "/api/site/road-points/STA-0001", token: tok}, http.StatusOK, `{"data":{"id":"STA-0001"}}`)
	w.expect(t, edReq{method: http.MethodPost, path: "/api/site/road-points", token: tok, body: `{"lon":116.8564,"lat":-0.6358}`}, http.StatusBadRequest,
		`{"error":{"code":"STA_NO_ROAD","message":"Titik STA lebih dari 30 m dari road. Klik lebih dekat ke road."}}`)
}

// The old controllers read the id of the URL before the body, and a body that is not JSON before any zod issue.
func TestEditorHTTPValidation(t *testing.T) {
	w := edNewWeb(t)
	tok := w.dispatch
	bad := func(msg string) string {
		return `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid` + msg + `."}}`
	}
	badEN := func(msg string) string {
		return `{"error":{"code":"VALIDATION","message":"The submitted data is not valid` + msg + `."}}`
	}
	for _, c := range []struct {
		r    edReq
		code int
		want string
	}{
		{edReq{method: http.MethodPost, path: "/api/site/roads", body: `{`}, 400, edNotJSON},
		{edReq{method: http.MethodPost, path: "/api/site/roads", body: ``}, 400, edNotJSON},
		{edReq{method: http.MethodPost, path: "/api/site/roads", body: `[]`}, 400, bad(": Input tidak valid: diharapkan object, diterima array")},
		{edReq{method: http.MethodPost, path: "/api/site/roads", body: `{}`}, 400, bad(" (roadCode): Input tidak valid: diharapkan string, diterima undefined")},
		{edReq{method: http.MethodPost, path: "/api/site/roads", body: `{"roadCode":"a"}`}, 400, bad(" (roadCode): Kode road 2 sampai 16 huruf/angka/strip, mis. JC-01")},
		{edReq{method: http.MethodPost, path: "/api/site/roads", lang: "en", body: `{"roadCode":"a"}`}, 400, badEN(" (roadCode): Road code is 2 to 16 letters, digits or dashes, e.g. JC-01")},
		{
			edReq{method: http.MethodPost, path: "/api/site/roads", lang: "en", body: `{"roadCode":"ab","roadName":"x","speedLimitKmh":4,"coordinates":[]}`},
			400,
			badEN(" (speedLimitKmh): Too small: expected number to be >=5"),
		},
		{
			edReq{method: http.MethodPost, path: "/api/site/roads", body: `{"roadCode":"ab","roadName":"x","coordinates":[[116.85,-0.62]]}`},
			400,
			bad(" (coordinates): Terlalu kecil: diharapkan array memiliki >=2 item"),
		},
		{edReq{method: http.MethodPatch, path: "/api/site/roads/x", body: `{`}, 400, bad(": ID ruas tidak valid")},
		{edReq{method: http.MethodPatch, path: "/api/site/roads/E02", body: `{`}, 400, edNotJSON},
		{edReq{method: http.MethodPatch, path: "/api/site/roads/E02", body: `{}`}, 400, bad(": Tidak ada yang diubah")},
		{edReq{method: http.MethodPatch, path: "/api/site/roads/E02", lang: "en", body: `{}`}, 400, badEN(": Nothing was changed")},
		{edReq{method: http.MethodDelete, path: "/api/site/roads/x"}, 400, bad(": ID ruas tidak valid")},
		{edReq{method: http.MethodDelete, path: "/api/site/roads/x", lang: "en"}, 400, badEN(": Invalid segment ID")},
		{edReq{method: http.MethodPost, path: "/api/site/road-points", body: `{`}, 400, edNotJSON},
		{edReq{method: http.MethodPost, path: "/api/site/road-points", body: `{"lon":1,"lat":1}`}, 400, bad(" (lon): Terlalu kecil: diharapkan number menjadi >=116.81")},
		{edReq{method: http.MethodPost, path: "/api/site/road-points", body: `{"lon":116.85,"lat":-0.62,"label":""}`}, 400, bad(" (label): Terlalu kecil: diharapkan string memiliki >=1 karakter")},
		{edReq{method: http.MethodPatch, path: "/api/site/road-points/E02", body: `{`}, 400, bad(": ID STA tidak valid")},
		{edReq{method: http.MethodPatch, path: "/api/site/road-points/STA-0001", body: `{}`}, 400, bad(": Tidak ada yang diubah")},
		{edReq{method: http.MethodDelete, path: "/api/site/road-points/STA-1"}, 400, bad(": ID STA tidak valid")},
	} {
		c.r.token = tok
		w.expect(t, c.r, c.code, c.want)
	}
	edEqualLines(t, w.env.lines(), nil)
}
