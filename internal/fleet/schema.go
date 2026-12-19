package fleet

// The request schemas of Setting fleet (M:fleets/fleets.schema.ts): fleetDraftSchema, updateFleetSchema,
// previewFleetSchema and the fleet id of the URL. The old zod parse is done by hand, field by field in schema order, and
// the first issue wins like `err.issues[0]`. Each issue is a huma.ErrorDetail with the final text in the request
// language, so httpx prints it as "Data yang dikirim tidak valid (path): text." The body is read from RawBody, because
// zod's own texts differ from Huma's. internal/fleet/testdata/zod.json is the oracle (testdata/zod-oracle.mjs).
//
// Old behaviour copied (listed in the task report): `.partial()` keeps the defaults of the draft schema, so a PATCH body
// without `truckIds` or `isActive` parses with `truckIds: []` and `isActive: true`, and the refine "Tidak ada yang
// diubah." never fires. A body without the trucks therefore empties the fleet and activates it.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Limits and custom messages of fleets.schema.ts (Indonesian source texts; the catalogue has the English).
const (
	nameMin      = 3
	nameMax      = 60
	maxTruckIDs  = 20
	keyPrefix    = "body"
	typeObject   = "object"
	typeArray    = "array"
	typeString   = "string"
	typeBoolean  = "boolean"
	msgNameMin   = "Isi nama fleet minimal 3 huruf."
	msgNameMax   = "Nama fleet maksimal 60 huruf."
	msgMaterial  = "Material tidak valid"
	msgGeofence  = "ID geofence tidak valid"
	keyFront     = "loadGeofenceId"
	keyMaterial  = "materialCode"
	keyDump      = "dumpGeofenceId"
	keyTrucks    = "truckIds"
	keyIsActive  = "isActive"
	keyName      = "name"
	keyConfirm   = "confirmRouteChange"
	keyFleetID   = "fleetId"
	materialExpr = `^[A-Z][A-Z0-9_]{1,9}$`
	geofenceExpr = `^GF-[A-Z0-9-]+$`
)

var (
	materialRe = regexp.MustCompile(materialExpr)
	geofenceRe = regexp.MustCompile(geofenceExpr)
)

// DraftInput is FleetDraftInput: a new fleet after the parse (name trimmed, defaults filled).
type DraftInput struct {
	Name           string   `json:"name"`
	LoadGeofenceID string   `json:"loadGeofenceId"`
	MaterialCode   string   `json:"materialCode"`
	DumpGeofenceID string   `json:"dumpGeofenceId"`
	TruckIDs       []string `json:"truckIds"`
	IsActive       bool     `json:"isActive"`
}

// UpdateInput is UpdateFleetInput: nil fields were not sent. The handler's parse always fills TruckIDs and IsActive
// (the old defaults, see above); a caller inside the service (RefreshFleetRoutes) leaves them nil to keep the fleet's own.
type UpdateInput struct {
	Name               *string   `json:"name,omitempty"`
	LoadGeofenceID     *string   `json:"loadGeofenceId,omitempty"`
	MaterialCode       *string   `json:"materialCode,omitempty"`
	DumpGeofenceID     *string   `json:"dumpGeofenceId,omitempty"`
	TruckIDs           *[]string `json:"truckIds,omitempty"`
	IsActive           *bool     `json:"isActive,omitempty"`
	ConfirmRouteChange bool      `json:"confirmRouteChange"`
}

// PreviewInput is PreviewFleetInput after the parse.
type PreviewInput struct {
	LoadGeofenceID string   `json:"loadGeofenceId"`
	MaterialCode   string   `json:"materialCode"`
	DumpGeofenceID string   `json:"dumpGeofenceId"`
	TruckIDs       []string `json:"truckIds"`
	FleetID        *string  `json:"fleetId,omitempty"`
}

// zod makes the issues of one request, in its language.
type zod struct {
	ctx context.Context
	loc i18n.Locale
}

func newZod(ctx context.Context) zod { return zod{ctx: ctx, loc: i18n.LocaleFrom(ctx)} }

// issue is one finished text. path is the zod path joined with dots, empty for the root.
func (z zod) issue(path, id, en string) *huma.ErrorDetail {
	loc := keyPrefix
	if path != "" {
		loc += "." + path
	}
	text := id
	if z.loc == i18n.LocaleEN {
		text = en
	}
	return &huma.ErrorDetail{Location: loc, Message: text}
}

