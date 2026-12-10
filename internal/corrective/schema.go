package corrective

// Request parsing of the corrective action routes: actionCreateSchema (the Overview period fields plus the action, with
// limitCustomRange), actionPatchSchema and actionIdParam (M:corrective-actions/corrective-actions.schema.ts). The old zod
// parse is done by hand, field by field in schema order, and the first issue wins like `err.issues[0]`; the issues come
// from internal/zodx. The body is read from RawBody and not by Huma, because zod's own texts and its custom messages
// differ from Huma's. The texts were probed with the old repo's zod 4.6.7 for every rule below.

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// The old zod messages (the schema's own texts, translated by the catalogue).
const (
	msgProblem     = "Kendala tidak dikenal"
	msgTitleMin    = "Judul minimal 3 huruf"
	msgTitleMax    = "Judul maksimal 120 huruf"
	msgDescMax     = "Deskripsi maksimal 1000 huruf"
	msgPICMin      = "PIC minimal 2 huruf"
	msgPICMax      = "PIC maksimal 80 huruf"
	msgDue         = "Tanggal jatuh tempo tidak valid"
	msgNothing     = "Tidak ada yang diubah"
	msgCustomRange = "Periode custom maksimal 92 hari, tanggal akhir tidak boleh sebelum tanggal awal"
)

// Limits of the schema.
const (
	titleMin, titleMax = 3, 120
	descMax            = 1000
	picMin, picMax     = 2, 80
	secondsPerDay      = 86_400
	keyTitle           = "title"
	keyDescription     = "description"
	keyPIC             = "pic"
	keyDueDate         = "dueDate"
	keyStatus          = "status"
)

var (
	// problemKeyRe is `/^(dc|bd):[A-Z0-9]{2,8}$/`.
	problemKeyRe = regexp.MustCompile(`^(?:dc|bd):[A-Z0-9]{2,8}$`)
	// presets are PERIOD_PRESETS and statuses ACTION_STATUSES, in schema order (the issue lists them).
	presets  = []string{report.PresetShift, report.PresetToday, report.Preset7d, report.Preset30d, report.PresetMTD, report.PresetCustom}
	statuses = []string{"open", "in_progress", "done"}
)

// parser reads the JSON object of a body the way zod does.
type parser struct {
	ctx context.Context
	o   map[string]any
}

// object is `z.object(...)`: a body that is not JSON is parseJson's 400, any other JSON than an object is invalid_type.
// shortcut: a number out of float64 range ("1e400") is a parse error here (400 "not JSON") and Infinity in JS (a zod
// issue), and a UTF-8 BOM before the JSON is refused here while Request.json() strips it; no real client sends these.
func object(ctx context.Context, raw []byte) (parser, []error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return parser{}, []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return parser{}, zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(ctx, zodx.Body, "")
	}
	return parser{ctx: ctx, o: m}, nil
}

// text is `z.string()`: the key must be there and a string.
func (p parser) text(key string) (string, *zodx.Issue) {
	v, ok := p.o[key]
	if !ok {
		is := zodx.InvalidType(zodx.TypeString, "undefined")
		return "", &is
	}
	s, isString := v.(string)
	if !isString {
		is := zodx.InvalidType(zodx.TypeString, zodx.JSType(v))
		return "", &is
	}
	return s, nil
}

// trimmed is `z.string().trim().min(lo, msgLo).max(hi, msgHi)` (lo 0 means no minimum); lengths count code points.
func (p parser) trimmed(key string, lo, hi int, msgLo, msgHi string) (string, *zodx.Issue) {
	s, is := p.text(key)
	if is != nil {
		return "", is
	}
	s = jsstr.Trim(s)
	n := jsstr.CodePoints(s)
	switch {
	case lo > 0 && n < lo:
		c := zodx.Custom(p.ctx, msgLo)
		return "", &c
	case n > hi:
		c := zodx.Custom(p.ctx, msgHi)
		return "", &c
	}
	return s, nil
}

// isoDate is `z.iso.date()`, or with a message of its own (every failure of that schema shows the message, the type check
// too): the key must be a string holding a real calendar date.
func (p parser) isoDate(key, msg string) (string, *zodx.Issue) {
	s, is := p.text(key)
	switch {
	case msg != "" && (is != nil || !validDate(s)):
		c := zodx.Custom(p.ctx, msg)
		return "", &c
	case is != nil:
		return "", is
	case !validDate(s):
		return "", &zodx.ISODate
	}
	return s, nil
}

func validDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// enum is `z.enum(values)`: a missing key, another type and another value are all invalid_value.
func (p parser) enum(key string, values []string) (string, *zodx.Issue) {
	if s, ok := p.o[key].(string); ok && slices.Contains(values, s) {
		return s, nil
	}
	is := zodx.Enum(values)
	return "", &is
}

