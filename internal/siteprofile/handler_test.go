package siteprofile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	statusBody       = `{"active":"bka","profiles":[` +
		`{"id":"bka","siteName":"Site Bukit Arang","region":"Kutai Kartanegara, Kalimantan Timur","timezone":"Asia/Makassar","tzLabel":"WITA","commodity":"Batubara"},` +
		`{"id":"wbn","siteName":"Site Tofu - BLB (WBN)","region":"Halmahera Tengah, Maluku Utara","timezone":"Asia/Jayapura","tzLabel":"WIT","commodity":"Nikel laterit (WBN)"}]`
)

type env struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	svc  *Service
	h    http.Handler
	tok  map[string]string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	rdb.Del(t.Context(), realtime.KeySiteProfileJob)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(t.Context()), realtime.KeySiteProfileJob) })
	for _, role := range []string{"developer", "admin", "dispatcher", "manager"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO app_user (id, full_name, role, password_hash, is_active) VALUES ($1, $1, $1, 'x', true)`, role); err != nil {
			t.Fatal(err)
		}
	}
	provider := sitestate.NewProvider(pool, rdb)
	svc := NewService(pool, rdb)
	store := auth.NewStore(pool, rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(provider))
	RegisterRoutes(api, NewHandler(svc), auth.RequireRole(store, access.RoleDeveloper))
	e := &env{pool: pool, rdb: rdb, svc: svc, h: httpx.Wrap(mux), tok: map[string]string{}}
	for _, u := range []string{"developer", "admin", "dispatcher", "manager"} {
		tok, err := store.IssueControl(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		e.tok[u] = tok
	}
	return e
}

func (e *env) do(t *testing.T, method, path, user, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if user != "" {
		req.Header.Set("Cookie", auth.CookieControl+"="+e.tok[user])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func wantBody(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != want {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, want)
	}
}

func (e *env) job(t *testing.T) string {
	t.Helper()
	v, err := e.rdb.Get(t.Context(), realtime.KeySiteProfileJob).Result()
	if err != nil && err != redis.Nil {
		t.Fatal(err)
	}
	return v
}

// listen is a worker that only listens: the command channel gets a receiver, and what arrives is returned.
func listen(t *testing.T, rdb *redis.Client) <-chan string {
	t.Helper()
	sub := rdb.Subscribe(t.Context(), realtime.ChannelWorkerCommand)
	t.Cleanup(func() { _ = sub.Close() })
	if _, err := sub.Receive(t.Context()); err != nil {
		t.Fatal(err)
	}
	out := make(chan string, 4)
	go func() {
		for m := range sub.Channel() {
			out <- m.Payload
		}
	}()
	return out
}

const switchWBN = `{"profile":"wbn"}`

// Only the developer role: admin (menu access) and every other role are refused before the body is read, GET and POST
// (site-profile.controller.test.ts).
func TestSiteProfileDeveloperOnly(t *testing.T) {
	e := newEnv(t)
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		wantBody(t, e.do(t, m, "/api/settings/site-profile", "", `{`), http.StatusUnauthorized, wantUnauthorized)
		for _, role := range []string{"admin", "dispatcher", "manager"} {
			wantBody(t, e.do(t, m, "/api/settings/site-profile", role, `{`), http.StatusForbidden, wantForbidden)
		}
	}
	if got := e.job(t); got != "" {
		t.Errorf("a refused request touched the job: %s", got)
	}
	wantBody(t, e.do(t, http.MethodGet, "/api/settings/site-profile", "developer", ""), http.StatusOK, `{"data":`+statusBody+`,"job":null}}`)
}

// The developer asks for a switch: 202 with the new status, the job queued in Redis and the command sent to the worker
// (D-P5-6: the harness is the only receiver there).
func TestSiteProfileSwitchQueues(t *testing.T) {
	e := newEnv(t)
	cmds := listen(t, e.rdb)
	rec := e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", switchWBN)
	job := e.job(t)
	if rec.Code != http.StatusAccepted || !strings.HasPrefix(job, `{"state":"queued","profile":"wbn","from":"bka","actor":"developer","step":"queued","message":null,"requestedAt":"20`) ||
		!strings.HasSuffix(job, `Z","finishedAt":null}`) {
		t.Fatalf("status %d, job %s, body %s", rec.Code, job, rec.Body)
	}
	if want := `{"data":` + statusBody + `,"job":` + job + `}}`; strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("body\n got  %s\n want %s", rec.Body, want)
	}
	if got, want := recv(t, cmds), `{"cmd":"site_profile_switch","profile":"wbn","actor":"developer"}`; got != want {
		t.Errorf("command %s, want %s", got, want)
	}
}

// "profil tidak dikenal ditolak", and the profile that is active already is a 409 (also checked before a busy job).
func TestSiteProfileSwitchValidation(t *testing.T) {
	e := newEnv(t)
	const pre = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (profile): `
	const options = `Pilihan tidak valid: diharapkan salah satu dari \"bka\"|\"wbn\".`
	for _, body := range []string{`{"profile":"xyz"}`, `{}`, `{"profile":5}`, `{"profile":null}`} {
		wantBody(t, e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", body), http.StatusBadRequest, pre+options+`"}}`)
	}
	wantBody(t, e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", `[]`), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan object, diterima array."}}`)
	e.rdb.Set(t.Context(), realtime.KeySiteProfileJob, queuedJob(time.Now()), 0)
	wantBody(t, e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", `{"profile":"bka"}`), http.StatusConflict,
		`{"error":{"code":"SITE_PROFILE_ACTIVE","message":"Profil ini sudah aktif. Pilih profil lain."}}`)
}

