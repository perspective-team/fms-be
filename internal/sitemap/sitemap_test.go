package sitemap

// Port of basemap.service.test.ts and tiles.test.ts (old dev 09a6923), plus the HTTP checks: access order, the part
// size check before the body, the XADD after the commit, the list that writes, the tile cookie check and the open file
// limit.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	actor         = "dispatcher"
	unauthorized  = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	forbidden     = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	processedAtMs = 1796083200000 // 2026-12-01T00:00:00Z
)

var (
	pdfHead = []byte{0x25, 0x50, 0x44, 0x46, 0x2d, 0x31, 0x2e, 0x37, 0x0a, 0x0a}
	tile    = []byte{0x52, 0x49, 0x46, 0x46, 1, 2, 3}
)

// NoOverlays is an Overlays without any overlay.
type NoOverlays struct{}

// Visible returns none.
func (NoOverlays) Visible(context.Context) ([]Overlay, error) { return []Overlay{}, nil }

type env struct {
	h        http.Handler
	pool     *pgxpool.Pool
	rdb      *redis.Client
	rec      *redisrec.Recorder
	dir      string
	svc      *Service
	tiles    *TileHandler
	store    *auth.Store
	dispatch string
	safety   string
	tablet   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	rdb.Del(t.Context(), realtime.StreamMapconvJobs)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(t.Context()), realtime.StreamMapconvJobs) })
	if _, err := pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash) VALUES
		('dispatcher', 'Rizky', 'dispatcher', 'x'), ('sfty', 'Safety', 'safety', 'x')`); err != nil {
		t.Fatal(err)
	}
	store, tabletToken := authtest.Tablet(t, pool, rdb)
	e := &env{pool: pool, rdb: rdb, dir: t.TempDir(), store: store, tablet: tabletToken}
	e.svc = NewService(pool, rdb, e.dir, NoOverlays{})
	e.tiles = NewTileHandler(e.svc, store)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	RegisterTileRoute(api, e.tiles)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, rdb)))
	RegisterRoutes(api, NewHandler(e.svc), store, auth.RequireTablet(store))
	e.h = httpx.Wrap(mux)
	var err error
	if e.dispatch, err = store.IssueControl(t.Context(), "dispatcher"); err != nil {
		t.Fatal(err)
	}
	if e.safety, err = store.IssueControl(t.Context(), "sfty"); err != nil {
		t.Fatal(err)
	}
	e.rec = redisrec.Attach(rdb)
	return e
}

type req struct {
	method, path string
	cookie       *http.Cookie
	body         io.Reader
	length       int64 // Content-Length when > 0
}

func (e *env) do(t *testing.T, r req) (int, http.Header, []byte) {
	t.Helper()
	body := r.body
	if body == nil {
		body = http.NoBody
	}
	rq := httptest.NewRequestWithContext(t.Context(), r.method, r.path, body)
	if r.length > 0 {
		rq.ContentLength = r.length
		rq.Header.Set("Content-Length", strconv.FormatInt(r.length, 10))
	}
	if r.cookie != nil {
		rq.AddCookie(r.cookie)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, rq)
	return rec.Code, rec.Header(), rec.Body.Bytes()
}

func control(token string) *http.Cookie { return &http.Cookie{Name: auth.CookieControl, Value: token} }

func (e *env) expect(t *testing.T, r req, status int, want string) {
	t.Helper()
	code, _, got := e.do(t, r)
	if code != status || strings.TrimSpace(string(got)) != want {
		t.Errorf("%s %s\n got  %d %s\n want %d %s", r.method, r.path, code, got, status, want)
	}
}

func insert(t *testing.T, pool *pgxpool.Pool, id, status string, active bool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_basemap (id, name, source_name, source_kind, source_bytes,
		parts_total, status, bounds, min_zoom, max_zoom, is_active, created_by, processed_at)
		VALUES ($1, 'tes', 'tes.pdf', 'pdf', 100, 1, $2, ST_MakeEnvelope(116.83, -0.63, 116.86, -0.60, 4326), 14, 18, $3,
		        'admin', '2026-12-01T00:00:00Z')`, id, status, active); err != nil {
		t.Fatal(err)
	}
}

