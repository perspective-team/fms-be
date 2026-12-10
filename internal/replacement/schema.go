package replacement

// The zod schemas of M:replacements/replacements.schema.ts, parsed by hand like zod (first issue in key order wins) with
// the texts of internal/zodx. Bodies are read from RawBody, not by Huma, because zod's texts differ from Huma's.

import (
	"context"
	"encoding/json"
	"math"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/zodx"
)

const (
	keyUnitID      = "unitId"
	keyBroken      = "brokenUnitId"
	keyReplacement = "replacementUnitId"
	keyBreakdownID = "breakdownId"
)

// object is parseJson plus `z.object(...)`: not JSON is the 400 of parseJson, other JSON than an object invalid_type.
// shortcut: a number out of float64 range ("1e400") reads as not JSON here (Infinity in JS); no real client sends one.
func object(ctx context.Context, raw []byte) (map[string]any, []error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(ctx, zodx.Body, "")
	}
	return m, nil
}

// unitID is unitIdSchema on a decoded value: present, a string, matching UNIT_ID_RE.
func unitID(ctx context.Context, v any, given bool) (string, *zodx.Issue) {
	if !given {
		is := zodx.InvalidType(zodx.TypeString, "undefined")
		return "", &is
	}
	s, ok := v.(string)
	if !ok {
		is := zodx.InvalidType(zodx.TypeString, zodx.JSType(v))
		return "", &is
	}
	if !dispatch.UnitIDRe.MatchString(s) {
		is := zodx.Custom(ctx, dispatch.MsgUnitID)
		return "", &is
	}
	return s, nil
}

// ReplacementsInput is GET /api/dispatch/replacements?unitId=: `replacementsQuerySchema.parse(Object.fromEntries(...))`.
type ReplacementsInput struct {
	UnitID string `query:"unitId" doc:"Unit code of the unit in breakdown, for example DT-204."`
	unitID string
}

// Resolve checks unitId (the last value of a repeated key, like Object.fromEntries).
func (in *ReplacementsInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	vals, given := u.Query()[keyUnitID]
	var v any
	if given {
		v = vals[len(vals)-1]
	}
	id, is := unitID(ctx.Context(), v, given)
	if is != nil {
		return is.At(ctx.Context(), zodx.Query, keyUnitID)
	}
	in.unitID = id
	return nil
}

// ReplaceRequest is POST /api/dispatch/replace: replaceSchema `{ brokenUnitId, replacementUnitId }`.
type ReplaceRequest struct {
	RawBody []byte
	in      ReplaceInput
}

// Resolve parses the body.
func (r *ReplaceRequest) Resolve(ctx huma.Context) []error {
	c := ctx.Context()
	o, errs := object(c, r.RawBody)
	if errs != nil {
		return errs
	}
	for _, key := range []string{keyBroken, keyReplacement} {
		v, given := o[key]
		id, is := unitID(c, v, given)
		if is != nil {
			return is.At(c, zodx.Body, key)
		}
		if key == keyBroken {
			r.in.BrokenUnitID = id
		} else {
			r.in.ReplacementUnitID = id
		}
	}
	return nil
}

// ReturnRequest is POST /api/dispatch/replace/return: returnLoaderSchema `{ breakdownId: z.number().int().positive() }`.
type ReturnRequest struct {
	RawBody     []byte
	breakdownID int64
}

// Resolve parses the body.
func (r *ReturnRequest) Resolve(ctx huma.Context) []error {
	c := ctx.Context()
	o, errs := object(c, r.RawBody)
	if errs != nil {
		return errs
	}
	v, given := o[keyBreakdownID]
	var is zodx.Issue
	n, isNum := v.(float64)
	switch {
	case !given:
		is = zodx.InvalidType(zodx.TypeNumber, "undefined")
	case !isNum:
		is = zodx.InvalidType(zodx.TypeNumber, zodx.JSType(v))
	case n != math.Trunc(n):
		is = zodx.InvalidType(zodx.TypeInt, zodx.TypeNumber)
	case n > zodx.MaxSafeInt:
		is = zodx.NumBound(zodx.TypeInt, "<=", strconv.Itoa(zodx.MaxSafeInt))
	case n < -zodx.MaxSafeInt:
		is = zodx.NumBound(zodx.TypeInt, ">=", strconv.Itoa(-zodx.MaxSafeInt))
	case n <= 0:
		is = zodx.NumBound(zodx.TypeNumber, ">", "0")
	default:
		r.breakdownID = int64(n)
		return nil
	}
	return is.At(c, zodx.Body, keyBreakdownID)
}
