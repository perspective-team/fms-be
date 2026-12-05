package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// Field limits of loginSchema (M:auth/auth.schema.ts:4-5).
const (
	usernameMaxLen = 64
	passwordMaxLen = 128
)

// redirectFallback is `?? '/login'` of loginController: a role without any page is sent back to the login page.
const redirectFallback = "/login"

// Handler serves the control room auth routes (old auth.controller).
type Handler struct {
	svc        *Service
	store      *Store
	trustProxy bool
}

// NewHandler builds the handler. trustProxy is TRUST_PROXY (clientIp).
func NewHandler(svc *Service, store *Store, trustProxy bool) *Handler {
	return &Handler{svc: svc, store: store, trustProxy: trustProxy}
}

// client is what the old controllers read from the request headers besides the body.
type client struct {
	xff   []string // every X-Forwarded-For header (Headers.get joins them with ", ")
	ua    string
	token string // control session token (cookie or Bearer)
}

func readClient(ctx huma.Context) client {
	c := client{ua: ctx.Header("User-Agent"), token: humaToken(ctx, KindControl)}
	ctx.EachHeader(func(name, value string) {
		if strings.EqualFold(name, "X-Forwarded-For") {
			c.xff = append(c.xff, value)
		}
	})
	return c
}

// ip is old clientIp: "direct" unless TRUST_PROXY, then the right-most X-Forwarded-For entry (added by our proxy).
func (h *Handler) ip(c client) string {
	if !h.trustProxy {
		return "direct"
	}
	xff := strings.Join(c.xff, ", ")
	if ip := strings.TrimFunc(xff[strings.LastIndex(xff, ",")+1:], isJSSpace); ip != "" {
		return ip
	}
	return "direct"
}

// bodyString is a string body field that remembers whether it was sent and whether it was null, so Resolve can
// report zod's "diterima undefined" and "diterima null" (Huma skips null and missing optional fields).
type bodyString struct {
	set, null bool
	v         string
}

// UnmarshalJSON records presence; encoding/json calls it for null too (value receiver field).
func (s *bodyString) UnmarshalJSON(b []byte) error {
	s.set = true
	if string(b) == "null" {
		s.null = true
		return nil
	}
	return json.Unmarshal(b, &s.v)
}

// Schema documents the field as a string; Huma checks the JSON type against it (a number gives "expected string").
func (bodyString) Schema(huma.Registry) *huma.Schema { return &huma.Schema{Type: huma.TypeString} }

// LoginInput is loginSchema. Both fields are optional in the schema so a missing or null one reaches Resolve,
// which reports it like zod.
type LoginInput struct {
	Body struct {
		Username bodyString `json:"username" required:"false" doc:"Username (required). Trimmed and lower-cased; 1 to 64 characters."`
		Password bodyString `json:"password" required:"false" doc:"Password (required), 1 to 128 characters."`
	}
	client client
}

// Resolve applies the zod rules in schema order (username: trim, min 1, max 64; password: min 1, max 128) and
// keeps the first failure, like the old handler showed the first issue. It also reads the client headers.
func (in *LoginInput) Resolve(ctx huma.Context) []error {
	in.client = readClient(ctx)
	in.Body.Username.v = strings.TrimFunc(in.Body.Username.v, isJSSpace)
	for _, f := range []struct {
		name, required string
		value          bodyString
		maxLen         int
	}{
		{"username", "Username wajib diisi", in.Body.Username, usernameMaxLen},
		{"password", "Password wajib diisi", in.Body.Password, passwordMaxLen},
	} {
		var msg string
		switch {
		case !f.value.set:
			msg = "Input tidak valid: diharapkan string, diterima undefined"
		case f.value.null:
			msg = "Input tidak valid: diharapkan string, diterima null"
		case f.value.v == "":
			msg = f.required
		case jsLen(f.value.v) > f.maxLen:
			msg = "Terlalu besar: diharapkan string memiliki <=" + strconv.Itoa(f.maxLen) + " karakter"
		default:
			continue
		}
		return []error{&huma.ErrorDetail{Location: "body." + f.name, Message: i18n.Tr(ctx.Context(), msg), Value: f.value.v}}
	}
	return nil
}