func (e *env) tilesFor(t *testing.T, id string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(e.dir, "tiles"), dirPerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.dir, "tiles", id+".mbtiles"), []byte("x"), filePerm); err != nil {
		t.Fatal(err)
	}
}

// mbtiles writes an MBTiles file with one tile at XYZ z=2 x=1 y=0 (TMS row 3).
func mbtiles(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, q := range []string{
		`CREATE TABLE tiles (zoom_level int, tile_column int, tile_row int, tile_data blob)`,
		`INSERT INTO tiles VALUES (2, 1, 3, ?)`,
	} {
		args := []any{}
		if strings.Contains(q, "?") {
			args = append(args, data)
		}
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
}

func part(size int, first bool) []byte {
	b := make([]byte, size)
	if first {
		copy(b, pdfHead)
	}
	return b
}

func code(err error) apperr.Code {
	var e *apperr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func (e *env) status(t *testing.T, id string) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM site_basemap WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *env) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOutputTypesEncodeLikeJS(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[BasemapListOutput](), reflect.TypeFor[BasemapCreateOutput](), reflect.TypeFor[BasemapPartOutput](),
		reflect.TypeFor[BasemapCompleteOutput](), reflect.TypeFor[BasemapIDOutput](), reflect.TypeFor[SiteMapOutput](),
	} {
		jsjson.CheckType(t, typ)
	}
}

func TestCreateRejectsOver1GB(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.CreateUpload(t.Context(), CreateInput{Name: "Ortho", FileName: "a.pdf", Bytes: 1<<30 + 1}, actor)
	if code(err) != apperr.CodeFileTooBig {
		t.Fatalf("got %v, want FILE_TOO_BIG", err)
	}
}

func TestFirstPartMustBePdfOrTiff(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	u, err := e.svc.CreateUpload(ctx, CreateInput{Name: "Ortho", FileName: "a.pdf", Bytes: 100}, actor)
	if err != nil || u.PartsTotal != 1 {
		t.Fatalf("create: %+v %v", u, err)
	}
	if _, err := e.svc.PutPart(ctx, u.ID, 1, []byte("PK\x03\x04 zip bukan peta")); code(err) != apperr.CodeFileType {
		t.Errorf("zip: %v", err)
	}
	if _, err := e.svc.PutPart(ctx, u.ID, 1, []byte{0x25, 0x50, 0x44}); code(err) != apperr.CodeFileType {
		t.Errorf("short: %v", err)
	}
}

func TestResendReplacesPart(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	u, err := e.svc.CreateUpload(ctx, CreateInput{Name: "Ortho", FileName: "a.pdf", Bytes: PartSize + 10}, actor)
	if err != nil || u.PartsTotal != 2 {
		t.Fatalf("create: %+v %v", u, err)
	}
	if _, err := e.svc.PutPart(ctx, u.ID, 2, part(99, false)); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.PutPart(ctx, u.ID, 2, part(10, false)); err != nil || !slices.Equal(got, []int{2}) {
		t.Fatalf("resend part 2: %v %v", got, err)
	}
	if got, err := e.svc.PutPart(ctx, u.ID, 1, part(PartSize, true)); err != nil || !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("part 1: %v %v", got, err)
	}
	if err := e.svc.CompleteUpload(ctx, u.ID, actor); err != nil {
		t.Fatal(err)
	}
	if s := e.status(t, u.ID); s != StatusQueued {
		t.Errorf("status %s", s)
	}
}

