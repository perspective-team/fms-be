package sitemap

// Request parsing of the base map routes (M:site-map/basemap.schema.ts): createBasemapSchema, basemapIdSchema and
// partNoSchema. The old zod parse is done by hand in schema order, the first issue wins; issues come from internal/zodx.

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/zodx"
)

const (
	nameMax     = 80
	fileNameMax = 255
	partNoMax   = 128
	msgBadID    = "ID peta dasar tidak valid"
	keyName     = "name"
	keyFileName = "fileName"
	keyBytes    = "bytes"
	keyKind     = "kind"
)

var (
	basemapIDRe = regexp.MustCompile(`^BM-\d{4,}$`)
	kinds       = []string{geo.MapFilePDF, geo.MapFileTIFF}
)

// parseID is basemapIdSchema.parse(raw), a bare parse.
func parseID(raw string) bool { return basemapIDRe.MatchString(raw) }

// parsePartNo is partNoSchema.parse(raw): z.coerce.number().int().min(1).max(128).
func parsePartNo(raw string) (int, *zodx.Issue) {
	n, is := zodx.CoerceInt(raw, 1, false, partNoMax)
	return int(n), is
}

// parseCreate is createBasemapSchema.parse after parseJson: name, fileName, bytes, kind.
func parseCreate(ctx context.Context, raw []byte) (CreateInput, []error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return CreateInput{}, []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
	}
	o, ok := v.(map[string]any)
	if !ok {
		return CreateInput{}, zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(ctx, zodx.Body, "")
	}
	var in CreateInput
	var is *zodx.Issue
	if in.Name, is = trimmed(o, keyName, nameMax); is != nil {
		return CreateInput{}, is.At(ctx, zodx.Body, keyName)
	}
	if in.FileName, is = trimmed(o, keyFileName, fileNameMax); is != nil {
		return CreateInput{}, is.At(ctx, zodx.Body, keyFileName)
	}
	if in.Bytes, is = positiveInt(o, keyBytes); is != nil {
		return CreateInput{}, is.At(ctx, zodx.Body, keyBytes)
	}
	if k, given := o[keyKind]; given {
		s, isString := k.(string)
		if !isString || !slices.Contains(kinds, s) {
			e := zodx.Enum(kinds)
			return CreateInput{}, e.At(ctx, zodx.Body, keyKind)
		}
		in.Kind = s
	}
	return in, nil
}

// trimmed is z.string().trim().min(1).max(hi); lengths count code points.
func trimmed(o map[string]any, key string, hi int) (string, *zodx.Issue) {
	v, ok := o[key]
	s, isString := v.(string)
	if !isString {
		got := "undefined"
		if ok {
			got = zodx.JSType(v)
		}
		is := zodx.InvalidType(zodx.TypeString, got)
		return "", &is
	}
	s = jsstr.Trim(s)
	switch n := jsstr.CodePoints(s); {
	case n < 1:
		is := zodx.StrBound(false, 1)
		return "", &is
	case n > hi:
		is := zodx.StrBound(true, hi)
		return "", &is
	}
	return s, nil
}

// positiveInt is z.number().int().positive(): a number, then the safe integer check, then > 0.
func positiveInt(o map[string]any, key string) (int64, *zodx.Issue) {
	v, ok := o[key]
	f, isNumber := v.(float64)
	var is zodx.Issue
	switch {
	case !isNumber:
		got := "undefined"
		if ok {
			got = zodx.JSType(v)
		}
		is = zodx.InvalidType(zodx.TypeNumber, got)
	case f != math.Trunc(f):
		is = zodx.InvalidType(zodx.TypeInt, zodx.TypeNumber)
	case f > zodx.MaxSafeInt:
		is = zodx.NumBound(zodx.TypeInt, "<=", strconv.FormatInt(zodx.MaxSafeInt, 10))
	case f < -zodx.MaxSafeInt:
		is = zodx.NumBound(zodx.TypeInt, ">=", "-"+strconv.FormatInt(zodx.MaxSafeInt, 10))
	case f <= 0:
		is = zodx.NumBound(zodx.TypeNumber, ">", "0")
	default:
		return int64(f), nil
	}
	return 0, &is
}

// refuseBadID answers basemapIdSchema's 400 from a middleware.
func refuseBadID(ctx huma.Context) {
	zodx.Refuse(ctx, zodx.Custom(ctx.Context(), msgBadID))
}

// checkID is basemapIdSchema.parse(rawId) of the controllers, after requireAccess and before anything else.
func checkID(ctx huma.Context, next func(huma.Context)) {
	if !parseID(ctx.Param("id")) {
		refuseBadID(ctx)
		return
	}
	next(ctx)
}

// checkPart is partController before the body is read: the id, the part number, then a declared length over 8 MiB is
// 413 PART_TOO_BIG (Number(content-length ?? 0): a value that is not a number counts as not too big).
func checkPart(ctx huma.Context, next func(huma.Context)) {
	if !parseID(ctx.Param("id")) {
		refuseBadID(ctx)
		return
	}
	if _, is := parsePartNo(ctx.Param("n")); is != nil {
		zodx.Refuse(ctx, *is)
		return
	}
	if jsstr.ToNumber(ctx.Header("Content-Length")) > PartSize {
		zodx.WriteError(ctx, partTooBig(ctx.Context()))
		return
	}
	next(ctx)
}
