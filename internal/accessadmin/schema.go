package accessadmin

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// The body is saveAccessSchema (M:access/access.schema.ts). Huma checks the JSON types; Resolve walks the raw body and
// reports the first issue zod would, in zod's words and order (version, then each role: id, keys, homeKey, then the
// length of roles). Fields are optional to Huma so a missing key gets zod's text.
// shortcut: a value of the wrong JSON type (`"id": 5`, a number in `keys`) is reported by Huma ("expected string"),
// where zod says the enum text; upgrade if a client ever sends one.

const (
	// maxSafeInt is Number.MAX_SAFE_INTEGER, the bound of zod's .int().
	maxSafeInt = 1<<53 - 1
	// maxKeys is ACCESS_KEYS.length, the most keys one role can have.
	maxKeys  = 24
	maxRoles = 100
	maxID    = 64
	maxName  = 40
	// listJoin is how Huma lists enum values, which httpx turns into the zod text.
	listJoin = ", "
)

// SaveRoleBody is one entry of `roles`.
type SaveRoleBody struct {
	ID      *string  `json:"id,omitempty" doc:"Required. Id of a role."`
	Keys    []string `json:"keys,omitempty" doc:"Required. Menu keys of the catalog, at most 24."`
	HomeKey *string  `json:"homeKey,omitempty" doc:"Required. A key of the catalog, one of the checked keys."`
}

// SaveBody is saveAccessSchema.
type SaveBody struct {
	Version *float64       `json:"version,omitempty" doc:"Required. The version the user saw: a whole number from 0, the id of the last access or role audit row. A different one now means someone else saved: 409."`
	Roles   []SaveRoleBody `json:"roles,omitempty" doc:"Required. 1 to 100 roles; only the roles sent are changed."`
}

// SaveInput is PUT /api/access; the raw body tells a missing key from null.
type SaveInput struct {
	RawBody []byte
	Body    SaveBody

	params SaveParams
}

func detail(loc, msg string, value any) []error {
	return []error{&huma.ErrorDetail{Location: loc, Message: msg, Value: value}}
}

// missing is zod's invalid_type text for a key that is not there, or is null (Huma reads null into a nil pointer, so it
// never complains). English always says undefined (see httpx invalidType).
func missing(ctx huma.Context, loc, expected string, isNull bool) []error {
	received := "undefined"
	if isNull {
		received = "null"
	}
	text := "Input tidak valid: diharapkan " + expected + ", diterima " + received
	if i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN {
		text = "Invalid input: expected " + expected + ", received undefined"
	}
	return detail(loc, text, nil)
}

// enumIssue is the zod enum text; the empty string value makes httpx quote the choices like zod.
func enumIssue(loc string, choices []string) []error {
	return detail(loc, `expected value to be one of "`+strings.Join(choices, listJoin)+`"`, "")
}

func isNullOrMissing(m map[string]any, key string) (absent, null bool) {
	v, ok := m[key]
	return !ok || v == nil, ok && v == nil
}

// Resolve reports the first zod issue of the body.
func (in *SaveInput) Resolve(ctx huma.Context) []error {
	var top map[string]any
	if json.Unmarshal(in.RawBody, &top) != nil || top == nil {
		return nil // not an object: Huma has reported it
	}
	if absent, null := isNullOrMissing(top, "version"); absent {
		return missing(ctx, "body.version", "number", null)
	}
	version, ok := top["version"].(float64)
	if !ok {
		return nil
	}
	if errs := checkVersion(version); errs != nil {
		return errs
	}
	if absent, null := isNullOrMissing(top, "roles"); absent {
		return missing(ctx, "body.roles", "array", null)
	}
	list, ok := top["roles"].([]any)
	if !ok {
		return nil
	}
	in.params = SaveParams{Version: int64(version), Roles: make([]RoleInput, 0, len(list))}
	for i, el := range list {
		elem, ok := el.(map[string]any)
		if !ok {
			return nil
		}
		role, errs := resolveRole(ctx, "body.roles["+strconv.Itoa(i)+"]", elem)
		if errs != nil {
			return errs
		}
		in.params.Roles = append(in.params.Roles, role)
	}
	switch {
	case len(list) < 1:
		return detail("body.roles", "expected array length >= 1", nil)
	case len(list) > maxRoles:
		return detail("body.roles", "expected array length <= "+strconv.Itoa(maxRoles), nil)
	}
	return nil
}

// checkVersion is `z.number().int().nonnegative()` on a decoded number, in the Huma words httpx renders as zod text.
func checkVersion(n float64) []error {
	const loc = "body.version"
	switch {
	case n != math.Trunc(n):
		return detail(loc, "expected integer", n)
	case n > maxSafeInt: // .int() is a safe integer check, before .nonnegative()
		return detail(loc, "expected number <= 9007199254740991", nil)
	case n < -maxSafeInt:
		return detail(loc, "expected number >= -9007199254740991", nil)
	case n < 0:
		return detail(loc, "expected number >= 0", nil)
	}
	return nil
}