func TestCompleteFailsWhenPartMissing(t *testing.T) {
	e := newEnv(t)
	u, err := e.svc.CreateUpload(t.Context(), CreateInput{Name: "Ortho", FileName: "a.pdf", Bytes: PartSize + 10}, actor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PutPart(t.Context(), u.ID, 1, part(PartSize, true)); err != nil {
		t.Fatal(err)
	}
	e.rec.Reset()
	e.expect(t, req{method: http.MethodPost, path: "/api/site/basemaps/" + u.ID + "/complete", cookie: control(e.dispatch)},
		http.StatusConflict, `{"error":{"missing":[2],"code":"PARTS_MISSING","message":"Potongan file belum lengkap: 2. Kirim ulang potongan itu."}}`)
	if l := e.rec.Lines(); len(l) != 0 {
		t.Errorf("published %q", l)
	}
}

// statusAtXadd records the row status the moment the XADD is sent, from another connection: queued only if committed.
type statusAtXadd struct {
	pool *pgxpool.Pool
	id   string
	mu   sync.Mutex
	seen []string
}

func (*statusAtXadd) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *statusAtXadd) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "xadd") {
			var s string
			_ = h.pool.QueryRow(context.WithoutCancel(ctx), `SELECT status FROM site_basemap WHERE id = $1`, h.id).Scan(&s)
			h.mu.Lock()
			h.seen = append(h.seen, s)
			h.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func (*statusAtXadd) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestCompleteXaddAfterCommit(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	u, err := e.svc.CreateUpload(ctx, CreateInput{Name: "Ortho", FileName: "a.pdf", Bytes: 100}, actor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PutPart(ctx, u.ID, 1, part(100, true)); err != nil {
		t.Fatal(err)
	}
	hook := &statusAtXadd{pool: e.pool, id: u.ID}
	e.rdb.AddHook(hook)
	e.rec.Reset()
	code, _, body := e.do(t, req{method: http.MethodPost, path: "/api/site/basemaps/" + u.ID + "/complete", cookie: control(e.dispatch)})
	if want := `{"data":{"id":"` + u.ID + `","status":"queued"}}`; code != http.StatusOK || strings.TrimSpace(string(body)) != want {
		t.Fatalf("complete: %d %s", code, body)
	}
	if !slices.Equal(hook.seen, []string{StatusQueued}) {
		t.Errorf("row status at XADD: %q, want queued (committed)", hook.seen)
	}
	want := []string{
		`XADD mapconv:jobs {"basemapId":"` + u.ID + `"}`,
		`PUBLISH ui:events {"type":"site_changed","data":{"kind":"basemap_status","id":"` + u.ID + `"}}`,
	}
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "uploads", u.ID+".pdf")); err != nil {
		t.Errorf("source file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "uploads", u.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("parts folder still there: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'basemap.upload' AND entity_id = $1 AND entity = 'site_basemap'`, u.ID); n != 1 {
		t.Errorf("audit rows %d", n)
	}
	if n, err := e.rdb.XLen(ctx, realtime.StreamMapconvJobs).Result(); err != nil || n != 1 {
		t.Errorf("stream length %d %v", n, err)
	}
}

// TestMapconvJobContract pins the entry the reused old mapconv container reads (jobs.ts consumeStep): field "d" holds
// JSON {"basemapId":"BM-0001"}. Literals on purpose: a renamed constant on our side must fail here, not pass silently.
func TestMapconvJobContract(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	u, err := e.svc.CreateUpload(ctx, CreateInput{Name: "Ortho", FileName: "a.pdf", Bytes: 100}, actor)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "BM-0001" {
		t.Fatalf("first id %q, want BM-0001 (fresh database)", u.ID)
	}
	if _, err := e.svc.PutPart(ctx, u.ID, 1, part(100, true)); err != nil {
		t.Fatal(err)
	}
	if code, _, body := e.do(t, req{method: http.MethodPost, path: "/api/site/basemaps/BM-0001/complete", cookie: control(e.dispatch)}); code != http.StatusOK {
		t.Fatalf("complete: %d %s", code, body)
	}
	msgs, err := e.rdb.XRange(ctx, "mapconv:jobs", "-", "+").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || !reflect.DeepEqual(msgs[0].Values, map[string]any{"d": `{"basemapId":"BM-0001"}`}) {
		t.Errorf("mapconv:jobs entries %v, want one {d: {\"basemapId\":\"BM-0001\"}}", msgs)
	}
}

func TestDeleteWhileProcessingRefused(t *testing.T) {
	e := newEnv(t)
	insert(t, e.pool, "BM-9001", StatusProcessing, false)
	if err := e.svc.Remove(t.Context(), "BM-9001", actor); code(err) != apperr.CodeBasemapProcessing {
		t.Fatalf("got %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM site_basemap WHERE id = 'BM-9001'`); n != 1 {
		t.Error("row deleted")
	}
}

func TestActivateRequiresReady(t *testing.T) {
	e := newEnv(t)
	insert(t, e.pool, "BM-9001", StatusQueued, false)
	if err := e.svc.Activate(t.Context(), "BM-9001", actor); code(err) != apperr.CodeBasemapNotReady {
		t.Fatalf("got %v", err)
	}
}

func TestOnlyOneActiveBasemap(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	insert(t, e.pool, "BM-9001", StatusReady, false)
	insert(t, e.pool, "BM-9002", StatusReady, false)
	for _, id := range []string{"BM-9001", "BM-9002"} {
		if err := e.svc.Activate(ctx, id, actor); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM site_basemap WHERE is_active AND id = 'BM-9002'`); n != 1 || e.count(t, `SELECT count(*) FROM site_basemap WHERE is_active`) != 1 {
		t.Error("BM-9002 should be the only active map")
	}
	if err := e.svc.Deactivate(ctx, "BM-9002", actor); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM site_basemap WHERE is_active`); n != 0 {
		t.Errorf("active rows %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE entity = 'site_basemap' AND action IN ('basemap.activate', 'basemap.deactivate')`); n != 3 {
		t.Errorf("audit rows %d, want 3", n)
	}
}

func TestDeleteActiveRefused(t *testing.T) {
	e := newEnv(t)
	insert(t, e.pool, "BM-9001", StatusReady, true)
	insert(t, e.pool, "BM-9002", StatusReady, false)
	e.tilesFor(t, "BM-9002")
	if err := e.svc.Remove(t.Context(), "BM-9001", actor); code(err) != apperr.CodeBasemapActive {
		t.Fatalf("got %v", err)
	}
	if err := e.svc.Remove(t.Context(), "BM-9002", actor); err != nil {
		t.Fatal(err)
	}
	if e.count(t, `SELECT count(*) FROM site_basemap WHERE id = 'BM-9002'`) != 0 {
		t.Error("row not deleted")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "tiles", "BM-9002.mbtiles")); !errors.Is(err, os.ErrNotExist) {
		t.Error("tile file not deleted")
	}
	if e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'basemap.delete' AND entity_id = 'BM-9002'`) != 1 {
		t.Error("no audit row")
	}
}

// A GET that writes: the ready row without a tile file becomes failed + MISSING_FILE and site_changed goes out.
func TestListMarksMissing(t *testing.T) {
	e := newEnv(t)
	insert(t, e.pool, "BM-9001", StatusReady, true)
	insert(t, e.pool, "BM-9002", StatusReady, false)
	e.tilesFor(t, "BM-9002")
	e.rec.Reset()
	code, h, body := e.do(t, req{method: http.MethodGet, path: "/api/site/basemaps", cookie: control(e.dispatch)})
	if code != http.StatusOK || h.Get("Cache-Control") != noStore {
		t.Fatalf("list: %d %q %s", code, h.Get("Cache-Control"), body)
	}
	s := string(body)
	for _, want := range []string{
		`"id":"BM-9001","name":"tes","sourceName":"tes.pdf","sourceKind":"pdf","status":"failed","errorCode":"MISSING_FILE"`,
		`"isActive":false,"createdBy":"admin"`,
		`"processedAt":"2026-12-01T00:00:00.000Z","errorMessage":"File peta hilang dari server. Upload ulang file ini.","outsideSite":false`,
		`"id":"BM-9002","name":"tes","sourceName":"tes.pdf","sourceKind":"pdf","status":"ready","errorCode":null,"bounds":[116.83,-0.63,116.86,-0.6],"minZoom":14,"maxZoom":18,"tilesBytes":null,"isActive":false`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("list misses %s\n%s", want, s)
		}
	}
	if got := e.rec.Lines(); !slices.Equal(got, []string{`PUBLISH ui:events {"type":"site_changed","data":{"kind":"basemap"}}`}) {
		t.Errorf("published %q", got)
	}
	if st := e.status(t, "BM-9001"); st != StatusFailed {
		t.Errorf("BM-9001 is %s in the DB", st)
	}
	bm, ov, err := e.svc.SiteMap(t.Context())
	if err != nil || bm != nil || len(ov) != 0 {
		t.Errorf("site map: %+v %v %v", bm, ov, err)
	}
}

func TestSiteMapReturnsActiveBasemap(t *testing.T) {
	e := newEnv(t)
	insert(t, e.pool, "BM-9001", StatusReady, true)
	e.tilesFor(t, "BM-9001")
	want := `{"data":{"basemap":{"id":"BM-9001","version":` + strconv.Itoa(processedAtMs) +
		`,"bounds":[116.83,-0.63,116.86,-0.6],"minZoom":14,"maxZoom":18},"overlays":[]}}`
	e.expect(t, req{method: http.MethodGet, path: "/api/site/map", cookie: control(e.safety)}, http.StatusOK, want)
	e.expect(t, req{method: http.MethodGet, path: "/api/tablet/map", cookie: &http.Cookie{Name: auth.CookieTablet, Value: e.tablet}}, http.StatusOK, want)
}

func TestOutsideSite(t *testing.T) {
	for _, c := range []struct {
		b    []float64
		want bool
	}{
		{nil, false},
		{[]float64{116.83, -0.63, 116.86, -0.6}, false},
		{[]float64{117.5, 0.5, 117.6, 0.6}, true},
		{[]float64{116.0, -0.63, 116.82, -0.6}, false},
		{[]float64{116.0, -0.63, 116.8199, -0.6}, true},
	} {
		if got := Outside(t.Context(), c.b); got != c.want {
			t.Errorf("Outside(%v) = %v", c.b, got)
		}
	}
	mbma := sitestate.WithState(t.Context(), sitestate.State{Profile: "mbma"})
	if Outside(mbma, []float64{122.0, -3.0, 122.1, -2.9}) || !Outside(mbma, []float64{116.83, -0.63, 116.86, -0.6}) {
		t.Error("the box must be the one of the active profile")
	}
}

// failReader fails the test when the handler reads the body.
type failReader struct{ t *testing.T }

func (r failReader) Read([]byte) (int, error) {
	r.t.Error("body read before the size check")
	return 0, io.EOF
}

func TestPartTooBigBeforeBody(t *testing.T) {
	e := newEnv(t)
	u, err := e.svc.CreateUpload(t.Context(), CreateInput{Name: "Ortho", FileName: "a.pdf", Bytes: 100}, actor)
	if err != nil {
		t.Fatal(err)
	}
	e.expect(t, req{
		method: http.MethodPut, path: "/api/site/basemaps/" + u.ID + "/parts/1", cookie: control(e.dispatch),
		body: failReader{t}, length: PartSize + 1,
	},
		http.StatusRequestEntityTooLarge, `{"error":{"code":"PART_TOO_BIG","message":"Potongan file lebih dari 8 MB."}}`)
	// the id and the part number come first
	e.expect(t, req{
		method: http.MethodPut, path: "/api/site/basemaps/x/parts/1", cookie: control(e.dispatch),
		body: failReader{t}, length: PartSize + 1,
	},
		http.StatusBadRequest, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: ID peta dasar tidak valid."}}`)
	e.expect(t, req{
		method: http.MethodPut, path: "/api/site/basemaps/" + u.ID + "/parts/0", cookie: control(e.dispatch),
		body: failReader{t}, length: PartSize + 1,
	},
		http.StatusBadRequest, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Terlalu kecil: diharapkan number menjadi >=1."}}`)
	// an exact 8 MiB part 1 of the right kind is stored
	code, _, body := e.do(t, req{
		method: http.MethodPut, path: "/api/site/basemaps/" + u.ID + "/parts/1", cookie: control(e.dispatch),
		body: bytes.NewReader(part(PartSize, true)), length: PartSize,
	})
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"data":{"received":[1]}}` {
		t.Errorf("8 MiB part: %d %s", code, body)
	}
}

func TestCreateValidation(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ body, want string }{
		{``, `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`},
		{`{}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (name): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{`{"name":"  ","fileName":"a.pdf","bytes":1}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (name): Terlalu kecil: diharapkan string memiliki >=1 karakter."}}`},
		{`{"name":"a","fileName":"a.pdf","bytes":1.5}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (bytes): Input tidak valid: diharapkan int, diterima number."}}`},
		{`{"name":"a","fileName":"a.pdf","bytes":0}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (bytes): Terlalu kecil: diharapkan number menjadi >0."}}`},
		{`{"name":"a","fileName":"a.pdf","bytes":1,"kind":"png"}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (kind): Pilihan tidak valid: diharapkan salah satu dari \"pdf\"|\"tiff\"."}}`},
		{`{"name":"a","fileName":"a.zip","bytes":1}`, `{"error":{"code":"FILE_TYPE","message":"File harus PDF atau GeoTIFF. Pilih file peta yang benar lalu upload lagi."}}`},
	} {
		status := http.StatusBadRequest
		if strings.Contains(c.want, "FILE_TYPE") {
			status = http.StatusUnsupportedMediaType
		}
		e.expect(t, req{method: http.MethodPost, path: "/api/site/basemaps", cookie: control(e.dispatch), body: strings.NewReader(c.body)}, status, c.want)
	}
	code, _, body := e.do(t, req{
		method: http.MethodPost, path: "/api/site/basemaps", cookie: control(e.dispatch),
		body: strings.NewReader(`{"name":" Ortho ","fileName":"x.zip","bytes":8388609,"kind":"tiff"}`),
	})
	if code != http.StatusCreated || strings.TrimSpace(string(body)) != `{"data":{"id":"BM-0001","partSize":8388608,"partsTotal":2}}` {
		t.Errorf("create: %d %s", code, body)
	}
}

