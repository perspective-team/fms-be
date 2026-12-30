package unitcontrol

// Port of M:unit-control/unit-control.service.test.ts (one subtest per `it`) through the HTTP routes, plus the schemas and
// access. unitMaxHm of the last case belongs to package tablet.

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/seed/seedtest"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/tablet"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
	"github.com/perspective-team/fms-be/internal/zodx"
)

const (
	dt       = "DT-103"
	now      = "2020-03-02T05:00:00.000Z"
	liveKey  = "live:unit:" + dt
	expected = "tablet:expected:" + dt
)

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	h     http.Handler
	token map[string]string
	a, b  string // two active operators
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	f, err := os.Open("../../db/fixtures/bka.sql.gz")
	must(t, err)
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	must(t, err)
	_, err = seed.Load(t.Context(), migratetest.SiteAdmin(t, pool), gz, time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC))
	must(t, err)
	seedtest.Accounts(t, pool)
	e := &env{pool: pool, rdb: testenv.Redis(t), token: map[string]string{}}
	ctx := context.WithoutCancel(t.Context())
	clear := func() { e.rdb.Del(ctx, "evt:ops", "sim:clock", liveKey, expected) }
	clear()
	t.Cleanup(clear)
	e.rdb.HSet(ctx, "sim:clock", "simTime", now)
	e.rec = redisrec.Attach(e.rdb)
	store := authtest.Store(t, pool, e.rdb)
	for _, role := range []string{"admin", "dispatcher", "safety", "owner"} {
		id := "t-" + role
		e.exec(t, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ($1, $1, $2, 'x')`, id, role)
		e.token[role], err = authtest.IssueControl(ctx, store, id)
		must(t, err)
	}
	bds := breakdown.NewService(pool, e.rdb)
	tablets := tablet.NewService(pool, e.rdb, store, bds, operator.NewService(pool), road.NewGraphCache(pool))
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, e.rdb)))
	RegisterRoutes(api, NewHandler(NewService(pool, e.rdb, tablets, chat.NewService(pool, e.rdb), bds.OpenForUnit)), store)
	e.h = httpx.Wrap(mux)
	rows, err := pool.Query(t.Context(), `SELECT id FROM operator WHERE is_active ORDER BY id LIMIT 2`)
	must(t, err)
	for _, dst := range []*string{&e.a, &e.b} {
		if !rows.Next() || rows.Scan(dst) != nil {
			t.Fatal("no operators")
		}
	}
	rows.Close()
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// reset is the run() of the old test: no open breakdown or session, the unit with or without a tablet.
func (e *env) reset(t *testing.T, hasTablet bool) {
	t.Helper()
	e.exec(t, `DELETE FROM breakdown WHERE unit_id = $1 AND status <> 'resolved'`, dt)
	e.exec(t, `UPDATE operator_session SET logout_at = login_at WHERE logout_at IS NULL`)
	e.exec(t, `UPDATE unit SET devices = $2, hm_offset = 0 WHERE id = $1`, dt, map[bool]string{true: `{"tablet":"TAB-1"}`, false: `{}`}[hasTablet])
	e.rdb.Del(t.Context(), liveKey, expected)
	e.rec.Reset()
}

func (e *env) live(t *testing.T, fields string) {
	t.Helper()
	must(t, e.rdb.Set(t.Context(), liveKey, `{"id":"DT-103",`+fields+`}`, 0).Err())
}

func (e *env) session(t *testing.T, unit, operatorID, source string) int64 {
	t.Helper()
	var id int64
	must(t, e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, source)
		VALUES ($1, $2, '2020-03-02', 'DS', $3, $4) RETURNING id`, unit, operatorID, now, source).Scan(&id))
	return id
}

func (e *env) text(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s string
	must(t, e.pool.QueryRow(t.Context(), q, args...).Scan(&s))
	return s
}

func (e *env) do(t *testing.T, role, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.Header.Set("Authorization", "Bearer "+e.token[role])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w.Code, strings.TrimSpace(w.Body.String())
}