// noCatalogue are the messages of the schema that the old dictionary has no English for. The old zodMessage then fell back
// to zod's own English text of the issue, which is what these are (the oracle shows them).
var noCatalogue = map[string]string{
	msgNameMax:     "Too big: expected string to have <=" + strconv.Itoa(nameMax) + " characters",
	msgMaterial:    "Invalid string: must match pattern /" + materialExpr + "/",
	msgImportEmpty: "Too small: expected array to have >=1 items",
	msgImportMany:  "Too big: expected array to have <=" + strconv.Itoa(importMaxItems) + " items",
}

// custom is an issue with a message of the schema, translated by the catalogue (or by zod, see noCatalogue).
func (z zod) custom(path, msg string) *huma.ErrorDetail {
	if en, ok := noCatalogue[msg]; ok {
		return z.issue(path, msg, en)
	}
	t := i18n.Tr(z.ctx, msg)
	return z.issue(path, t, t)
}

// received is zod's name of the JS type of a value; present is false for a missing key (undefined).
func received(v any, present bool) string {
	switch v.(type) {
	case nil:
		if !present {
			return "undefined"
		}
		return "null"
	case string:
		return typeString
	case bool:
		return typeBoolean
	case float64:
		return "number"
	case []any:
		return typeArray
	default:
		return typeObject
	}
}

// invalidType is zod's invalid_type. English always says "received undefined": the old zodMessage re-rendered the
// issue without its input (see httpx invalidType).
func (z zod) invalidType(path, expected string, v any, present bool) *huma.ErrorDetail {
	return z.issue(path,
		fmt.Sprintf("Input tidak valid: diharapkan %s, diterima %s", expected, received(v, present)),
		fmt.Sprintf("Invalid input: expected %s, received undefined", expected))
}

// tooManyItems is too_big of an array.
func (z zod) tooManyItems(path string, limit int) *huma.ErrorDetail {
	n := strconv.Itoa(limit)
	return z.issue(path, "Terlalu besar: diharapkan array memiliki <="+n+" item", "Too big: expected array to have <="+n+" items")
}

// badJSON is parseJson's 400 for a body that is not JSON (an empty body too).
func badJSON(ctx context.Context) error {
	return apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
}

// object reads the body as a JSON object (z.object: anything else is invalid_type).
func (z zod) object(raw []byte) (map[string]any, []error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, []error{badJSON(z.ctx)}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, []error{z.invalidType("", typeObject, v, true)}
	}
	return m, nil
}

// pattern is `z.string().regex(re, msg)` of the field key.
func (z zod) pattern(m map[string]any, key string, re *regexp.Regexp, msg string) (string, *huma.ErrorDetail) {
	v, present := m[key]
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(key, typeString, v, present)
	}
	if !re.MatchString(s) {
		return "", z.custom(key, msg)
	}
	return s, nil
}

// idParam is a bare `schema.parse(value)` of a URL id: no path in the message.
func (z zod) idParam(value string, re *regexp.Regexp, msg string) []error {
	if re.MatchString(value) {
		return nil
	}
	return []error{z.custom("", msg)}
}

// fleetIDParam is fleetIdSchema.parse(rawId).
func (z zod) fleetIDParam(value string) []error {
	return z.idParam(value, dispatch.FleetIDRe, dispatch.MsgFleetID)
}

// name is z.string().trim().min(3, msg).max(60, msg); zod counts code points.
func (z zod) name(m map[string]any) (string, *huma.ErrorDetail) {
	v, present := m[keyName]
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(keyName, typeString, v, present)
	}
	s = jsstr.Trim(s)
	switch n := jsstr.CodePoints(s); {
	case n < nameMin:
		return "", z.custom(keyName, msgNameMin)
	case n > nameMax:
		return "", z.custom(keyName, msgNameMax)
	}
	return s, nil
}

func (z zod) unitID(m map[string]any, key string) (string, *huma.ErrorDetail) {
	return z.pattern(m, key, dispatch.UnitIDRe, dispatch.MsgUnitID)
}

// truckIDs is `z.array(unitIdSchema).max(20).default([])`: a missing key is []; the length check comes before the
// items (the oracle shows too_big first even when an item is bad).
func (z zod) truckIDs(m map[string]any) ([]string, *huma.ErrorDetail) {
	v, present := m[keyTrucks]
	if !present {
		return []string{}, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, z.invalidType(keyTrucks, typeArray, v, true)
	}
	if len(list) > maxTruckIDs {
		return nil, z.tooManyItems(keyTrucks, maxTruckIDs)
	}
	out := make([]string, 0, len(list))
	for i, item := range list {
		path := keyTrucks + "." + strconv.Itoa(i)
		s, ok := item.(string)
		if !ok {
			return nil, z.invalidType(path, typeString, item, true)
		}
		if !dispatch.UnitIDRe.MatchString(s) {
			return nil, z.custom(path, dispatch.MsgUnitID)
		}
		out = append(out, s)
	}
	return out, nil
}