// Old requireAccess ran before the id, the part number and the body: 401 without a session, 403 for a role without
// site_editor, never the 400.
func TestAccessSiteMap(t *testing.T) {
	e := newEnv(t)
	writes := []req{
		{method: http.MethodGet, path: "/api/site/basemaps"},
		{method: http.MethodPost, path: "/api/site/basemaps", body: strings.NewReader("{")},
		{method: http.MethodPut, path: "/api/site/basemaps/x/parts/abc", body: strings.NewReader("x")},
		{method: http.MethodPost, path: "/api/site/basemaps/x/complete"},
		{method: http.MethodPost, path: "/api/site/basemaps/x/activate"},
		{method: http.MethodPost, path: "/api/site/basemaps/x/deactivate"},
		{method: http.MethodDelete, path: "/api/site/basemaps/x"},
	}
	for _, r := range writes {
		e.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.cookie = control(e.safety)
		e.expect(t, r, http.StatusForbidden, forbidden)
	}
	e.expect(t, req{method: http.MethodGet, path: "/api/site/map"}, http.StatusUnauthorized, unauthorized)
	e.expect(t, req{method: http.MethodGet, path: "/api/tablet/map"}, http.StatusUnauthorized,
		`{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`)
}

func TestTileRoute(t *testing.T) {
	e := newEnv(t)
	mbtiles(t, filepath.Join(e.dir, "tiles", "BM-9001.mbtiles"), tile)
	tabletCookie := &http.Cookie{Name: auth.CookieTablet, Value: e.tablet}
	code, h, body := e.do(t, req{method: http.MethodGet, path: "/api/map/tiles/BM-9001/2/1/0?v=1733000000000", cookie: tabletCookie})
	if code != http.StatusOK || h.Get("Content-Type") != "image/webp" || h.Get("Cache-Control") != tileCache || !bytes.Equal(body, tile) {
		t.Errorf("tablet tile: %d %v %x", code, h, body)
	}
	if code, _, _ := e.do(t, req{method: http.MethodGet, path: "/api/map/tiles/BM-9001/2/1/0", cookie: control(e.safety)}); code != http.StatusOK {
		t.Errorf("control tile: %d", code)
	}
	for path, want := range map[string]int{
		"/api/map/tiles/BM-9001/2/1/3":  http.StatusNoContent,
		"/api/map/tiles/BM-9999/2/1/0":  http.StatusNotFound,
		"/api/map/tiles/BM-9001/21/0/0": http.StatusNotFound,
		"/api/map/tiles/BM-9001/2/4/0":  http.StatusNotFound,
		"/api/map/tiles/BM-9001/2/1/x":  http.StatusNotFound,
		"/api/map/tiles/BM-9001/02/1/0": http.StatusOK,
		"/api/map/tiles/bm-9001/2/1/0":  http.StatusNotFound,
	} {
		code, h, body := e.do(t, req{method: http.MethodGet, path: path, cookie: tabletCookie})
		if code != want || (want != http.StatusOK && (len(body) != 0 || h.Get("Content-Type") != "")) {
			t.Errorf("%s: %d %q %q, want %d with an empty body", path, code, h.Get("Content-Type"), body, want)
		}
	}
}