// want posts as the admin (who has both keys).
func (e *env) want(t *testing.T, action, body string, status int, part string) {
	t.Helper()
	if code, got := e.do(t, "admin", "/api/units/DT-103/"+action, body); code != status || !strings.Contains(got, part) {
		t.Errorf("%s %s\n got %d %s\nwant %d %s", action, body, code, got, status, part)
	}
}

func (e *env) published(sub string) bool {
	return strings.Contains(strings.Join(e.rec.Lines(), "\n"), sub)
}

func (e *env) audit(t *testing.T, action string) string {
	t.Helper()
	return e.text(t, `SELECT data::text FROM audit_log WHERE action = $1 AND entity = 'unit' AND entity_id = 'DT-103' ORDER BY id DESC LIMIT 1`, action)
}

func TestUnitControl(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name   string
		tablet bool
		fn     func(*testing.T, *env)
	}{
		{"standby", false, standby},
		{"operating refused", true, operatingRefused},
		{"operating after the P2H", true, operatingAfterP2H},
		{"operator of a tablet unit", true, tabletOperator},
		{"first operator of a tablet unit", true, firstOperator},
		{"operator of a simulated unit", false, simOperator},
		{"hm", false, hm},
		{"hm goes down", true, hmDown},
		{"access", true, roles},
	} {
		t.Run(c.name, func(t *testing.T) {
			e.reset(t, c.tablet)
			c.fn(t, e)
		})
	}
}

func standby(t *testing.T, e *env) {
	e.live(t, `"st":"operating","rs":null,"loggedIn":true`)
	e.want(t, "status", `{"status":"delay","reasonCode":"S06"}`, 400, "Alasan tidak cocok dengan status yang dipilih.")
	e.want(t, "status", `{"status":"standby","reasonCode":"S06","note":" antre "}`, 200, `{"data":{"status":"standby","reasonCode":"S06"}}`)
	lines := e.rec.Lines()
	event := regexp.MustCompile(`^XADD evt:ops \{"ts":"2020-03-02T05:00:00.000Z","actor":"t-admin","type":"status_set","unitId":"DT-103","status":"standby","reasonCode":"S06","source":"dispatcher","eventId":"[0-9a-f-]{36}"\}$`)
	if len(lines) < 3 || !event.MatchString(lines[0]) || lines[1] != `PUBLISH cmd:sim {"cmd":"set_status","unitId":"DT-103","status":"standby","reasonCode":"S06"}` {
		t.Errorf("published %v", lines)
	}
	name := e.text(t, `SELECT name FROM delay_code WHERE code = 'S06'`)
	if got := e.text(t, `SELECT body FROM message ORDER BY id DESC LIMIT 1`); got != "Status unit diubah control room menjadi Standby, "+name+". Catatan: antre" {
		t.Errorf("message %q", got)
	}
	if got := e.audit(t, "unit_status_set"); got != `{"to": {"status": "standby", "reasonCode": "S06"}, "from": {"status": "operating", "reasonCode": null}, "reason": "antre"}` {
		t.Errorf("audit %s", got)
	}
	e.live(t, `"st":"standby","rs":"S06"`)
	e.want(t, "status", `{"status":"standby","reasonCode":"S06"}`, 409, "Status unit ini sudah sama.")
}

