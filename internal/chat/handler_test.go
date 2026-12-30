package chat

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	wantBadConvID    = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Percakapan tidak dikenal."}}`
)

// httpEnv serves the five routes with a real session store; tokens for a dispatcher (has the chat key) and a manager
// (does not).
type httpEnv struct {
	env
	h          http.Handler
	dispatcher string
	manager    string
}

func newHTTPEnv(t *testing.T) httpEnv {
	t.Helper()
	e := newEnv(t)
	seedControl(t, e)
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('manager', 'Hendra', 'manager', 'x')`); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(e.pool, e.rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	RegisterRoutes(api, NewHandler(e.svc), store)
	tok := func(user string) string {
		s, err := store.IssueControl(t.Context(), user)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	return httpEnv{env: e, h: httpx.Wrap(mux), dispatcher: tok(dispatcherID), manager: tok("manager")}
}

func (e httpEnv) do(t *testing.T, method, path, token, body string, en bool) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if en {
		req.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: "en"})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// 401 before 403 before the id before the body, on all five routes (old requireAccess ran before anything was parsed).
func TestAccessChat(t *testing.T) {
	e := newHTTPEnv(t)
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/conversations", ""},
		{http.MethodGet, "/api/conversations/nope/messages", ""},
		{http.MethodPost, "/api/conversations/nope/messages", `{`},
		{http.MethodPost, "/api/conversations/nope/read", ""},
		{http.MethodPost, "/api/broadcast", `{`},
	}
	for _, r := range routes {
		name := r.method + " " + r.path
		if code, got := e.do(t, r.method, r.path, "", r.body, false); code != http.StatusUnauthorized || got != wantUnauthorized {
			t.Errorf("%s without a session: %d %s", name, code, got)
		}
		if code, got := e.do(t, r.method, r.path, "garbage", r.body, false); code != http.StatusUnauthorized || got != wantUnauthorized {
			t.Errorf("%s with a bad token: %d %s", name, code, got)
		}
		if code, got := e.do(t, r.method, r.path, e.manager, r.body, false); code != http.StatusForbidden || got != wantForbidden {
			t.Errorf("%s as manager: %d %s", name, code, got)
		}
	}
}

// After access, the id is checked first (the three routes with {id}), then the body, then the data.
func TestConversationIDChecked(t *testing.T) {
	e := newHTTPEnv(t)
	for _, id := range []string{"nope", "unit:dt-101", "unit:DT101", "unit:DT-101%0A", "broadcast:f1", "broadcast:F1234", "broadcast:", "unit:A-B-C-D-E", "x:all"} {
		for _, r := range []struct{ method, suffix, body string }{
			{http.MethodGet, "/messages", ""}, {http.MethodPost, "/messages", `{`}, {http.MethodPost, "/read", ""},
		} {
			if code, got := e.do(t, r.method, "/api/conversations/"+id+r.suffix, e.dispatcher, r.body, false); code != http.StatusBadRequest || got != wantBadConvID {
				t.Errorf("%s %s%s: %d %s", r.method, id, r.suffix, code, got)
			}
		}
	}
	code, got := e.do(t, http.MethodGet, "/api/conversations/nope/messages", e.dispatcher, "", true)
	if want := `{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Unknown conversation."}}`; code != http.StatusBadRequest || got != want {
		t.Errorf("English: %d %s", code, got)
	}
	// Valid ids in the shapes the regex allows: a unit with a space or a dash, and fleets.
	for _, id := range []string{"unit:DT-101", "unit:DT%20101", "unit:A1-B2-C3-D4", "broadcast:all", "broadcast:F1", "broadcast:F999"} {
		if code, got := e.do(t, http.MethodPost, "/api/conversations/"+id+"/read", e.dispatcher, "", false); code != http.StatusOK {
			t.Errorf("read %s: %d %s", id, code, got)
		}
	}
	// Valid format, unknown record: 404 for the list, {read: 0} for read.
	code, got = e.do(t, http.MethodGet, "/api/conversations/unit:ZZ-999/messages", e.dispatcher, "", false)
	if want := `{"error":{"code":"NOT_FOUND","message":"Percakapan tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`; code != http.StatusNotFound || got != want {
		t.Errorf("unknown conversation: %d %s", code, got)
	}
}

func TestSendAndReadRoutes(t *testing.T) {
	e := newHTTPEnv(t)
	code, got := e.do(t, http.MethodPost, "/api/conversations/unit:DT-101/messages", e.dispatcher, `{"body":"  Merapat  ","clientId":"abcdef0123456789"}`, false)
	want := `{"data":{"id":%d,"conversationId":"unit:DT-101","senderKind":"dispatcher","senderUserId":"dispatcher","senderUnitId":null,"senderName":"Rizky","body":"Merapat","quickCode":null,"createdAt":"2026-12-05T02:00:00.000Z","readAt":null}}`
	var id int64
	if err := e.pool.QueryRow(t.Context(), `SELECT id FROM message`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code != http.StatusCreated || got != strings.Replace(want, "%d", itoa(id), 1) {
		t.Errorf("send: %d %s", code, got)
	}
	// The same clientId again is 201 with the same message.
	if code2, got2 := e.do(t, http.MethodPost, "/api/conversations/unit:DT-101/messages", e.dispatcher, `{"body":"x","clientId":"abcdef0123456789"}`, false); code2 != http.StatusCreated || got2 != got {
		t.Errorf("resend: %d %s", code2, got2)
	}
	// A broadcast conversation: 400 BAD_REQUEST.
	code, got = e.do(t, http.MethodPost, "/api/conversations/broadcast:all/messages", e.dispatcher, `{"body":"x"}`, false)
	if w := `{"error":{"code":"BAD_REQUEST","message":"Untuk semua unit atau satu fleet, pakai Broadcast."}}`; code != http.StatusBadRequest || got != w {
		t.Errorf("send to broadcast: %d %s", code, got)
	}
	// The list: oldest first, wrapped in data.
	code, got = e.do(t, http.MethodGet, "/api/conversations/unit:DT-101/messages", e.dispatcher, "", false)
	if code != http.StatusOK || !strings.HasPrefix(got, `{"data":[{"id":`+itoa(id)+`,`) || !strings.HasSuffix(got, `}]}`) {
		t.Errorf("list: %d %s", code, got)
	}
	// Read by the dispatcher: nothing from the operator yet.
	if code, got = e.do(t, http.MethodPost, "/api/conversations/unit:DT-101/read", e.dispatcher, "", false); code != http.StatusOK || got != `{"data":{"read":0}}` {
		t.Errorf("read: %d %s", code, got)
	}
}

func TestSendRouteBadBody(t *testing.T) {
	e := newHTTPEnv(t)
	// Body problems of the send route (400 VALIDATION).
	for body, msg := range map[string]string{
		`{"body":"   "}`: "Data yang dikirim tidak valid (body): Pesan masih kosong.",
		`{}`:             "Data yang dikirim tidak valid (body): Input tidak valid: diharapkan string, diterima undefined.",
	} {
		code, got := e.do(t, http.MethodPost, "/api/conversations/unit:DT-101/messages", e.dispatcher, body, false)
		if w := `{"error":{"code":"VALIDATION","message":"` + msg + `"}}`; code != http.StatusBadRequest || got != w {
			t.Errorf("body %s: %d %s", body, code, got)
		}
	}
	// No body at all or not JSON: the old parseJson message, 400 BAD_REQUEST.
	for _, body := range []string{"", "{"} {
		code, got := e.do(t, http.MethodPost, "/api/conversations/unit:DT-101/messages", e.dispatcher, body, false)
		if w := `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`; code != http.StatusBadRequest || got != w {
			t.Errorf("body %q: %d %s", body, code, got)
		}
	}
}

func TestBroadcastRoute(t *testing.T) {
	e := newHTTPEnv(t)
	code, got := e.do(t, http.MethodPost, "/api/broadcast", e.dispatcher, `{"body":"Hujan","target":"F1"}`, false)
	if code != http.StatusCreated || !strings.HasPrefix(got, `{"data":{"message":{"id":`) || !strings.HasSuffix(got, `},"recipients":2}}`) {
		t.Errorf("fleet: %d %s", code, got)
	}
	code, got = e.do(t, http.MethodPost, "/api/broadcast", e.dispatcher, `{"body":"Hujan","target":"all"}`, false)
	if code != http.StatusCreated || !strings.HasSuffix(got, `},"recipients":3}}`) {
		t.Errorf("all: %d %s", code, got)
	}
	cases := []struct{ name, body, id, en string }{
		{"missing target", `{"body":"x"}`, "Data yang dikirim tidak valid (target): Input tidak valid.", "The submitted data is not valid (target): Invalid input."},
		{"null target", `{"body":"x","target":null}`, "Data yang dikirim tidak valid (target): Input tidak valid.", "The submitted data is not valid (target): Invalid input."},
		{"number target", `{"body":"x","target":5}`, "Data yang dikirim tidak valid (target): Input tidak valid.", "The submitted data is not valid (target): Invalid input."},
		{"object target", `{"body":"x","target":{}}`, "Data yang dikirim tidak valid (target): Input tidak valid.", "The submitted data is not valid (target): Invalid input."},
		{"lowercase fleet", `{"body":"x","target":"f1"}`, `Data yang dikirim tidak valid (target): String tidak valid: harus sesuai pola /^F\\d{1,3}$/.`, `The submitted data is not valid (target): Invalid string: must match pattern /^F\\d{1,3}$/.`},
		{"long fleet", `{"body":"x","target":"F1234"}`, `Data yang dikirim tidak valid (target): String tidak valid: harus sesuai pola /^F\\d{1,3}$/.`, `The submitted data is not valid (target): Invalid string: must match pattern /^F\\d{1,3}$/.`},
		{"all with a space", `{"body":"x","target":"all "}`, `Data yang dikirim tidak valid (target): String tidak valid: harus sesuai pola /^F\\d{1,3}$/.`, `The submitted data is not valid (target): Invalid string: must match pattern /^F\\d{1,3}$/.`},
		// the body is read before the target
		{"empty body and no target", `{"body":""}`, "Data yang dikirim tidak valid (body): Pesan masih kosong.", "The submitted data is not valid (body): The message is empty."},
		{"too long", `{"body":"` + strings.Repeat("x", 501) + `","target":"all"}`, "Data yang dikirim tidak valid (body): Pesan terlalu panjang, maksimal 500 karakter.", "The submitted data is not valid (body): Message too long, maximum 500 characters."},
	}
	for _, c := range cases {
		for _, en := range []bool{false, true} {
			want := c.id
			if en {
				want = c.en
			}
			code, got := e.do(t, http.MethodPost, "/api/broadcast", e.dispatcher, c.body, en)
			if w := `{"error":{"code":"VALIDATION","message":"` + want + `"}}`; code != http.StatusBadRequest || got != w {
				t.Errorf("%s (en=%v): %d %s\nwant %s", c.name, en, code, got, w)
			}
		}
	}
	// A fleet that has no channel: 404.
	code, got = e.do(t, http.MethodPost, "/api/broadcast", e.dispatcher, `{"body":"x","target":"F99"}`, false)
	if w := `{"error":{"code":"NOT_FOUND","message":"Kanal broadcast tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`; code != http.StatusNotFound || got != w {
		t.Errorf("unknown fleet: %d %s", code, got)
	}
}

func TestConversationsRoute(t *testing.T) {
	e := newHTTPEnv(t)
	code, got := e.do(t, http.MethodGet, "/api/conversations", e.dispatcher, "", false)
	want := `{"data":[` +
		`{"id":"broadcast:F1","kind":"broadcast","unitId":null,"fleetId":"F1","title":"Fleet 1","lastMessageAt":null,"lastBody":null,"lastSenderKind":null,"unread":0},` +
		`{"id":"broadcast:all","kind":"broadcast","unitId":null,"fleetId":null,"title":"Semua unit","lastMessageAt":null,"lastBody":null,"lastSenderKind":null,"unread":0},` +
		`{"id":"unit:DT-101","kind":"unit","unitId":"DT-101","fleetId":null,"title":"DT-101","lastMessageAt":null,"lastBody":null,"lastSenderKind":null,"unread":0}]}`
	if code != http.StatusOK || got != want {
		t.Errorf("conversations: %d %s\nwant %s", code, got, want)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
