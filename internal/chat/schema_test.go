package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

type echoIn struct{ Body SendInput }

type echoOut struct {
	Body struct {
		Data SendInput `json:"data"`
	}
}

func newEcho() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	huma.Register(api, huma.Operation{Method: http.MethodPost, Path: "/send", DefaultStatus: http.StatusCreated},
		func(_ context.Context, in *echoIn) (*echoOut, error) {
			out := &echoOut{}
			out.Body.Data = in.Body
			return out, nil
		})
	return httpx.Wrap(mux)
}

func post(t *testing.T, h http.Handler, body string, en bool) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if en {
		req.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: "en"})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// Port of sendMessageSchema (M:chat/chat.schema.ts): trim, then 1 to 500 characters, no braces, quickCode and clientId patterns.
func TestSendInputRules(t *testing.T) {
	long := strings.Repeat("ä", 501)
	cases := []struct {
		name, body, msgID, msgEN string // msgID empty: accepted
	}{
		{
			"empty after trim", `{"body":"   "}`,
			"Data yang dikirim tidak valid (body): Pesan masih kosong.", "The submitted data is not valid (body): The message is empty.",
		},
		{
			"too long", `{"body":"` + long + `"}`,
			"Data yang dikirim tidak valid (body): Pesan terlalu panjang, maksimal 500 karakter.", "The submitted data is not valid (body): Message too long, maximum 500 characters.",
		},
		{
			"template braces", `{"body":"Pindah ke {loader}"}`,
			"Data yang dikirim tidak valid (body): Masih ada isian template yang belum diganti, contoh {loader}.", "The submitted data is not valid (body): Some template fields are not filled in yet, for example {loader}.",
		},
		{
			"quick code pattern", `{"body":"x","quickCode":"q1"}`,
			`Data yang dikirim tidak valid (quickCode): String tidak valid: harus sesuai pola /^[A-Z]{1,2}\d{2}$/.`, `The submitted data is not valid (quickCode): Invalid string: must match pattern /^[A-Z]{1,2}\d{2}$/.`,
		},
		{
			"client id pattern", `{"body":"x","clientId":"short"}`,
			`Data yang dikirim tidak valid (clientId): String tidak valid: harus sesuai pola /^[\w-]{8,64}$/.`, `The submitted data is not valid (clientId): Invalid string: must match pattern /^[\w-]{8,64}$/.`,
		},
		{"500 characters", `{"body":"` + strings.Repeat("ä", 500) + `"}`, "", ""},
		// zod 4 counts code points: 500 emoji (1000 UTF-16 units) pass, 501 do not
		{"500 emoji", `{"body":"` + strings.Repeat("\U0001F600", 500) + `"}`, "", ""},
		{
			"501 emoji", `{"body":"` + strings.Repeat("\U0001F600", 501) + `"}`,
			"Data yang dikirim tidak valid (body): Pesan terlalu panjang, maksimal 500 karakter.", "The submitted data is not valid (body): Message too long, maximum 500 characters.",
		},
		{"null quick code, valid client id", `{"body":"x","quickCode":null,"clientId":"abcdef01"}`, "", ""},
		{"quick code two letters", `{"body":"x","quickCode":"BC01"}`, "", ""},
	}
	h := newEcho()
	for _, c := range cases {
		for _, en := range []bool{false, true} {
			code, got := post(t, h, c.body, en)
			want := c.msgID
			if en {
				want = c.msgEN
			}
			if want == "" {
				if code != http.StatusCreated {
					t.Errorf("%s: status %d body %s, want 201", c.name, code, got)
				}
				continue
			}
			wantBody := `{"error":{"code":"VALIDATION","message":` + quote(want) + `}}`
			if code != http.StatusBadRequest || got != wantBody {
				t.Errorf("%s (en=%v): %d %s\nwant 400 %s", c.name, en, code, got, wantBody)
			}
		}
	}
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// String.prototype.trim: Zs, tab, VT, FF, BOM and the four line terminators; U+0085 and U+200B are not trimmed.
func TestJSTrim(t *testing.T) {
	r := func(cp ...rune) string { return string(cp) }
	const (
		nbsp, bom, ls, ps, ideo, nel, zwsp = 0xA0, 0xFEFF, 0x2028, 0x2029, 0x3000, 0x85, 0x200B
	)
	for _, c := range []struct{ in, want string }{
		{" \t\v\f" + r(nbsp, bom, ls, ps) + "\n\rx" + r(ideo) + " ", "x"},
		{r(nel) + "x" + r(zwsp), r(nel) + "x" + r(zwsp)},
		{"a b", "a b"},
		{"", ""},
	} {
		if got := jsstr.Trim(c.in); got != c.want {
			t.Errorf("jsstr.Trim(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSendInputTrimsBody(t *testing.T) {
	raw, err := json.Marshal(map[string]string{"body": "  " + string(rune(0xA0)) + " halo " + string(rune(0xFEFF)) + "\n"})
	if err != nil {
		t.Fatal(err)
	}
	code, got := post(t, newEcho(), string(raw), false)
	if code != http.StatusCreated || !strings.Contains(got, `"body":"halo"`) {
		t.Errorf("status %d body %s, want the trimmed body \"halo\"", code, got)
	}
}
