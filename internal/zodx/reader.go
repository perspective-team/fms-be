package zodx

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"slices"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Reader reads the keys of one object in schema order and keeps the first issue, like `err.issues[0]`. Check Errs at the
// end: after an issue the values are the zero value or the refused one.
type Reader struct {
	Errs []error

	ctx context.Context
	src string
	m   map[string]any
}

// ReadBody is z.object() over a JSON body: a body that is not JSON is parseJson's 400, another JSON value invalid_type.
// shortcut: "1e400" is no JSON here (400) and Infinity in JS (a zod issue), no real client sends it.
func ReadBody(ctx context.Context, raw []byte) *Reader {
	r := &Reader{ctx: ctx, src: Body}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		r.Errs = []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
		return r
	}
	m, ok := v.(map[string]any)
	if !ok {
		r.Fail(InvalidType(TypeObject, JSType(v)), "")
	}
	r.m = m
	return r
}

// ReadQuery is z.object() over Object.fromEntries(searchParams): the last value of a key wins.
func ReadQuery(ctx context.Context, q url.Values) *Reader {
	r := &Reader{ctx: ctx, src: Query, m: map[string]any{}}
	for k, v := range q {
		r.m[k] = v[len(v)-1]
	}
	return r
}

// Fail records the issue of a key unless there already is one.
func (r *Reader) Fail(i Issue, key string) {
	if r.Errs == nil {
		r.Errs = i.At(r.ctx, r.src, key)
	}
}

// Custom is Fail with a message of the schema.
func (r *Reader) Custom(msg, key string) { r.Fail(Custom(r.ctx, msg), key) }

// Is tells whether the key holds exactly this text (the discriminator of a union).
func (r *Reader) Is(key, value string) bool { return r.m[key] == value }

// Null tells whether the key is there and null: the answer of .nullable().
func (r *Reader) Null(key string) bool {
	v, ok := r.m[key]
	return ok && v == nil
}

// Text is z.string().
func (r *Reader) Text(key string) string {
	v, ok := r.m[key]
	s, isText := v.(string)
	if !isText {
		r.Fail(InvalidType(TypeString, Received(v, ok)), key)
	}
	return s
}

// Length is .min(lo).max(hi) of a string that was read.
func (r *Reader) Length(key, s string, lo, hi int) {
	switch n := jsstr.CodePoints(s); {
	case n < lo:
		r.Fail(StrBound(false, lo), key)
	case n > hi:
		r.Fail(StrBound(true, hi), key)
	}
}

// Filled is z.string().min(1).
func (r *Reader) Filled(key string) string {
	s := r.Text(key)
	r.Length(key, s, 1, math.MaxInt)
	return s
}

// FilledOrNull is z.string().min(1).nullable().
func (r *Reader) FilledOrNull(key string) *string {
	if r.Null(key) {
		return nil
	}
	s := r.Filled(key)
	return &s
}

// Note is z.string().trim().max(hi).optional() stored as `value || null`: nil when missing or blank.
func (r *Reader) Note(key string, hi int) *string {
	if _, ok := r.m[key]; !ok {
		return nil
	}
	s := jsstr.Trim(r.Text(key))
	r.Length(key, s, 0, hi)
	if s == "" {
		return nil
	}
	return &s
}

// Enum is z.enum(values).
func (r *Reader) Enum(key string, values []string) string {
	s, _ := r.m[key].(string)
	if !slices.Contains(values, s) {
		r.Fail(Enum(values), key)
	}
	return s
}

// Number is z.number().
func (r *Reader) Number(key string) float64 {
	v, ok := r.m[key]
	f, isNumber := v.(float64)
	if !isNumber {
		r.Fail(InvalidType(TypeNumber, Received(v, ok)), key)
	}
	return f
}

// Between is z.number().min(lo).max(hi).
func (r *Reader) Between(key string, lo, hi float64) float64 {
	f := r.Number(key)
	switch {
	case f < lo:
		r.Fail(NumBound(TypeNumber, ">=", format(lo)), key)
	case f > hi:
		r.Fail(NumBound(TypeNumber, "<=", format(hi)), key)
	}
	return f
}

// BetweenOrNull is z.number().min(lo).max(hi).nullable().
func (r *Reader) BetweenOrNull(key string, lo, hi float64) *float64 {
	if r.Null(key) {
		return nil
	}
	f := r.Between(key, lo, hi)
	return &f
}

// ID is z.number().int().positive().
func (r *Reader) ID(key string) int64 {
	n, is := checkInt(r.Number(key), 0, true, math.Inf(1))
	if is != nil {
		r.Fail(*is, key)
	}
	return n
}