// userDTO is `user` of the login and me responses (auth.controller.ts:27, :43).
type userDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

// LoginOutput is ok({ user, redirectTo }) (auth.controller.ts:26) plus the session cookie.
type LoginOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Data struct {
			User       userDTO `json:"user"`
			RedirectTo string  `json:"redirectTo"`
		} `json:"data"`
	}
}

// Login is loginController.
func (h *Handler) Login(ctx context.Context, in *LoginInput) (*LoginOutput, error) {
	ip := h.ip(in.client)
	u, err := h.svc.Login(ctx, in.Body.Username.v, in.Body.Password.v, ip, in.client.ua)
	if err != nil {
		return nil, err
	}
	tok, err := h.store.IssueControl(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	m, err := h.store.Access().Get(ctx)
	if err != nil {
		return nil, err
	}
	out := &LoginOutput{}
	hdr := http.Header{}
	h.store.SetCookie(hdr, KindControl, tok)
	out.SetCookie = hdr.Get("Set-Cookie")
	out.Body.Data.User = userDTO{ID: u.ID, Name: u.FullName, Role: u.Role}
	out.Body.Data.RedirectTo = redirectFallback
	if home, ok := access.HomeFor(m, u.Role); ok {
		out.Body.Data.RedirectTo = home
	}
	return out, nil
}

// LogoutInput carries only the request headers (the old logout read no body).
type LogoutInput struct {
	client client
}

// Resolve reads the session token and the client headers.
func (in *LogoutInput) Resolve(ctx huma.Context) []error {
	in.client = readClient(ctx)
	return nil
}

// LogoutOutput is ok({ loggedOut: true }) (auth.controller.ts:36) plus the delete cookie.
type LogoutOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Data struct {
			LoggedOut bool `json:"loggedOut"`
		} `json:"data"`
	}
}

// Logout is logoutController: the logout row when the token names a user (active or not), then the token is
// revoked (D-P4-4) and the cookie deleted, with or without a session.
func (h *Handler) Logout(ctx context.Context, in *LogoutInput) (*LogoutOutput, error) {
	userID, err := h.store.SessionUserID(ctx, in.client.token)
	if err != nil {
		return nil, err
	}
	if userID != "" {
		h.svc.RecordLogout(ctx, userID, h.ip(in.client), in.client.ua)
	}
	if err := h.store.Revoke(ctx, in.client.token); err != nil {
		return nil, err
	}
	out := &LogoutOutput{}
	hdr := http.Header{}
	h.store.ClearCookie(hdr, KindControl)
	out.SetCookie = hdr.Get("Set-Cookie")
	out.Body.Data.LoggedOut = true
	return out, nil
}

// MeOutput is ok({ user, access }) (auth.controller.ts:42).
type MeOutput struct {
	Body struct {
		Data struct {
			User   userDTO  `json:"user"`
			Access []string `json:"access"`
		} `json:"data"`
	}
}

// Me is meController; the session check is RequireUser.
func (h *Handler) Me(ctx context.Context, _ *struct{}) (*MeOutput, error) {
	u := UserFrom(ctx)
	m, err := h.store.Access().Get(ctx)
	if err != nil {
		return nil, err
	}
	out := &MeOutput{}
	out.Body.Data.User = userDTO{ID: u.UserID, Name: u.Name, Role: u.Role}
	out.Body.Data.Access = access.KeysOf(m, u.Role)
	return out, nil
}

// isJSSpace is a character String.prototype.trim removes: the Unicode Zs spaces plus tab, vertical tab, form feed,
// the line terminators, no-break space and the BOM (strings.TrimSpace differs: it trims U+0085, not the BOM).
// Same rule as jsTrim in internal/chat.
func isJSSpace(r rune) bool {
	const byteOrderMark, lineSeparator, paragraphSeparator rune = 0xFEFF, 0x2028, 0x2029
	switch r {
	case '\t', '\n', '\v', '\f', '\r', byteOrderMark, lineSeparator, paragraphSeparator:
		return true
	}
	return unicode.Is(unicode.Zs, r)
}