// resolveRole checks one entry of roles (id, keys, homeKey) and returns it.
func resolveRole(ctx huma.Context, loc string, elem map[string]any) (RoleInput, []error) {
	var out RoleInput
	if absent, null := isNullOrMissing(elem, "id"); absent {
		return out, missing(ctx, loc+".id", "string", null)
	}
	out.ID, _ = elem["id"].(string)
	switch n := jsstr.CodePoints(out.ID); {
	case n < 1:
		return out, detail(loc+".id", "expected length >= 1", nil)
	case n > maxID:
		return out, detail(loc+".id", "expected length <= "+strconv.Itoa(maxID), nil)
	}

	return resolveAccess(ctx, loc, elem, out)
}

// resolveAccess checks keys and homeKey into out.
func resolveAccess(ctx huma.Context, loc string, elem map[string]any, out RoleInput) (RoleInput, []error) {
	if absent, null := isNullOrMissing(elem, "keys"); absent {
		return out, missing(ctx, loc+".keys", "array", null)
	}
	keys, ok := elem["keys"].([]any)
	if !ok {
		return out, nil
	}
	out.Keys = make([]string, 0, len(keys))
	for j, k := range keys {
		s, _ := k.(string)
		if !slices.Contains(access.Catalog, s) {
			return out, enumIssue(loc+".keys["+strconv.Itoa(j)+"]", access.Catalog)
		}
		out.Keys = append(out.Keys, s)
	}
	if len(keys) > maxKeys {
		return out, detail(loc+".keys", "expected array length <= "+strconv.Itoa(maxKeys), nil)
	}

	home, _ := elem["homeKey"].(string)
	if !slices.Contains(access.Catalog, home) {
		return out, enumIssue(loc+".homeKey", access.Catalog)
	}
	out.HomeKey = home
	return out, nil
}

// AccessRoleCreateBody is createRoleSchema.
type AccessRoleCreateBody struct {
	Name     *string  `json:"name,omitempty" doc:"Required. Spaces are collapsed and trimmed, 1 to 40 characters."`
	BaseRole *string  `json:"baseRole,omitempty" doc:"Required. One of manager, dispatcher, safety, maintenance."`
	Keys     []string `json:"keys,omitempty" doc:"Required. Menu keys of the catalog, at most 24."`
	HomeKey  *string  `json:"homeKey,omitempty" doc:"Required. A key of the catalog, one of the checked keys."`
}

// RoleCreateInput is POST /api/access/roles.
type RoleCreateInput struct {
	RawBody []byte
	Body    AccessRoleCreateBody

	fields RoleFields
}

// Resolve is createRoleSchema.
func (in *RoleCreateInput) Resolve(ctx huma.Context) []error {
	var top map[string]any
	if json.Unmarshal(in.RawBody, &top) != nil || top == nil {
		return nil
	}
	var errs []error
	if in.fields.Name, in.fields.BaseRole, errs = resolveRoleFields(ctx, top); errs != nil {
		return errs
	}
	a, errs := resolveAccess(ctx, "body", top, RoleInput{})
	in.fields.Keys, in.fields.HomeKey = a.Keys, a.HomeKey
	return errs
}

// resolveRoleFields is roleFieldsSchema.
func resolveRoleFields(ctx huma.Context, top map[string]any) (name, baseRole string, errs []error) {
	if absent, null := isNullOrMissing(top, "name"); absent {
		return "", "", missing(ctx, "body.name", "string", null)
	}
	raw, _ := top["name"].(string)
	name = strings.Join(strings.FieldsFunc(raw, jsstr.IsSpace), " ")
	if name == "" {
		return "", "", detail("body.name", i18n.Tr(ctx.Context(), "Isi nama role"), nil)
	}
	if jsstr.CodePoints(name) > maxName {
		return "", "", detail("body.name", "expected length <= "+strconv.Itoa(maxName), nil)
	}
	baseRole, _ = top["baseRole"].(string)
	if !slices.Contains(customBaseRoles, baseRole) {
		return "", "", enumIssue("body.baseRole", customBaseRoles)
	}
	return name, baseRole, nil
}

// AccessRoleUpdateBody is updateRoleSchema.
type AccessRoleUpdateBody struct {
	Name     *string  `json:"name,omitempty" doc:"Required. Spaces are collapsed and trimmed, 1 to 40 characters."`
	BaseRole *string  `json:"baseRole,omitempty" doc:"Required. One of manager, dispatcher, safety, maintenance."`
	Version  *float64 `json:"version,omitempty" doc:"Required. The version the user saw; a different one now is 409 ACCESS_STALE."`
}