// parseCreate is actionCreateSchema.parse: period, from, to, problemKey, title, description, pic, dueDate, then the
// refine of limitCustomRange (a custom `to` needs `from`, not before it, under 92 days).
func parseCreate(ctx context.Context, raw []byte) (CreateInput, []error) {
	p, errs := object(ctx, raw)
	if errs != nil {
		return CreateInput{}, errs
	}
	in := CreateInput{Period: report.PeriodQuery{Period: report.PresetToday}}
	var is *zodx.Issue
	var path string
	steps := []struct {
		key string
		run func()
	}{
		{"period", func() {
			if _, given := p.o["period"]; given { // default('today')
				in.Period.Period, is = p.enum("period", presets)
			}
		}},
		{"from", func() { in.Period.From, is = p.optionalDate("from") }},
		{"to", func() { in.Period.To, is = p.optionalDate("to") }},
		{"problemKey", func() {
			if in.ProblemKey, is = p.text("problemKey"); is == nil && !problemKeyRe.MatchString(in.ProblemKey) {
				c := zodx.Custom(ctx, msgProblem)
				is = &c
			}
		}},
		{keyTitle, func() { in.Title, is = p.trimmed(keyTitle, titleMin, titleMax, msgTitleMin, msgTitleMax) }},
		{keyDescription, func() {
			if _, given := p.o[keyDescription]; given {
				var d string
				if d, is = p.trimmed(keyDescription, 0, descMax, "", msgDescMax); is == nil {
					in.Description = &d
				}
			}
		}},
		{keyPIC, func() { in.PIC, is = p.trimmed(keyPIC, picMin, picMax, msgPICMin, msgPICMax) }},
		{keyDueDate, func() { in.DueDate, is = p.isoDate(keyDueDate, msgDue) }},
	}
	for _, st := range steps {
		path = st.key
		if st.run(); is != nil {
			return CreateInput{}, is.At(ctx, zodx.Body, path)
		}
	}
	if !customRangeOK(in.Period) {
		return CreateInput{}, zodx.Custom(ctx, msgCustomRange).At(ctx, zodx.Body, "to")
	}
	return in, nil
}

// optionalDate is `z.iso.date().optional()`: "" when the key is missing.
func (p parser) optionalDate(key string) (string, *zodx.Issue) {
	if _, given := p.o[key]; !given {
		return "", nil
	}
	return p.isoDate(key, "")
}

// customRangeOK is the refine of limitCustomRange: only a custom period with a `to` is checked (the dates are valid here).
func customRangeOK(q report.PeriodQuery) bool {
	if q.Period != report.PresetCustom || q.To == "" {
		return true
	}
	if q.From == "" {
		return false
	}
	from, _ := time.Parse(time.DateOnly, q.From)
	to, _ := time.Parse(time.DateOnly, q.To)
	days := (to.Unix() - from.Unix()) / secondsPerDay // both are UTC midnights, so an exact number of days
	return days >= 0 && days < report.MaxCustomDays
}

// parsePatch is actionPatchSchema.parse: every field optional (a key that is sent must be valid, null is not), then at least
// one key.
func parsePatch(ctx context.Context, raw []byte) (Patch, []error) {
	p, errs := object(ctx, raw)
	if errs != nil {
		return Patch{}, errs
	}
	var out Patch
	var is *zodx.Issue
	steps := []struct {
		key string
		run func()
	}{
		{keyTitle, func() {
			var s string
			if s, is = p.trimmed(keyTitle, titleMin, titleMax, msgTitleMin, msgTitleMax); is == nil {
				out.Title = &s
			}
		}},
		{keyDescription, func() {
			var s string
			if s, is = p.trimmed(keyDescription, 0, descMax, "", msgDescMax); is == nil {
				out.Description, out.SetDescription = &s, true
			}
		}},
		{keyPIC, func() {
			var s string
			if s, is = p.trimmed(keyPIC, picMin, picMax, msgPICMin, msgPICMax); is == nil {
				out.Pic = &s
			}
		}},
		{keyDueDate, func() {
			var s string
			if s, is = p.isoDate(keyDueDate, msgDue); is == nil {
				out.DueDate = &s
			}
		}},
		{keyStatus, func() {
			var s string
			if s, is = p.enum(keyStatus, statuses); is == nil {
				out.Status = &s
			}
		}},
	}
	given := 0
	for _, st := range steps {
		if _, ok := p.o[st.key]; !ok {
			continue
		}
		if st.run(); is != nil {
			return Patch{}, is.At(ctx, zodx.Body, st.key)
		}
		given++
	}
	if given == 0 { // refine: at least one key
		return Patch{}, zodx.Custom(ctx, msgNothing).At(ctx, zodx.Body, "")
	}
	return out, nil
}

// CreateRequest is POST /api/corrective-actions.
type CreateRequest struct {
	RawBody []byte
	in      CreateInput
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *CreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = parseCreate(ctx.Context(), r.RawBody)
	return errs
}

// UpdateRequest is PATCH /api/corrective-actions/{id}. The old controller checked the id before it read the body; the
// route middleware checkID answers a bad id before Huma reads the body (an empty body is Huma's 400 otherwise).
type UpdateRequest struct {
	ID      string `path:"id" doc:"Corrective action id (a positive integer)."`
	RawBody []byte
	id      int64
	patch   Patch
}

// Resolve is actionIdParam.parse(id), a bare parse (no "(path)"), then the body.
func (r *UpdateRequest) Resolve(ctx huma.Context) []error {
	id, is := zodx.ParseID(r.ID)
	if is != nil {
		return is.At(ctx.Context(), zodx.Body, "")
	}
	r.id = id
	var errs []error
	r.patch, errs = parsePatch(ctx.Context(), r.RawBody)
	return errs
}

// checkID is actionIdParam.parse(rawId) of the update controller, which ran after requireAccess and before the body was read.
func checkID(ctx huma.Context, next func(huma.Context)) {
	if _, is := zodx.ParseID(ctx.Param("id")); is != nil {
		zodx.Refuse(ctx, *is)
		return
	}
	next(ctx)
}
