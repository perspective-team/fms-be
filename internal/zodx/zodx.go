// Package zodx makes the validation issues of the old zod schemas (zod 4.6.7 with the `id` locale, A:server/http.ts) in
// both languages, for the routes that cannot let Huma describe their input: Huma's texts and order differ from zod's.
// An Issue becomes the huma.ErrorDetail that httpx prints as "Data yang dikirim tidak valid (path): text." The texts
// were probed with the old repo's zod; each helper says which zod issue it is.
package zodx

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Source prefixes of the Huma error location (httpx drops it and keeps the path).
const (
	Query = "query"
	Body  = "body"
)

// The zod names of the JS types.
const (
	TypeString  = "string"
	TypeNumber  = "number"
	TypeInt     = "int"
	TypeObject  = "object"
	typeNull    = "null"
	typeBoolean = "boolean"
	typeArray   = "array"
)

// MaxSafeInt is Number.MAX_SAFE_INTEGER, the bound of zod's .int().
const MaxSafeInt = 1<<53 - 1

// Bases of the 0x, 0o and 0b prefixes that JS Number() reads.
const (
	hexBase = 16
	octBase = 8
	binBase = 2
)

var numberRe = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$`)

// Issue is one zod issue in both languages.
type Issue struct{ ID, EN string }

// At is the Huma error of the issue in the request language. src is Query or Body, path the zod path joined with dots;
// an empty path (a bare parse of one value) gives no "(path)".
func (i Issue) At(ctx context.Context, src, path string) []error {
	msg := i.ID
	if i18n.LocaleFrom(ctx) == i18n.LocaleEN {
		msg = i.EN
	}
	loc := ""
	if path != "" {
		loc = src + "." + path
	}
	return []error{&huma.ErrorDetail{Location: loc, Message: msg}}
}

// WriteError answers with e straight from a route middleware (before Huma reads the input). It calls e.MarshalJSON, not
// json.Marshal, which would HTML-escape the message again.
func WriteError(ctx huma.Context, e *apperr.Error) {
	b, _ := e.MarshalJSON() // only strings, cannot fail
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(e.GetStatus())
	_, _ = ctx.BodyWriter().Write(b)
}

// Refuse is WriteError of the 400 VALIDATION that the issue of a bare parse (no path) gives:
// "Data yang dikirim tidak valid: text."
func Refuse(ctx huma.Context, i Issue) {
	c := ctx.Context()
	text := i.ID
	if i18n.LocaleFrom(c) == i18n.LocaleEN {
		text = i.EN
	}
	WriteError(ctx, apperr.New(apperr.CodeValidation, i18n.Tr(c, "Data yang dikirim tidak valid{0}: {1}.", "", text), nil))
}

// Custom is a refine or check with a message of the schema: the catalogue translates it, so both languages are the text of
// the request language.
func Custom(ctx context.Context, msg string) Issue {
	t := i18n.Tr(ctx, msg)
	return Issue{ID: t, EN: t}
}

// InvalidType is invalid_type. English always says "received undefined": the old zodMessage rendered the finished issue
// again without its input (see httpx invalidType).
func InvalidType(expected, got string) Issue {
	return Issue{
		ID: "Input tidak valid: diharapkan " + expected + ", diterima " + got,
		EN: "Invalid input: expected " + expected + ", received undefined",
	}
}

// StrBound is too_small (big false) or too_big of the length of a string, inclusive.
func StrBound(big bool, n int) Issue {
	op := strconv.Itoa(n)
	if big {
		return Issue{
			ID: "Terlalu besar: diharapkan string memiliki <=" + op + " karakter",
			EN: "Too big: expected string to have <=" + op + " characters",
		}
	}
	return Issue{
		ID: "Terlalu kecil: diharapkan string memiliki >=" + op + " karakter",
		EN: "Too small: expected string to have >=" + op + " characters",
	}
}

// NumBound is too_small (op ">=" or ">") or too_big (op "<=") of a number or an int; origin is "number" or "int".
func NumBound(origin, op, n string) Issue {
	if strings.HasPrefix(op, "<") {
		return Issue{ID: "Terlalu besar: diharapkan " + origin + " menjadi " + op + n, EN: "Too big: expected " + origin + " to be " + op + n}
	}
	return Issue{ID: "Terlalu kecil: diharapkan " + origin + " menjadi " + op + n, EN: "Too small: expected " + origin + " to be " + op + n}
}

// Enum is invalid_value of z.enum: the values are quoted and joined with "|". A missing key and a value of another type or
// another value all read like this.
func Enum(values []string) Issue {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	list := strings.Join(quoted, "|")
	return Issue{ID: "Pilihan tidak valid: diharapkan salah satu dari " + list, EN: "Invalid option: expected one of " + list}
}

// Pattern is invalid_format of z.string().regex(re) without a message of its own; source is JS RegExp.source.
func Pattern(source string) Issue {
	return Issue{
		ID: "String tidak valid: harus sesuai pola /" + source + "/",
		EN: "Invalid string: must match pattern /" + source + "/",
	}
}

// ISODate is invalid_format of z.iso.date().
var ISODate = Issue{ID: "tanggal format ISO tidak valid", EN: "Invalid ISO date"}

// JSType is zod's name for the type of a decoded JSON value (a float64 is a number).
func JSType(v any) string {
	switch v.(type) {
	case nil:
		return typeNull
	case string:
		return TypeString
	case bool:
		return typeBoolean
	case []any:
		return typeArray
	case map[string]any:
		return TypeObject
	default:
		return TypeNumber
	}
}

// JSNumber is Number(s), what z.coerce.number() does to a string: the JS whitespace is trimmed, "" is 0, "Infinity", the
// 0x, 0o and 0b prefixes and exponents are read, anything else that is not a decimal number is NaN.
func JSNumber(s string) float64 {
	s = jsstr.Trim(s)
	switch s {
	case "":
		return 0
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if len(s) > 2 && s[0] == '0' {
		base := map[byte]int{'x': hexBase, 'X': hexBase, 'o': octBase, 'O': octBase, 'b': binBase, 'B': binBase}[s[1]]
		if base != 0 {
			n, err := strconv.ParseUint(s[2:], base, 64)
			if err != nil {
				return math.NaN()
			}
			return float64(n)
		}
	}
	if !numberRe.MatchString(s) {
		return math.NaN()
	}
	f, _ := strconv.ParseFloat(s, 64) //nolint:errcheck // out of range gives +-Inf like JS, with a range error
	return f
}

// CoerceInt is `z.coerce.number().int().min(min).max(max)`: Number(raw), then the int check (safe integers) and the bounds,
// the first issue wins. minExclusive makes min a `.positive()`-style bound (">" min); max is +Inf for none.
func CoerceInt(raw string, minimum float64, minExclusive bool, maximum float64) (int64, *Issue) {
	f := JSNumber(raw)
	var is Issue
	switch {
	case math.IsNaN(f):
		is = InvalidType(TypeNumber, "NaN")
	case math.IsInf(f, 0):
		is = InvalidType(TypeNumber, TypeNumber)
	case f != math.Trunc(f):
		is = InvalidType(TypeInt, TypeNumber)
	case f > MaxSafeInt:
		is = NumBound(TypeInt, "<=", strconv.FormatInt(MaxSafeInt, 10))
	case f < -MaxSafeInt:
		is = NumBound(TypeInt, ">=", "-"+strconv.FormatInt(MaxSafeInt, 10))
	case minExclusive && f <= minimum:
		is = NumBound(TypeNumber, ">", format(minimum))
	case !minExclusive && f < minimum:
		is = NumBound(TypeNumber, ">=", format(minimum))
	case f > maximum:
		is = NumBound(TypeNumber, "<=", format(maximum))
	default:
		return int64(f), nil
	}
	return 0, &is
}

// ParseID is `z.coerce.number().int().positive()`, the id of a path segment.
func ParseID(raw string) (int64, *Issue) { return CoerceInt(raw, 0, true, math.Inf(1)) }

func format(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
