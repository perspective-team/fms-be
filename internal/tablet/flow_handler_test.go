package tablet

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// tabletCookie logs Budi in on DT-101 over HTTP and returns the request header that carries the session.
func (e *env) tabletCookie(t *testing.T, h http.Handler) map[string]string {
	t.Helper()
	token := cookieToken(t, do(t, h, call{method: http.MethodPost, path: "/api/tablet/login", body: loginBudi}))
	e.rec.Reset()
	return map[string]string{"Cookie": auth.CookieTablet + "=" + token}
}

func withLang(h map[string]string, lang string) map[string]string {
	return map[string]string{"Cookie": h["Cookie"] + "; " + i18n.LocaleCookie + "=" + lang}
}

// The bodies are checked like the old zod schemas (tablet.schema.ts, chat.schema.ts, dispatch idSchema): first issue,
// "(path)" and the zod text, custom texts through the dictionary.
func TestFlowValidationOverHTTP(t *testing.T) {
	e := flowEnv(t)
	h := e.server()
	id := e.tabletCookie(t, h)
	en := withLang(id, "en")
	const bad = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid`
	const badEN = `{"error":{"code":"VALIDATION","message":"The submitted data is not valid`
	long := strings.Repeat("x", 201)
	for _, c := range []struct {
		path, body string
		header     map[string]string
		want       string
	}{
		// hm is optional since f4298883, null is not: zod's own texts
		{"p2h", `{"items":{},"hm":null}`, id, bad + ` (hm): Input tidak valid: diharapkan number, diterima null."}}`},
		{"p2h", `{"items":{},"hm":-1}`, id, bad + ` (hm): Terlalu kecil: diharapkan number menjadi >=0."}}`},
		{"p2h", `{"items":{},"hm":1000000}`, id, bad + ` (hm): Terlalu besar: diharapkan number menjadi <=999999.9."}}`},
		{"p2h", `{"items":{},"hm":"12"}`, id, bad + ` (hm): Input tidak valid: diharapkan number, diterima string."}}`},
		{"p2h", `{"items":{},"hm":-1}`, en, badEN + ` (hm): Too small: expected number to be >=0."}}`},
		{"p2h", `{"items":{},"hm":1000000}`, en, badEN + ` (hm): Too big: expected number to be <=999999.9."}}`},
		{"p2h", `{"items":{},"hm":"12"}`, en, badEN + ` (hm): Invalid input: expected number, received undefined."}}`},
		{"shift-end", `{"hm":-1}`, id, bad + ` (hm): Terlalu kecil: diharapkan number menjadi >=0."}}`},
		{"shift-end", `{"hm":"12"}`, id, bad + ` (hm): Input tidak valid: diharapkan number, diterima string."}}`},
		{"shift-end", `{"hm":null,"confirmLargeGap":1}`, id, bad + ` (hm): Input tidak valid: diharapkan number, diterima null."}}`},
		{"shift-end", `{"confirmLargeGap":null}`, id, bad + ` (confirmLargeGap): Input tidak valid: diharapkan boolean, diterima null."}}`},
		{"shift-end", `[]`, id, bad + `: Input tidak valid: diharapkan object, diterima array."}}`},
		{"shift-end", `null`, en, badEN + `: Invalid input: expected object, received undefined."}}`},
		{"shift-end", `{"hm":`, id, `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`},
		{"p2h", `{"hm":1}`, id, bad + ` (items): Input tidak valid: diharapkan record, diterima undefined."}}`},
		{"p2h", `{"items":[],"hm":1}`, id, bad + ` (items): Input tidak valid: diharapkan record, diterima array."}}`},
		{"p2h", `{"items":[],"hm":1}`, en, badEN + ` (items): Invalid input: expected record, received undefined."}}`},
		{"messages", `{}`, id, bad + ` (body): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"messages", `{"body":""}`, id, bad + ` (body): Pesan masih kosong."}}`},
		{"p2h", `{"items":{"A-1":true},"hm":1}`, id, bad + ` (items.A-1): Kunci tidak valid di record."}}`},
		{"p2h", `{"items":{"A-1":true},"hm":1}`, en, badEN + ` (items.A-1): Invalid key in record."}}`},
		{"p2h", `{"items":{"a":"ya"},"hm":1}`, id, bad + ` (items.a): Input tidak valid: diharapkan boolean, diterima string."}}`},
		{"p2h", `{"items":{},"reasons":{"a":"` + long + `"},"hm":1}`, id, bad + ` (reasons.a): Terlalu besar: diharapkan string memiliki <=200 karakter."}}`},
		{"p2h", `{"items":{},"hm":1,"note":"` + long + long + `"}`, id, bad + ` (note): Terlalu besar: diharapkan string memiliki <=300 karakter."}}`},
		{
			"fit-check", `{"answers":{"slept6h":true,"medication":false,"problem":false,"ready":true},"honest":false}`, id,
			bad + ` (honest): Centang \"Saya menjawab dengan jujur\" dulu."}}`,
		},
		{
			"fit-check", `{"answers":{"slept6h":true,"medication":false,"problem":false,"ready":true}}`, en,
			badEN + ` (honest): Tick \"I answered honestly\" first."}}`,
		},
		{"fit-check", `{"honest":true}`, id, bad + ` (answers): Input tidak valid: diharapkan object, diterima undefined."}}`},
		{
			"fit-check", `{"answers":{"slept6h":true,"medication":false,"problem":false},"honest":true}`, id,
			bad + ` (answers.ready): Input tidak valid: diharapkan boolean, diterima undefined."}}`,
		},
		{"status", `{"status":"offline","reasonCode":null}`, id, bad + ` (status): Status ini tidak bisa dipilih dari tablet."}}`},
		{
			"status", `{"status":"x","reasonCode":null}`, id,
			bad + ` (status): Pilihan tidak valid: diharapkan salah satu dari \"operating\"|\"delay\"|\"standby\"|\"breakdown\"|\"maintenance\"|\"offline\"."}}`,
		},
		{
			"status", `{"reasonCode":null}`, id,
			bad + ` (status): Pilihan tidak valid: diharapkan salah satu dari \"operating\"|\"delay\"|\"standby\"|\"breakdown\"|\"maintenance\"|\"offline\"."}}`,
		},
		{"status", `{"status":"standby"}`, id, bad + ` (reasonCode): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"status", `{"status":"standby","reasonCode":"X1"}`, id, bad + ` (reasonCode): String tidak valid: harus sesuai pola /^[SDMFRP]\\d{2}$/."}}`},
		{"breakdown", `{}`, id, bad + ` (categoryCode): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{"breakdown", `{"categoryCode":"B01","note":"` + long + long + long + `"}`, id, bad + ` (note): Terlalu besar: diharapkan string memiliki <=500 karakter."}}`},
		{"orders/abc/ack", ``, id, bad + `: Input tidak valid: diharapkan number, diterima NaN."}}`},
		{"orders/0/ack", ``, id, bad + `: Terlalu kecil: diharapkan number menjadi >0."}}`},
		{"orders/1.5/ack", ``, id, bad + `: Input tidak valid: diharapkan int, diterima number."}}`},
		{"orders/1.5/ack", ``, en, badEN + `: Invalid input: expected int, received undefined."}}`},
		{"orders/99999999999999999999/ack", ``, id, bad + `: Terlalu besar: diharapkan number menjadi <=9007199254740991."}}`},
		{"orders/99999999999999999999/ack", ``, en, badEN + `: Too big: expected number to be <=9007199254740991."}}`},
		{"orders/-99999999999999999999/ack", ``, id, bad + `: Terlalu kecil: diharapkan number menjadi >=-9007199254740991."}}`},
	} {
		rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/" + c.path, body: c.body, header: c.header})
		if rec.Code != http.StatusBadRequest || body(rec) != c.want {
			t.Errorf("%s %s:\n got  %d %s\n want 400 %s", c.path, c.body, rec.Code, body(rec), c.want)
		}
	}
	e.noPublish(t)
}

// Every work flow route needs the tablet session first (401 before the body is read).
func TestFlowRoutesNeedSession(t *testing.T) {
	e := flowEnv(t)
	h := e.server()
	want := `{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`
	for _, c := range []call{
		{method: http.MethodPost, path: "/api/tablet/p2h", body: `{`},
		{method: http.MethodPost, path: "/api/tablet/fit-check"},
		{method: http.MethodGet, path: "/api/tablet/shift-summary"},
		{method: http.MethodPost, path: "/api/tablet/shift-end"},
		{method: http.MethodPost, path: "/api/tablet/status"},
		{method: http.MethodPost, path: "/api/tablet/start-work"},
		{method: http.MethodPost, path: "/api/tablet/breakdown"},
		{method: http.MethodPost, path: "/api/tablet/messages"},
		{method: http.MethodPost, path: "/api/tablet/messages/read"},
		{method: http.MethodPost, path: "/api/tablet/orders/abc/ack"},
	} {
		check(t, do(t, h, c), http.StatusUnauthorized, want)
	}
}

// brief: TestShiftEndTwiceUnauthorized over HTTP: the first call closes the session, deletes the cookie and revokes the
// token; the repeat (lost response, double tap) is the old 401 and publishes nothing.
func TestShiftEndTwiceUnauthorizedHTTP(t *testing.T) {
	e := flowEnv(t)
	h := e.server()
	c := e.tabletCookie(t, h)
	rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/shift-end", body: `{"hm":104,"confirmLargeGap":true}`, header: c})
	if rec.Code != http.StatusOK || !strings.HasPrefix(body(rec), `{"data":{"summary":{"workSeconds":0,"statusSeconds":{},"cycles":0,"production":[],"unitKind":"hauler","hmStart":null,"hmEnd":104}}}`) {
		t.Fatalf("%d %s", rec.Code, body(rec))
	}
	if got := rec.Header().Get("Set-Cookie"); got != "fms_tablet=; Path=/; Max-Age=0; HttpOnly; SameSite=lax" {
		t.Errorf("Set-Cookie %q", got)
	}
	e.rec.Reset()
	check(t, do(t, h, call{method: http.MethodPost, path: "/api/tablet/shift-end", body: `{"hm":104}`, header: c}), http.StatusUnauthorized,
		`{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`)
	e.noPublish(t)
}

// shiftEndController reads the body with parseJsonOrEmpty: no body (tablets of 15 Dec), a blank one and `{}` all close the
// session with the system HM.
func TestShiftEndWithoutBodyHTTP(t *testing.T) {
	for _, b := range []string{"", " \n", "{}"} {
		t.Run(fmt.Sprintf("%q", b), func(t *testing.T) {
			e := flowEnv(t)
			h := e.server()
			c := e.tabletCookie(t, h)
			e.liveHM(t, dt101, 104.46)
			check(t, do(t, h, call{method: http.MethodPost, path: "/api/tablet/shift-end", body: b, header: c}), http.StatusOK,
				`{"data":{"summary":{"workSeconds":0,"statusSeconds":{},"cycles":0,"production":[],"unitKind":"hauler","hmStart":null,"hmEnd":104.5}}}`)
		})
	}
}

// The answers of the other routes: status codes (201 for breakdown and messages) and JSON shapes.
func TestFlowAnswersOverHTTP(t *testing.T) {
	e := flowEnv(t)
	exec(t, e.pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-101', 'F1', '2020-03-02T05:00:00Z')`)
	h := e.server()
	c := e.tabletCookie(t, h)
	post := func(path, b string) (int, string) {
		rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/" + path, body: b, header: c})
		return rec.Code, body(rec)
	}
	for _, x := range []struct {
		path, body string
		status     int
		want       string
	}{
		{"p2h", `{"items":{},"reasons":{},"hm":120.5,"note":"  ok  "}`, 200, `{"data":{"ok":true,"failed":[],"warnings":[],"breakdownId":null}}`},
		{"p2h", `{"items":{},"hm":1}`, 200, `{"data":{"ok":true,"failed":[],"warnings":[],"breakdownId":null}}`},
		{
			"fit-check", `{"answers":{"slept6h":true,"medication":true,"problem":false,"ready":true},"honest":true}`, 200,
			`{"data":{"fit":false,"risks":["medication"]}}`,
		},
		{"status", `{"status":"standby","reasonCode":"S12"}`, 200, `{"data":{"status":"standby","reasonCode":"S12"}}`},
		{"start-work", ``, 200, `{"data":{"status":"operating","reasonCode":null,"acknowledgedAt":"2020-03-02T10:00:00.000Z"}}`},
		{"messages/read", ``, 200, `{"data":{"read":0}}`},
		{"orders/99/ack", ``, 404, `{"error":{"code":"NOT_FOUND","message":"Perintah tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`},
	} {
		if code, got := post(x.path, x.body); code != x.status || got != x.want {
			t.Errorf("%s:\n got  %d %s\n want %d %s", x.path, code, got, x.status, x.want)
		}
	}
	var note string
	if err := e.pool.QueryRow(t.Context(), `SELECT p2h->>'note' FROM operator_session WHERE logout_at IS NULL AND unit_id = 'DT-101'`).Scan(&note); err != nil || note != "ok" {
		t.Errorf("note %q %v", note, err)
	}
	code, got := post("messages", `{"body":"  halo  ","clientId":"abcdefgh"}`)
	if code != http.StatusCreated || !strings.Contains(got, `"senderKind":"operator"`) || !strings.Contains(got, `"body":"halo"`) {
		t.Errorf("messages: %d %s", code, got)
	}
	code, got = post("breakdown", `{"categoryCode":"B01","note":" rem "}`)
	if code != http.StatusCreated || !strings.Contains(got, `"categoryCode":"B01"`) || !strings.Contains(got, `"description":"rem"`) {
		t.Errorf("breakdown: %d %s", code, got)
	}

	rec := do(t, h, call{method: http.MethodGet, path: "/api/tablet/shift-summary", header: c})
	want := `{"data":{"summary":{"workSeconds":0,"statusSeconds":{},"cycles":0,"production":[],"unitKind":"hauler","hmStart":120.5,"hmEnd":null},` +
		`"loginAt":"2020-03-02T10:00:00.000Z","endsAt":"2020-03-02T22:00:00.000Z","shiftCode":"NS","shiftName":"Shift Malam","shiftDate":"2020-03-02",` +
		`"hmStart":120.5,"prevHm":null,"liveHm":null,"hmEnd":120.5,"materialNames":{"OB":"Overburden"}}}`
	check(t, rec, http.StatusOK, want)
}

// Success paths of messages/read and orders/{id}/ack over HTTP: the DB changes and the old publishes.
func TestReadAndAckOverHTTP(t *testing.T) {
	e := flowEnv(t)
	h := e.server()
	c := e.tabletCookie(t, h)
	now := iso(at("10:00"))

	var msgID int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO message (conversation_id, sender_kind, body, created_at)
		VALUES ('unit:DT-101', 'dispatcher', 'Merapat', '2020-03-02T09:00:00Z') RETURNING id`).Scan(&msgID); err != nil {
		t.Fatal(err)
	}
	check(t, do(t, h, call{method: http.MethodPost, path: "/api/tablet/messages/read", header: c}), http.StatusOK, `{"data":{"read":1}}`)
	var readAt *time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT read_at FROM message WHERE id = $1`, msgID).Scan(&readAt); err != nil || readAt == nil || !readAt.Equal(at("10:00")) {
		t.Errorf("read_at %v %v", readAt, err)
	}
	read := fmt.Sprintf(`{"type":"message","data":{"kind":"read","conversationId":"unit:DT-101","ids":[%d],"readAt":%q,"reader":"operator"}}`, msgID, now)
	if got, want := e.rec.Lines(), []string{"PUBLISH ui:events " + read, "PUBLISH ui:unit:DT-101 " + read}; !slices.Equal(got, want) {
		t.Errorf("read published\n got  %q\n want %q", got, want)
	}

	e.rec.Reset()
	var orderID int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO dispatch_order (unit_id, kind, target, status, created_at)
		VALUES ('DT-101', 'refuel', '{}', 'sent', '2020-03-02T09:00:00Z') RETURNING id`).Scan(&orderID); err != nil {
		t.Fatal(err)
	}
	check(t, do(t, h, call{method: http.MethodPost, path: fmt.Sprintf("/api/tablet/orders/%d/ack", orderID), header: c}), http.StatusOK,
		fmt.Sprintf(`{"data":{"id":%d,"status":"acknowledged"}}`, orderID))
	want := []string{
		fmt.Sprintf(`XADD evt:ops {"ts":%q,"actor":"OPR-1001","type":"order_acked","unitId":"DT-101","orderId":%d}`, now, orderID),
		fmt.Sprintf(`PUBLISH cmd:sim {"cmd":"order","unitId":"DT-101","kind":"refuel","orderId":%d,"fleetId":null,"reasonCode":null,"execute":true}`, orderID),
	}
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("ack published\n got  %q\n want %q", got, want)
	}
	// the dispatch worker sets status and acknowledged_at from order_acked; the route itself only publishes
	var status string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM dispatch_order WHERE id = $1`, orderID).Scan(&status); err != nil || status != "sent" {
		t.Errorf("order status %q %v (the worker acks it, not the route)", status, err)
	}
}

func TestFlowResponseTypesEncodeLikeJS(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[P2HOutput](), reflect.TypeFor[FitCheckOutput](), reflect.TypeFor[ShiftSummaryOutput](),
		reflect.TypeFor[ShiftEndOutput](), reflect.TypeFor[StatusOutput](), reflect.TypeFor[StartWorkOutput](),
		reflect.TypeFor[BreakdownOutput](), reflect.TypeFor[MessageOutput](), reflect.TypeFor[ReadOutput](), reflect.TypeFor[AckOutput](),
	} {
		jsjson.CheckType(t, typ)
	}
}
