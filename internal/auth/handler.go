package auth

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Field limits of loginSchema (M:auth/auth.schema.ts).
const (
	usernameMaxLen = 64
	passwordMaxLen = 128
	nextMaxLen     = 300
)

// Handler serves the control room auth routes (old auth.controller).
type Handler struct {
	svc        *Service
	core       *Core
	trustProxy bool
}

// NewHandler builds the handler. trustProxy is TRUST_PROXY (clientIp).
func NewHandler(svc *Service, core *Core, trustProxy bool) *Handler {
	return &Handler{svc: svc, core: core, trustProxy: trustProxy}
}

// client is what the old controllers read from the request headers besides the body.
type client struct {
	xff   []string // every X-Forwarded-For header (Headers.get joins them with ", ")
	ua    string
	token string // control session token (cookie or Bearer)
	last  string // CookieLastSite
}

func readClient(ctx huma.Context) client {
	c := client{ua: ctx.Header("User-Agent"), token: humaToken(ctx, KindControl)}
	if last, err := huma.ReadCookie(ctx, CookieLastSite); err == nil {
		c.last = last.Value
	}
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
		Next     bodyString `json:"next" required:"false" doc:"Page asked for before the login, at most 300 characters; used only when it is a page of a site the account may open."`
	}
	client client
}

// Resolve applies the zod rules in schema order (username: trim, min 1, max 64; password: min 1, max 128; next: max 300)
// and keeps the first failure, like the old handler showed the first issue. It also reads the client headers.
func (in *LoginInput) Resolve(ctx huma.Context) []error {
	in.client = readClient(ctx)
	b := &in.Body
	b.Username.v = jsstr.Trim(b.Username.v)
	if err := b.Username.check(ctx, "username", "Username wajib diisi", usernameMaxLen); err != nil {
		return err
	}
	if err := b.Password.check(ctx, "password", "Password wajib diisi", passwordMaxLen); err != nil {
		return err
	}
	if !b.Next.set {
		return nil
	}
	return b.Next.check(ctx, "next", "", nextMaxLen)
}

// check is z.string().min(1, required).max(maxLen); without required the text may be empty, without maxLen it may be long.
// The result carries no Value: the detail must never carry the password (it could reach a log).
func (s bodyString) check(ctx huma.Context, name, required string, maxLen int) []error {
	var msg string
	switch {
	case !s.set:
		msg = "Input tidak valid: diharapkan string, diterima undefined"
	case s.null:
		msg = "Input tidak valid: diharapkan string, diterima null"
	case s.v == "" && required != "":
		msg = required
	case maxLen > 0 && jsstr.CodePoints(s.v) > maxLen:
		msg = "Terlalu besar: diharapkan string memiliki <=" + strconv.Itoa(maxLen) + " karakter"
	default:
		return nil
	}
	return []error{&huma.ErrorDetail{Location: "body." + name, Message: i18n.Tr(ctx.Context(), msg)}}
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
	a, err := h.svc.Login(ctx, in.Body.Username.v, in.Body.Password.v, h.ip(in.client), in.client.ua)
	if err != nil {
		return nil, err
	}
	out := &LoginOutput{}
	out.Body.Data.User = userDTO{ID: a.ID, Name: a.FullName}
	out.Body.Data.RedirectTo, out.SetCookie, err = h.startSession(ctx, a.ID, a.Stamp, in.Body.Next.v, in.client.last)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// startSession issues the session of an account whose password was just checked and says where the browser goes.
func (h *Handler) startSession(ctx context.Context, id, stamp, next, last string) (redirectTo, setCookie string, err error) {
	s, err := h.core.accountSites(ctx, id, stamp)
	if err != nil {
		return "", "", err
	}
	tok, err := h.core.IssueControl(ctx, id, stamp)
	if err != nil {
		return "", "", err
	}
	hdr := http.Header{}
	h.core.SetCookie(hdr, KindControl, tok)
	return redirectTarget(s, next, last), hdr.Get("Set-Cookie"), nil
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

// Logout is logoutController: it always answers loggedOut and deletes the cookie. A valid session of an active account
// also gets the logout row; any session is revoked (D-P4-4). A database that does not answer does not keep the user in:
// the cookie is gone all the same. A tablet token is left alone.
func (h *Handler) Logout(ctx context.Context, in *LogoutInput) (*LogoutOutput, error) {
	s, err := h.core.Session(ctx, in.client.token)
	if err == nil && s != nil {
		h.svc.RecordLogout(ctx, s.Account.ID, h.ip(in.client), in.client.ua)
	}
	if err := h.core.Revoke(ctx, in.client.token); err != nil {
		slog.WarnContext(ctx, "logout: sesi gagal dicabut", "err", err)
	}
	out := &LogoutOutput{}
	hdr := http.Header{}
	h.core.ClearCookie(hdr, KindControl)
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
	CurrentPassword bodyString `json:"currentPassword" required:"false" doc:"Required, 1 to 128 characters."`
	NewPassword     bodyString `json:"newPassword" required:"false" doc:"Required, at least 12 characters and at most 72 bytes."`
}

// PasswordInput is POST /api/auth/password.
type PasswordInput struct {
	Body   AuthPasswordBody
	client client
}

// Resolve applies passwordSchema; the rules of a new password are checked in the service.
func (in *PasswordInput) Resolve(ctx huma.Context) []error {
	in.client = readClient(ctx)
	if err := in.Body.CurrentPassword.check(ctx, "currentPassword", "Password wajib diisi", passwordMaxLen); err != nil {
		return err
	}
	return in.Body.NewPassword.check(ctx, "newPassword", "", 0)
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

// Password is passwordController: also the only thing an account with a temporary password may do.
func (h *Handler) Password(ctx context.Context, in *PasswordInput) (*PasswordOutput, error) {
	id := SessionFrom(ctx).Account.ID
	stamp, err := h.svc.ChangePassword(ctx, id, in.Body.CurrentPassword.v, in.Body.NewPassword.v, h.ip(in.client), in.client.ua)
	if err != nil {
		return nil, err
	}
	out := &PasswordOutput{}
	out.Body.Data.RedirectTo, out.SetCookie, err = h.startSession(ctx, id, stamp, "", in.client.last)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Me is meController; the session check is requireAccount.
func (h *Handler) Me(ctx context.Context, _ *struct{}) (*MeOutput, error) {
	s := SessionFrom(ctx)
	out := &MeOutput{}
	d := &out.Body.Data
	d.User = userDTO{ID: s.Account.ID, Name: s.Account.FullName}
	d.MustChangePassword = s.Account.MustChangePassword
	d.Sites = make([]AuthMeSiteDTO, len(s.Sites))
	for i, x := range s.Sites {
		d.Sites[i] = AuthMeSiteDTO{ID: x.ID, Name: x.Name, RoleID: x.RoleID}
	}
	return out, nil
}
