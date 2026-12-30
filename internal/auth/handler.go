package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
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
	if ip := jsstr.Trim(xff[strings.LastIndex(xff, ",")+1:]); ip != "" {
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
		Next     *string    `json:"next,omitempty" doc:"Page asked for before the login, at most 300 characters; used only when it is a page of a site the account may open."`
	}
	client client
}

// Resolve applies the zod rules in schema order (username: trim, min 1, max 64; password: min 1, max 128) and
// keeps the first failure, like the old handler showed the first issue. It also reads the client headers.
func (in *LoginInput) Resolve(ctx huma.Context) []error {
	in.client = readClient(ctx)
	in.Body.Username.v = jsstr.Trim(in.Body.Username.v)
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
		case jsstr.CodePoints(f.value.v) > f.maxLen:
			msg = "Terlalu besar: diharapkan string memiliki <=" + strconv.Itoa(f.maxLen) + " karakter"
		default:
			continue
		}
		// no Value: the detail must never carry the password (it could reach a log)
		return []error{&huma.ErrorDetail{Location: "body." + f.name, Message: i18n.Tr(ctx.Context(), msg)}}
	}
	return nil
}

// userDTO is `user` of the login and me responses (auth.controller.ts:27, :43).
type userDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// LoginOutput is ok({ user, redirectTo }) (auth.controller.ts:26) plus the session cookie.
type LoginOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Data loginDTO `json:"data"`
	}
}

// loginDTO, logoutDTO and meDTO are named so the OpenAPI schemas get their own names (an anonymous struct is
// "DataStruct" with a number suffix).
type loginDTO struct {
	User       userDTO `json:"user"`
	RedirectTo string  `json:"redirectTo"`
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
	out.Body.Data.User = userDTO{ID: u.ID, Name: u.FullName}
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
		Data logoutDTO `json:"data"`
	}
}

type logoutDTO struct {
	LoggedOut bool `json:"loggedOut"`
}

// Logout is logoutController: when the token is a live control session (its user active or not) the logout row is
// written, the token revoked (D-P4-4) and the cookie deleted. Without one it is 401 UNAUTHORIZED, no cookie: old
// proxy.ts answered that before the controller ran (it only unsealed the cookie, so an inactive user still logs
// out). Any other token (a tablet Bearer) is left alone, so this route cannot end a tablet session.
func (h *Handler) Logout(ctx context.Context, in *LogoutInput) (*LogoutOutput, error) {
	userID, err := h.store.SessionUserID(ctx, in.client.token)
	if err != nil {
		return nil, err
	}
	if userID == "" {
		return nil, apperr.Unauthorized(ctx)
	}
	h.svc.RecordLogout(ctx, userID, h.ip(in.client), in.client.ua)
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

// MeOutput is ok({ user, mustChangePassword, sites }) (auth.controller.ts:42).
type MeOutput struct {
	Body struct {
		Data meDTO `json:"data"`
	}
}

type meDTO struct {
	User               userDTO         `json:"user"`
	MustChangePassword bool            `json:"mustChangePassword"`
	Sites              []AuthMeSiteDTO `json:"sites" doc:"The sites the account may open."`
}

// AuthMeSiteDTO is a site the account may open, with its role there.
type AuthMeSiteDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	RoleID string `json:"roleId"`
}

// AuthPasswordBody is passwordSchema.
type AuthPasswordBody struct {
	CurrentPassword *string `json:"currentPassword,omitempty" doc:"Required, 1 to 128 characters."`
	NewPassword     *string `json:"newPassword,omitempty" doc:"Required, at least 12 characters and at most 72 bytes."`
}

// PasswordInput is POST /api/auth/password.
type PasswordInput struct {
	RawBody []byte
	Body    AuthPasswordBody
}

// AuthPasswordDTO is `{ redirectTo }`.
type AuthPasswordDTO struct {
	RedirectTo string `json:"redirectTo"`
}

// PasswordOutput is the answer of a password change plus the new session cookie (the old sessions end).
type PasswordOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Data AuthPasswordDTO `json:"data"`
	}
}

// Me is meController; the session check is RequireUser.
func (h *Handler) Me(ctx context.Context, _ *struct{}) (*MeOutput, error) {
	u := UserFrom(ctx)
	out := &MeOutput{}
	out.Body.Data.User = userDTO{ID: u.UserID, Name: u.Name}
	out.Body.Data.Sites = []AuthMeSiteDTO{}
	return out, nil
}
