package useradmin

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// The bodies are the zod schemas of M:users/users.schema.ts. Huma checks the JSON types; Resolve reads the raw body, where
// a missing key and null differ, and reports the first issue in zod's words and order.

const (
	maxName   = 80
	maxID     = 64
	maxGrants = 100
)

var globalRoles = []string{access.RoleDeveloper, access.RoleCentralAdmin}

// bodyReader reads the keys of one JSON object and keeps the first issue; later reads then do nothing.
type bodyReader struct {
	ctx  context.Context
	m    map[string]any
	path string // zod path of the object, empty or ending in a dot
	errs []error
}

// readBody is false when the body is no object; Huma has reported it.
func readBody(ctx huma.Context, raw []byte) (*bodyReader, bool) {
	r := &bodyReader{ctx: ctx.Context()}
	return r, json.Unmarshal(raw, &r.m) == nil && r.m != nil
}

func (r *bodyReader) fail(i zodx.Issue, key string) {
	if r.errs == nil {
		r.errs = i.At(r.ctx, zodx.Body, r.path+key)
	}
}

// str is z.string() of a key.
func (r *bodyReader) str(key string) string {
	v, ok := r.m[key]
	s, isText := v.(string)
	if !isText {
		r.fail(zodx.InvalidType(zodx.TypeString, zodx.Received(v, ok)), key)
	}
	return s
}

func (r *bodyReader) length(key, s string, lo, hi int) {
	switch n := jsstr.CodePoints(s); {
	case n < lo:
		r.fail(zodx.StrBound(false, lo), key)
	case n > hi:
		r.fail(zodx.StrBound(true, hi), key)
	}
}

func (r *bodyReader) id(key string) string {
	s := r.str(key)
	r.length(key, s, 1, maxID)
	return s
}

func (r *bodyReader) boolean(key string) bool {
	v, ok := r.m[key]
	b, isBool := v.(bool)
	if !isBool {
		r.fail(zodx.InvalidType("boolean", zodx.Received(v, ok)), key)
	}
	return b
}

// globalRole is z.enum(GLOBAL_ROLES).nullable(); a missing key is an issue unless optional.
func (r *bodyReader) globalRole(optional bool) *string {
	const key = "globalRole"
	v, ok := r.m[key]
	if v == nil && (ok || optional) {
		return nil
	}
	s, _ := v.(string)
	if !slices.Contains(globalRoles, s) {
		r.fail(zodx.Enum(globalRoles), key)
	}
	return &s
}

// Resolve is createUserSchema.
func (in *UserCreateInput) Resolve(ctx huma.Context) []error {
	r, ok := readBody(ctx, in.RawBody)
	if !ok {
		return nil
	}
	u := NewUser{Username: strings.ToLower(jsstr.Trim(r.str("username")))}
	if !access.ValidUsername(u.Username) {
		r.fail(zodx.Custom(r.ctx, "Username harus 3 sampai 32 huruf kecil, angka, titik, garis bawah, atau strip"), "username")
	}
	if u.FullName = jsstr.Trim(r.str("fullName")); u.FullName == "" {
		r.fail(zodx.Custom(r.ctx, "Nama wajib diisi"), "fullName")
	}
	r.length("fullName", u.FullName, 1, maxName)
	if r.m["title"] != nil {
		title := jsstr.Trim(r.str("title"))
		r.length("title", title, 0, maxName)
		if title != "" {
			u.Title = &title
		}
	}
	u.GlobalRole = r.globalRole(true)
	u.Grants = r.grants()
	if r.errs == nil {
		r.checkAccess(u)
	}
	in.user = u
	return r.errs
}

func (r *bodyReader) grants() []grant {
	v, ok := r.m["grants"]
	list, isList := v.([]any)
	if !isList {
		r.fail(zodx.InvalidType("array", zodx.Received(v, ok)), "grants")
	}
	out := make([]grant, 0, len(list))
	for i, el := range list {
		path := "grants." + strconv.Itoa(i)
		m, isObject := el.(map[string]any)
		if !isObject {
			r.fail(zodx.InvalidType(zodx.TypeObject, zodx.JSType(el)), path)
			break
		}
		row := &bodyReader{ctx: r.ctx, m: m, path: path + "."}
		out = append(out, grant{SiteID: row.id("siteId"), RoleID: row.id("roleId"), IsActive: true})
		if r.errs == nil {
			r.errs = row.errs
		}
	}
	if len(list) > maxGrants && r.errs == nil {
		r.errs = []error{&huma.ErrorDetail{Location: "body.grants", Message: "expected array length <= " + strconv.Itoa(maxGrants)}}
	}
	return out
}

// checkAccess is the three .refine() of the schema, which run only when every key is valid.
func (r *bodyReader) checkAccess(u NewUser) {
	if u.GlobalRole == nil && len(u.Grants) == 0 {
		r.fail(zodx.Custom(r.ctx, "Pilih minimal satu site, atau role semua site"), "")
	}
	if u.GlobalRole != nil && len(u.Grants) > 0 {
		r.fail(zodx.Custom(r.ctx, "Akun dengan role semua site tidak butuh akses per site"), "")
	}
	seen := map[string]bool{}
	for _, g := range u.Grants {
		seen[g.SiteID] = true
	}
	if len(seen) != len(u.Grants) {
		r.fail(zodx.Custom(r.ctx, "Satu site hanya boleh dipilih sekali"), "")
	}
}

// Resolve is grantSchema.
func (in *UserGrantInput) Resolve(ctx huma.Context) []error {
	r, ok := readBody(ctx, in.RawBody)
	if !ok {
		return nil
	}
	_, hasRole := r.m["roleId"]
	_, hasActive := r.m["isActive"]
	if hasRole {
		r.id("roleId")
	}
	if hasActive {
		r.boolean("isActive")
	}
	if !hasRole && !hasActive {
		r.fail(zodx.Custom(r.ctx, "Isi role atau status akses"), "")
	}
	return r.errs
}

// Resolve is statusSchema.
func (in *UserStatusInput) Resolve(ctx huma.Context) []error {
	r, ok := readBody(ctx, in.RawBody)
	if !ok {
		return nil
	}
	r.boolean("isActive")
	return r.errs
}

// Resolve is globalRoleSchema.
func (in *UserGlobalRoleInput) Resolve(ctx huma.Context) []error {
	r, ok := readBody(ctx, in.RawBody)
	if !ok {
		return nil
	}
	r.globalRole(false)
	return r.errs
}