func TestTileAuth(t *testing.T) {
	e := newEnv(t)
	mbtiles(t, filepath.Join(e.dir, "tiles", "BM-9001.mbtiles"), tile)
	const path = "/api/map/tiles/BM-9001/2/1/0"
	for _, c := range []*http.Cookie{
		nil,
		{Name: auth.CookieTablet, Value: "palsu"},
		{Name: auth.CookieControl, Value: "%E0"},
		{Name: "fms_lang", Value: "id"},
	} {
		code, _, body := e.do(t, req{method: http.MethodGet, path: path, cookie: c})
		if code != http.StatusUnauthorized || len(body) != 0 {
			t.Errorf("cookie %v: %d %q, want an empty 401", c, code, body)
		}
	}
	// Bearer is not read (cookie only, like the old route).
	rq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	rq.Header.Set("Authorization", "Bearer "+e.dispatch)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, rq)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("bearer: %d", rec.Code)
	}
	// A live session is cached 30 s: revoked inside that window it still loads, after it gets 401 (D-P5-10).
	now := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	e.tiles.now = func() time.Time { return now }
	token, err := e.store.IssueControl(t.Context(), "dispatcher")
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do(t, req{method: http.MethodGet, path: path, cookie: control(token)}); code != http.StatusOK {
		t.Fatalf("live: %d", code)
	}
	if err := e.store.Revoke(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do(t, req{method: http.MethodGet, path: path, cookie: control(token)}); code != http.StatusOK {
		t.Errorf("revoked inside the cache window: %d", code)
	}
	now = now.Add(sessionCacheTTL)
	if code, _, _ := e.do(t, req{method: http.MethodGet, path: path, cookie: control(token)}); code != http.StatusUnauthorized {
		t.Errorf("revoked after the cache window: %d, want 401", code)
	}
	// An inactive user still loads tiles (old: only the cookie seal was checked).
	if _, err := e.pool.Exec(t.Context(), `UPDATE test_account SET is_active = false WHERE id = 'sfty'`); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.do(t, req{method: http.MethodGet, path: path, cookie: control(e.safety)}); code != http.StatusOK {
		t.Errorf("inactive user: %d", code)
	}
}