// RoleUpdateInput is PATCH /api/access/roles/{id}.
type RoleUpdateInput struct {
	ID      string `path:"id" doc:"Id of a custom role."`
	RawBody []byte
	Body    AccessRoleUpdateBody

	name, baseRole string
	version        int64
}

// Resolve is updateRoleSchema.
func (in *RoleUpdateInput) Resolve(ctx huma.Context) []error {
	var top map[string]any
	if json.Unmarshal(in.RawBody, &top) != nil || top == nil {
		return nil
	}
	var errs []error
	if in.name, in.baseRole, errs = resolveRoleFields(ctx, top); errs != nil {
		return errs
	}
	if absent, null := isNullOrMissing(top, "version"); absent {
		return missing(ctx, "body.version", "number", null)
	}
	version, _ := top["version"].(float64)
	in.version = int64(version)
	return checkVersion(version)
}

// RoleDeleteInput is DELETE /api/access/roles/{id}.
type RoleDeleteInput struct {
	ID string `path:"id" doc:"Id of a custom role."`
}

// ---- outputs ----

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.

// AccessCatalogItemDTO is one entry of `catalog` (old AccessCatalogItem). The texts are Indonesian, the browser translates.
type AccessCatalogItemDTO struct {
	Key         string   `json:"key"`
	Group       string   `json:"group" enum:"monitoring,controlling,reporting,system"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	LockedTo    []string `json:"lockedTo" nullable:"true" doc:"The only roles that may own the key, null when any role may."`
}

// AccessRoleDTO is one entry of `roles` (old AccessRoleData). Name is the stored `role.name`.
type AccessRoleDTO struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	BaseRole   string   `json:"baseRole" doc:"The built-in role a custom role is based on (which alerts it gets); its own id for a built-in role."`
	IsBuiltin  bool     `json:"isBuiltin"`
	FullAccess bool     `json:"fullAccess"`
	HomeKey    string   `json:"homeKey"`
	UserCount  int32    `json:"userCount" doc:"Active accounts with active access to this site and this role."`
	Keys       []string `json:"keys" doc:"Every key the role may open, in catalog order."`
}

// AccessDataDTO is the old AccessData: the answer of GET and PUT /api/access.
type AccessDataDTO struct {
	Roles     []AccessRoleDTO        `json:"roles"`
	Catalog   []AccessCatalogItemDTO `json:"catalog"`
	Version   int64                  `json:"version" doc:"Id of the last access or role audit row, 0 when never changed."`
	UpdatedAt *jsjson.Time           `json:"updatedAt"`
	UpdatedBy *string                `json:"updatedBy"`
	CanEdit   bool                   `json:"canEdit" doc:"Only central_admin and developer may save or change roles."`
}

// AccessOutput is `ok(await service.get())`.
type AccessOutput struct {
	Body struct {
		Data AccessDataDTO `json:"data"`
	}
}

// AccessRoleChangeDTO is one role of a history entry. The fields are in the order jsonb stores them (shorter keys
// first, then by name), the order the old endpoint sent them in.
type AccessRoleChangeDTO struct {
	Added    []string `json:"added"`
	HomeTo   string   `json:"homeTo"`
	RoleID   string   `json:"roleId"`
	Removed  []string `json:"removed"`
	HomeFrom string   `json:"homeFrom"`
	RoleName *string  `json:"roleName,omitempty" doc:"Only for a custom role: its name at the time."`
}

// AccessRoleEditDTO is what a role_update changed (old RoleEdit).
type AccessRoleEditDTO struct {
	Name             string `json:"name"`
	BaseRole         string `json:"baseRole"`
	PreviousName     string `json:"previousName"`
	PreviousBaseRole string `json:"previousBaseRole"`
}

// AccessHistoryItemDTO is one change of the history (old AccessHistoryItem).
type AccessHistoryItemDTO struct {
	ID       int64                 `json:"id"`
	At       jsjson.Time           `json:"at"`
	By       *string               `json:"by"`
	Action   string                `json:"action" enum:"access_update,role_create,role_update,role_delete"`
	RoleName *string               `json:"roleName" doc:"The name of the role at the time; null for access_update."`
	RoleEdit *AccessRoleEditDTO    `json:"roleEdit" doc:"Only for role_update; null for old rows without the values before."`
	Changes  []AccessRoleChangeDTO `json:"changes"`
}

// AccessHistoryOutput is `ok(await service.history())`.
type AccessHistoryOutput struct {
	Body struct {
		Data []AccessHistoryItemDTO `json:"data"`
	}
}