func operatingRefused(t *testing.T, e *env) {
	operate := func(part string) {
		t.Helper()
		e.want(t, "status", `{"status":"operating","note":"sudah siap"}`, 409, part)
	}
	e.live(t, `"st":"standby","rs":"S06"`)
	operate("Belum ada operator yang login di unit ini.")
	e.session(t, dt, e.a, "tablet")
	operate("P2H")
	e.exec(t, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at) VALUES ('DT-103', 'B01', 'dispatcher', 'reported', $1)`, now)
	operate("Unit masih breakdown.")
	if e.published("status_set") {
		t.Errorf("published %v", e.rec.Lines())
	}
}

func operatingAfterP2H(t *testing.T, e *env) {
	id := e.session(t, dt, e.a, "tablet")
	e.exec(t, `UPDATE operator_session SET p2h = '{"at":"2020-03-02T05:00:00.000Z","failed":[],"warnings":[]}' WHERE id = $1`, id)
	e.want(t, "status", `{"status":"operating"}`, 200, `{"data":{"status":"operating","reasonCode":null}}`)
	if got := e.audit(t, "unit_status_set"); !strings.Contains(got, `"from": {"status": null, "reasonCode": null}`) {
		t.Errorf("audit without live state %s", got)
	}
}

func tabletOperator(t *testing.T, e *env) {
	id := e.session(t, dt, e.a, "tablet")
	e.want(t, "operator", `{"operatorId":"`+e.a+`","reason":"tukar"}`, 409, "sudah login di unit ini.")
	e.want(t, "operator", `{"operatorId":"OPR-NONE"}`, 400, "Operator ini tidak aktif.")
	e.want(t, "operator", `{"operatorId":"`+e.b+`","reason":"tukar shift"}`, 200, `{"data":{"waitingLogin":true}}`)
	if got := e.text(t, `SELECT end_reason || ' ' || (logout_at = $2::timestamptz) FROM operator_session WHERE id = $1`, id, now); got != "replaced true" {
		t.Errorf("old session %s", got)
	}
	if got := e.rdb.Get(t.Context(), expected).Val(); got != e.b {
		t.Errorf("expected operator %q", got)
	}
	if ttl := e.rdb.TTL(t.Context(), expected).Val(); ttl < 11*time.Hour || ttl > 12*time.Hour {
		t.Errorf("ttl %v", ttl)
	}
	if !e.published(`"hold":true`) || !e.published(`"reasonCode":"S07"`) {
		t.Errorf("the unit is not held: %v", e.rec.Lines())
	}
	if got := e.audit(t, "unit_operator_set"); got != fmt.Sprintf(`{"to": %q, "from": %q, "reason": "tukar shift"}`, e.b, e.a) {
		t.Errorf("audit %s", got)
	}
}

func firstOperator(t *testing.T, e *env) {
	e.want(t, "operator", `{"operatorId":"`+e.b+`"}`, 200, `{"data":{"waitingLogin":true}}`)
	if !e.published("operator_changed") || e.published(`"hold":true`) {
		t.Errorf("published %v", e.rec.Lines())
	}
	if got := e.audit(t, "unit_operator_set"); got != fmt.Sprintf(`{"to": %q, "from": null, "reason": null}`, e.b) {
		t.Errorf("audit %s", got)
	}
}

func simOperator(t *testing.T, e *env) {
	swap := func(status int, part string) {
		t.Helper()
		e.want(t, "operator", `{"operatorId":"`+e.b+`","reason":"tukar shift"}`, status, part)
	}
	swap(409, "Unit ini tidak punya tablet.")
	e.session(t, dt, e.a, "sim")
	elsewhere := e.session(t, "DT-104", e.b, "sim")
	swap(409, "DT-104")
	e.exec(t, `UPDATE operator_session SET source = 'tablet' WHERE id = $1`, elsewhere)
	swap(409, "DT-104")
	e.exec(t, `UPDATE operator_session SET logout_at = login_at WHERE id = $1`, elsewhere)
	must(t, e.rdb.Set(t.Context(), expected, "x", 0).Err())
	swap(200, `{"data":{"waitingLogin":false}}`)
	if !e.published(`"type":"sim_operator_session","unitId":"DT-103","operatorId":"` + e.b + `","action":"login"`) {
		t.Errorf("published %v", e.rec.Lines())
	}
	if e.rdb.Exists(t.Context(), expected).Val() != 0 {
		t.Error("the earlier choice stays")
	}
}

func hm(t *testing.T, e *env) {
	e.want(t, "hm", `{"hm":120,"reason":"cek panel"}`, 409, "Unit ini belum mengirim HM.")
	e.live(t, `"hm":100.4`)
	e.want(t, "hm", `{"hm":100.44}`, 409, "HM sudah sama.")
	e.want(t, "hm", `{"hm":120,"reason":"cek panel"}`, 200, `{"data":{"hm":120}}`)
	if got := e.text(t, `SELECT hm_offset || ' ' || hm_set || ' ' || (hm_set_at = $1::timestamptz) FROM unit WHERE id = 'DT-103'`, now); got != "19.6 120.0 true" {
		t.Errorf("unit %s", got)
	}
	if !e.published(`"type":"units_changed","unitId":"DT-103"`) || !e.published(`{"type":"site_changed","data":{"kind":"cutover"}}`) {
		t.Errorf("published %v", e.rec.Lines())
	}
	if got := e.audit(t, "unit_hm_set"); got != `{"to": 120, "from": 100.4, "reason": "cek panel"}` {
		t.Errorf("audit %s", got)
	}
	e.want(t, "hm", `{"hm":1000000}`, 400, "(hm)")
	e.want(t, "hm", `{"hm":"NaN"}`, 400, "(hm)")
}

func hmDown(t *testing.T, e *env) {
	id := e.session(t, dt, e.b, "tablet")
	e.exec(t, `UPDATE operator_session SET hm_login = 5298 WHERE id = $1`, id)
	e.live(t, `"hm":5300`)
	e.want(t, "hm", `{"hm":5100}`, 200, "")
	if got := e.text(t, `SELECT hm_login::text FROM operator_session WHERE id = $1`, id); got != "5098.0" {
		t.Errorf("hm login %s", got)
	}
}

func roles(t *testing.T, e *env) {
	for _, c := range []struct {
		role, action string
		want         int
	}{
		{"", "status", 401},
		{"", "operator", 401},
		{"", "hm", 401},
		{"safety", "status", 403},
		{"safety", "operator", 403},
		{"safety", "hm", 403},
		{"owner", "status", 403},
		{"owner", "operator", 403},
		{"owner", "hm", 403},
		{"dispatcher", "status", 400},
		{"dispatcher", "operator", 400},
		{"dispatcher", "hm", 400},
	} {
		if code, b := e.do(t, c.role, "/api/units/DT-103/"+c.action, "{}"); code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.role, c.action, code, b, c.want)
		}
	}
	if code, b := e.do(t, "admin", "/api/units/dt'/hm", "{"); code != 400 || !strings.Contains(b, "Data yang dikirim tidak valid: Kode unit tidak valid.") {
		t.Errorf("unit code %d %s", code, b)
	}
	if code, b := e.do(t, "admin", "/api/units/XX-999/hm", `{"hm":1}`); code != 404 || !strings.Contains(b, "Unit XX-999") {
		t.Errorf("unknown unit %d %s", code, b)
	}
	e.want(t, "hm", "", 400, "Body permintaan bukan JSON yang valid.")
}

// TestSchemasMatchZod: the cases of the old schemas, see internal/cutover/testdata/zod-oracle.mjs.
func TestSchemasMatchZod(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../cutover/testdata/zod.json")
	must(t, err)
	var cases []struct {
		Schema, Body, Where, ID, EN string
		Value                       map[string]any
	}
	must(t, json.Unmarshal(raw, &cases))
	read := map[string]func(*zodx.Reader){
		"setStatus": func(r *zodx.Reader) { readStatus(r) }, "setOperator": func(r *zodx.Reader) { readOperator(r) },
		"setHm": func(r *zodx.Reader) { readHM(r) },
	}
	n := 0
	for _, c := range cases {
		fn, ok := read[c.Schema]
		if !ok {
			continue
		}
		n++
		for _, l := range []struct {
			locale i18n.Locale
			text   string
		}{{i18n.LocaleID, c.ID}, {i18n.LocaleEN, c.EN}} {
			r := zodx.ReadBody(i18n.WithLocale(t.Context(), l.locale), []byte(c.Body))
			fn(r)
			got := ""
			if r.Errs != nil {
				got = r.Errs[0].Error()
			}
			key := strings.Trim(c.Where, " ()")
			if (c.Value != nil) != (r.Errs == nil) || l.text != "CUSTOM" && !strings.HasPrefix(got, l.text) || !strings.Contains(got, key) {
				t.Errorf("%s %s: got %q, want %q%s", c.Schema, c.Body, got, l.text, c.Where)
			}
		}
	}
	if n < 50 {
		t.Errorf("only %d cases", n)
	}
}