func TestReadTileFlipsRowAndReopensReplacedFile(t *testing.T) {
	dir := t.TempDir()
	tl := newTiles(storage{dir: dir})
	ctx := t.Context()
	mbtiles(t, filepath.Join(dir, "tiles", "BM-9001.mbtiles"), tile)
	if got, err := tl.Read(ctx, "BM-9001", 2, 1, 0); err != nil || !bytes.Equal(got, tile) {
		t.Fatalf("z2 x1 y0: %x %v", got, err)
	}
	if got, err := tl.Read(ctx, "BM-9001", 2, 1, 3); err != nil || got != nil {
		t.Errorf("z2 x1 y3: %x %v", got, err)
	}
	if got, err := tl.Read(ctx, "BM-9999", 2, 1, 0); err != nil || got != nil {
		t.Errorf("missing file: %x %v", got, err)
	}
	other := []byte{0x52, 0x49, 0x46, 0x46, 9, 9, 9}
	tmp := filepath.Join(dir, "BM-9001.new")
	mbtiles(t, tmp, other)
	if err := os.Rename(tmp, filepath.Join(dir, "tiles", "BM-9001.mbtiles")); err != nil {
		t.Fatal(err)
	}
	if got, err := tl.Read(ctx, "BM-9001", 2, 1, 0); err != nil || !bytes.Equal(got, other) {
		t.Errorf("after replace: %x %v", got, err)
	}
	tl.Close("BM-9001")
	if len(tl.open) != 0 {
		t.Errorf("open after Close: %d", len(tl.open))
	}
}