// boolean is `z.boolean().default(def)`: a missing key is def.
func (z zod) boolean(m map[string]any, key string, def bool) (bool, *huma.ErrorDetail) {
	v, present := m[key]
	if !present {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, z.invalidType(key, typeBoolean, v, true)
	}
	return b, nil
}

// draft is fleetDraftSchema.parse: fields in schema order.
func (z zod) draft(raw []byte) (DraftInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return DraftInput{}, errs
	}
	return z.draftFields(m)
}

// draftFields checks the fields of a draft object (also one item of the import body).
func (z zod) draftFields(m map[string]any) (DraftInput, []error) {
	var in DraftInput
	var e *huma.ErrorDetail
	steps := []func(){
		func() { in.Name, e = z.name(m) },
		func() { in.LoadGeofenceID, e = z.pattern(m, keyFront, geofenceRe, msgGeofence) },
		func() { in.MaterialCode, e = z.pattern(m, keyMaterial, materialRe, msgMaterial) },
		func() { in.DumpGeofenceID, e = z.pattern(m, keyDump, geofenceRe, msgGeofence) },
		func() { in.TruckIDs, e = z.truckIDs(m) },
		func() { in.IsActive, e = z.boolean(m, keyIsActive, true) },
	}
	for _, step := range steps {
		if step(); e != nil {
			return DraftInput{}, []error{e}
		}
	}
	return in, nil
}

// update is updateFleetSchema.parse: the draft fields (each only when sent, except the two with a default), then
// confirmRouteChange. The refine never fires (see the file comment).
func (z zod) update(raw []byte) (UpdateInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return UpdateInput{}, errs
	}
	var in UpdateInput
	optional := func(key string, dst **string, parse func() (string, *huma.ErrorDetail)) *huma.ErrorDetail {
		if _, given := m[key]; !given {
			return nil
		}
		s, e := parse()
		if e == nil {
			*dst = &s
		}
		return e
	}
	steps := []func() *huma.ErrorDetail{
		func() *huma.ErrorDetail {
			return optional(keyName, &in.Name, func() (string, *huma.ErrorDetail) { return z.name(m) })
		},
		func() *huma.ErrorDetail {
			return optional(keyFront, &in.LoadGeofenceID, func() (string, *huma.ErrorDetail) {
				return z.pattern(m, keyFront, geofenceRe, msgGeofence)
			})
		},
		func() *huma.ErrorDetail {
			return optional(keyMaterial, &in.MaterialCode, func() (string, *huma.ErrorDetail) {
				return z.pattern(m, keyMaterial, materialRe, msgMaterial)
			})
		},
		func() *huma.ErrorDetail {
			return optional(keyDump, &in.DumpGeofenceID, func() (string, *huma.ErrorDetail) {
				return z.pattern(m, keyDump, geofenceRe, msgGeofence)
			})
		},
		func() *huma.ErrorDetail {
			ids, e := z.truckIDs(m)
			in.TruckIDs = &ids
			return e
		},
		func() *huma.ErrorDetail {
			b, e := z.boolean(m, keyIsActive, true)
			in.IsActive = &b
			return e
		},
		func() *huma.ErrorDetail {
			b, e := z.boolean(m, keyConfirm, false)
			in.ConfirmRouteChange = b
			return e
		},
	}
	for _, step := range steps {
		if e := step(); e != nil {
			return UpdateInput{}, []error{e}
		}
	}
	return in, nil
}

// preview is previewFleetSchema.parse: the draft without name and isActive, then the optional fleetId.
func (z zod) preview(raw []byte) (PreviewInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return PreviewInput{}, errs
	}
	var in PreviewInput
	var e *huma.ErrorDetail
	steps := []func(){
		func() { in.LoadGeofenceID, e = z.pattern(m, keyFront, geofenceRe, msgGeofence) },
		func() { in.MaterialCode, e = z.pattern(m, keyMaterial, materialRe, msgMaterial) },
		func() { in.DumpGeofenceID, e = z.pattern(m, keyDump, geofenceRe, msgGeofence) },
		func() { in.TruckIDs, e = z.truckIDs(m) },
		func() {
			if _, given := m[keyFleetID]; given {
				var id string
				if id, e = z.pattern(m, keyFleetID, dispatch.FleetIDRe, dispatch.MsgFleetID); e == nil {
					in.FleetID = &id
				}
			}
		},
	}
	for _, step := range steps {
		if step(); e != nil {
			return PreviewInput{}, []error{e}
		}
	}
	return in, nil
}