func queuedJob(requested time.Time) string {
	return `{"state":"queued","profile":"wbn","from":"bka","actor":"developer","step":"queued","message":null,"requestedAt":"` +
		requested.UTC().Format("2006-01-02T15:04:05.000Z") + `","finishedAt":null}`
}

// A switch that is queued or running and younger than 30 minutes blocks a new one (409, the job is not touched); an older
// one is stuck and may be asked again; a finished one does not block.
func TestSiteProfileBusy(t *testing.T) {
	e := newEnv(t)
	cmds := listen(t, e.rdb)
	const busy = `{"error":{"code":"SITE_PROFILE_BUSY","message":"Ganti profil site masih berjalan. Tunggu sampai selesai, lalu coba lagi."}}`
	for _, state := range []string{"queued", "running"} {
		job := strings.Replace(queuedJob(time.Now().Add(-29*time.Minute)), `"state":"queued"`, `"state":"`+state+`"`, 1)
		e.rdb.Set(t.Context(), realtime.KeySiteProfileJob, job, 0)
		wantBody(t, e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", switchWBN), http.StatusConflict, busy)
		if got := e.job(t); got != job {
			t.Errorf("%s: a busy refusal changed the job to %s", state, got)
		}
	}
	for name, job := range map[string]string{
		"stuck":    queuedJob(time.Now().Add(-31 * time.Minute)),
		"done":     strings.Replace(queuedJob(time.Now()), `"state":"queued"`, `"state":"done"`, 1),
		"not json": `queued`,
		"bad time": strings.Replace(queuedJob(time.Now()), `"requestedAt":"2`, `"requestedAt":"x2`, 1),
		"bad step": strings.Replace(queuedJob(time.Now()), `"step":"queued"`, `"step":"later"`, 1),
	} {
		e.rdb.Set(t.Context(), realtime.KeySiteProfileJob, job, 0)
		if rec := e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", switchWBN); rec.Code != http.StatusAccepted {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		recv(t, cmds)
	}
}

// Nobody listens on cmd:worker: 503, and the job is back as it was, or gone when there was none (the data is untouched).
func TestSiteProfileWorkerOffline(t *testing.T) {
	e := newEnv(t)
	const offline = `{"error":{"code":"WORKER_OFFLINE","message":"Worker tidak jalan, profil tidak diganti. Nyalakan worker (make up atau make dev) lalu coba lagi."}}`
	wantBody(t, e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", switchWBN), http.StatusServiceUnavailable, offline)
	if got := e.job(t); got != "" {
		t.Errorf("job after a refused switch: %s, want none", got)
	}
	const done = `{"state":"done","profile":"bka","from":"wbn","actor":"developer","step":"summary","message":null,"requestedAt":"2026-12-01T01:00:00.000Z","finishedAt":"2026-12-01T01:05:00.000Z"}`
	e.rdb.Set(t.Context(), realtime.KeySiteProfileJob, done, 0)
	wantBody(t, e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", switchWBN), http.StatusServiceUnavailable, offline)
	if got := e.job(t); got != done {
		t.Errorf("job after a refused switch:\n got  %s\n want %s", got, done)
	}
	// the old job shows in the status as the worker wrote it
	wantBody(t, e.do(t, http.MethodGet, "/api/settings/site-profile", "developer", ""), http.StatusOK, `{"data":`+statusBody+`,"job":`+done+`}}`)
}

// The profile stored in the database is the active one (written by the seed); a value that is not a profile is bka.
func TestSiteProfileActiveFromDatabase(t *testing.T) {
	e := newEnv(t)
	cmds := listen(t, e.rdb)
	exec := func(q string) {
		t.Helper()
		if _, err := e.pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO site_setting (key, value) VALUES ('site_profile', '{"id":"wbn"}')`)
	wantBody(t, e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", switchWBN), http.StatusConflict,
		`{"error":{"code":"SITE_PROFILE_ACTIVE","message":"Profil ini sudah aktif. Pilih profil lain."}}`)
	if rec := e.do(t, http.MethodGet, "/api/settings/site-profile", "developer", ""); !strings.HasPrefix(rec.Body.String(), `{"data":{"active":"wbn"`) {
		t.Errorf("status: %s", rec.Body)
	}
	exec(`UPDATE site_setting SET value = '{"id":"nope"}' WHERE key = 'site_profile'`)
	if rec := e.do(t, http.MethodPost, "/api/settings/site-profile", "developer", switchWBN); rec.Code != http.StatusAccepted {
		t.Errorf("an unknown stored profile is bka, so wbn is a switch: %d %s", rec.Code, rec.Body)
	}
	recv(t, cmds)
}

// Oracle: layout() of the old service over the embedded file and JSON.stringify of NextResponse.json, run with Node on the
// same two files (size and sha-256 of the text):
//
//	node -e "const fs=require('fs'),c=require('crypto'); for (const p of ['site/site-layout.geojson','profiles/wbn/site/site-layout.geojson']) {
//	  const fc=JSON.parse(fs.readFileSync('internal/siteconfig/data/'+p,'utf8')); const s=JSON.stringify({...fc, features: fc.features.map(f =>
//	  f.geometry?.type==='LinearRing' ? {...f, geometry: {...f.geometry, type:'LineString'}} : f)});
//	  console.log(p, s.length, c.createHash('sha256').update(s).digest('hex')) }"
func TestLayoutMatchesOldOutput(t *testing.T) {
	for _, c := range []struct {
		profile string
		size    int
		sha     string
	}{
		{"bka", 398102, "8cbc5d102f46b35193b2f237044e2a2b0e4aa7366dbd20a2fd90592b2a7bb654"},
		{"wbn", 400178, "d5709b3a9bdb2a41a453c02ad799179095d4c0b42a5b42de8946ecbe91c997e1"},
	} {
		s := NewService(nil, nil)
		got, err := s.Layout(sitestate.WithState(t.Context(), sitestate.State{Profile: c.profile}))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(got)
		if len(got) != c.size || hex.EncodeToString(sum[:]) != c.sha {
			t.Errorf("%s: %d bytes sha %x, want %d bytes sha %s", c.profile, len(got), sum, c.size, c.sha)
		}
		if strings.Contains(string(got), "LinearRing") {
			t.Errorf("%s: a LinearRing is left", c.profile)
		}
	}
}

// The conversion by hand: a LinearRing becomes a LineString in place (its key keeps its position), numbers are written like
// JSON.stringify (70.0 is 70, -0 is 0), the order of keys and the other geometries stay, and a file that is not a
// FeatureCollection is refused (zod's z.literal and z.array).
func TestConvertLayout(t *testing.T) {
	in := `{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","properties":{"z":1,"a":70.0,"n":-0},"geometry":{"coordinates":[[1.50,2e0]],"type":"LinearRing"}},` +
		`{"type":"Feature","properties":null,"geometry":{"type":"Polygon","coordinates":[]}},` +
		`{"type":"Feature","properties":{},"geometry":null},{"type":"Feature"},7,"x",null]}`
	want := `{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","properties":{"z":1,"a":70,"n":0},"geometry":{"coordinates":[[1.5,2]],"type":"LineString"}},` +
		`{"type":"Feature","properties":null,"geometry":{"type":"Polygon","coordinates":[]}},` +
		`{"type":"Feature","properties":{},"geometry":null},{"type":"Feature"},7,"x",null]}`
	got, err := convertLayout([]byte(in))
	if err != nil || string(got) != want {
		t.Errorf("got %s (%v)\nwant %s", got, err, want)
	}
	for _, bad := range []string{`[]`, `{"type":"Feature","features":[]}`, `{"type":"FeatureCollection"}`, `{"type":"FeatureCollection","features":{}}`, `{`} {
		if _, err := convertLayout([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

// GET /api/map/layout needs no session (TestMapLayoutPublic): the answer is the raw GeoJSON, not { data }, cached 5
// minutes by the browser, and the site profile of the request state picks the file.
func TestMapLayoutPublic(t *testing.T) {
	e := newEnv(t)
	rec := e.do(t, http.MethodGet, "/api/map/layout", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" ||
		rec.Header().Get("Cache-Control") != "private, max-age=300" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	if !strings.HasPrefix(rec.Body.String(), `{"type":"FeatureCollection","features":[`) || len(rec.Body.Bytes()) != 398102 {
		t.Errorf("body of %d bytes starts %.60s", rec.Body.Len(), rec.Body)
	}
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO site_setting (key, value) VALUES ('site_profile', '{"id":"wbn"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rdb.Incr(t.Context(), realtime.KeyShiftScheduleVersion).Result(); err != nil { // like a seed: the state reloads
		t.Fatal(err)
	}
	t.Cleanup(func() { e.rdb.Del(context.WithoutCancel(t.Context()), realtime.KeyShiftScheduleVersion) })
	rec = e.do(t, http.MethodGet, "/api/map/layout", "", "")
	if rec.Code != http.StatusOK || rec.Body.Len() != 400178 {
		t.Errorf("wbn: %d with %d bytes, want 400178", rec.Code, rec.Body.Len())
	}
}

// recv waits for the next command on cmd:worker, so a missing command fails the test instead of hanging it.
func recv(t *testing.T, cmds <-chan string) string {
	t.Helper()
	select {
	case c := <-cmds:
		return c
	case <-time.After(3 * time.Second):
		t.Fatal("the worker got no command")
		return ""
	}
}