func TestOpenTilesLimit(t *testing.T) {
	dir := t.TempDir()
	tl := newTiles(storage{dir: dir})
	for i := range maxOpenTiles + 2 {
		id := "BM-" + strconv.Itoa(9001+i)
		mbtiles(t, filepath.Join(dir, "tiles", id+".mbtiles"), tile)
		if _, err := tl.Read(t.Context(), id, 2, 1, 0); err != nil {
			t.Fatal(err)
		}
		if i == maxOpenTiles-1 { // BM-9001 used again while all 8 are open: BM-9002 becomes the oldest
			if _, err := tl.Read(t.Context(), "BM-9001", 2, 1, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(tl.open) != maxOpenTiles || len(tl.order) != maxOpenTiles {
		t.Fatalf("open %d, order %d, want %d", len(tl.open), len(tl.order), maxOpenTiles)
	}
	for _, gone := range []string{"BM-9002", "BM-9003"} {
		if _, ok := tl.open[gone]; ok {
			t.Errorf("%s should be closed (least recently used)", gone)
		}
	}
	if _, ok := tl.open["BM-9001"]; !ok {
		t.Error("BM-9001 was used again and should stay open")
	}
	// a file deleted from disk closes its handle
	if err := os.Remove(filepath.Join(dir, "tiles", "BM-9010.mbtiles")); err != nil {
		t.Fatal(err)
	}
	if tl.Exists("BM-9010") {
		t.Error("deleted file exists")
	}
	if _, ok := tl.open["BM-9010"]; ok {
		t.Error("handle of a deleted file stays open")
	}
}

// A handle closed between conn and the query (eviction, delete) is retried once, not a 500.
func TestReadRetriesClosedHandle(t *testing.T) {
	dir := t.TempDir()
	tl := newTiles(storage{dir: dir})
	mbtiles(t, filepath.Join(dir, "tiles", "BM-9001.mbtiles"), tile)
	closes := 0
	tl.afterConn = func() {
		if closes == 0 {
			closes++
			tl.Close("BM-9001")
		}
	}
	got, err := tl.Read(t.Context(), "BM-9001", 2, 1, 0)
	if err != nil || len(got) == 0 {
		t.Fatalf("read after close = %d bytes, %v; want the tile", len(got), err)
	}
	if db := tl.open["BM-9001"].db; db == nil || db.Stats().MaxOpenConnections != maxConnsPerFile {
		t.Errorf("reopened handle missing or without the %d connection cap", maxConnsPerFile)
	}
}
