package activity

import (
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/report"
)

const (
	// PageSize is PAGE_SIZE: the default number of rows ("Muat lebih banyak" asks for more).
	PageSize = 100
	// MaxRows is MAX_ROWS: the most rows on the screen and in the Excel.
	MaxRows = 5000
	// maxUserLen and maxSearchLen are the `.max()` of `user` and `q` (zod counts code points).
	maxUserLen   = 64
	maxSearchLen = 100
	// formatXLSX is the only `format` value that means something.
	formatXLSX = "xlsx"
	// maxSafeInt is Number.MAX_SAFE_INTEGER, the bound of zod's .int().
	maxSafeInt = 1<<53 - 1
	// msgCustomRange is the refine text of limitCustomRange (report.PeriodQuery); a range problem is the last issue zod
	// reports, so Resolve tells it from the others by this text.
	msgCustomRange = "Periode custom maksimal 92 hari, tanggal akhir tidak boleh sebelum tanggal awal"
	listJoin       = ", "
)

// userRe is the `regex` of `user`.
var userRe = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)

// Query is activityQuery (M:activity/activity.schema.ts): the period fields plus `kind`, `user`, `q` and `limit`, and
// `format` that only the controller reads. Like the period it reads the raw query as `Object.fromEntries(searchParams)`
// (the last of a repeated key wins, an empty value is a value), so no field has a Huma enum, format or number type.
type Query struct {
	report.PeriodQuery
	Kind   string `query:"kind" doc:"One of all, auth, failed, change, tablet. Default all."`
	User   string `query:"user" doc:"Filter on one account or operator id (letters, digits, dot, underscore, dash; at most 64)."`
	Q      string `query:"q" doc:"Search text (at most 100 characters), matched against id, name, action, entity id, IP and username. % and _ are plain characters."`
	Limit  string `query:"limit" doc:"Rows to return, 1 to 5000. Default 100. Ignored with format=xlsx, which returns up to 5000 rows."`
	Format string `query:"format" doc:"xlsx returns an Excel file with every row of the filter (up to 5000) instead of JSON. Any other value is ignored."`

	filter Filter
	xlsx   bool
}

// Filter is the parsed query that the service takes.
type Filter struct {
	Period report.PeriodQuery
	Kind   string
	User   string // empty: no filter
	Q      string // empty: no filter
	Limit  int
}

func raw(v url.Values, key string) (string, bool) {
	vals := v[key]
	if len(vals) == 0 {
		return "", false
	}
	return vals[len(vals)-1], true
}

// Resolve checks the query in zod's order: period, from, to, then kind, user, q, limit, and last the custom range. The
// period part (report.PeriodQuery.Resolve) answers its own issues and the range in one go, so a range problem waits
// until the other fields are known to be fine.
func (q *Query) Resolve(ctx huma.Context) []error {
	periodErrs := q.PeriodQuery.Resolve(ctx)
	if len(periodErrs) > 0 && !isRangeIssue(ctx, periodErrs[0]) {
		return periodErrs
	}
	u := ctx.URL()
	v := u.Query()
	q.xlsx = false
	if f, _ := raw(v, "format"); f == formatXLSX {
		q.xlsx = true
	}
	f := Filter{Period: q.PeriodQuery, Kind: filterAll, Limit: PageSize}
	if k, ok := raw(v, "kind"); ok {
		if !slices.Contains(filters, k) {
			return []error{&huma.ErrorDetail{Location: "query.kind", Message: `expected value to be one of "` + strings.Join(filters, listJoin) + `"`, Value: k}}
		}
		f.Kind = k
	}
	var errs []error
	if f.User, errs = textParam(v, "user", maxUserLen, userRe); errs != nil {
		return errs
	}
	if f.Q, errs = textParam(v, "q", maxSearchLen, nil); errs != nil {
		return errs
	}
	switch {
	case q.xlsx: // the controller replaces the limit, whatever the query said
		f.Limit = MaxRows
	default:
		if s, ok := raw(v, "limit"); ok {
			n, errs := intParam("query.limit", s, 1, MaxRows)
			if errs != nil {
				return errs
			}
			f.Limit = n
		}
	}
	if len(periodErrs) > 0 {
		return periodErrs
	}
	q.filter = f
	return nil
}

// isRangeIssue tells the custom range refine from the field issues of the period (a bad `to` date has the same
// location but another text).
func isRangeIssue(ctx huma.Context, err error) bool {
	var d *huma.ErrorDetail
	return errors.As(err, &d) && d.Location == "query.to" && d.Message == i18n.Tr(ctx.Context(), msgCustomRange)
}

// textParam is `z.string().trim().max(n)` plus an optional regex, `.optional()`: the trimmed text, empty when absent.
func textParam(v url.Values, key string, maxLen int, re *regexp.Regexp) (string, []error) {
	s, ok := raw(v, key)
	if !ok {
		return "", nil
	}
	s = jsstr.Trim(s)
	loc := "query." + key
	if jsstr.CodePoints(s) > maxLen {
		return "", []error{&huma.ErrorDetail{Location: loc, Message: "expected length <= " + strconv.Itoa(maxLen), Value: s}}
	}
	if re != nil && !re.MatchString(s) {
		return "", []error{&huma.ErrorDetail{Location: loc, Message: "expected string to match pattern " + re.String(), Value: s}}
	}
	return s, nil
}

// intParam is `z.coerce.number().int().min(lo).max(hi)`: Number(raw), then a safe integer in range. The messages are
// the Huma words httpx renders as zod's text.
// shortcut: JS Number also reads "0x1A", "0b11", "0o7" and "Infinity"; those are refused here (as NaN) with the same
// 400 but another detail text, like report.parseID.
func intParam(loc, rawValue string, lo, hi int) (int, []error) {
	s := jsstr.Trim(rawValue)
	n, err := strconv.ParseFloat(s, 64)
	switch {
	case s == "":
		n, err = 0, nil
	case err != nil || math.IsInf(n, 0) || strings.ContainsAny(s, "xXnN_"):
		return 0, []error{&huma.ErrorDetail{Location: loc, Message: "invalid integer", Value: "not a number"}} // received NaN
	}
	switch {
	case n != math.Trunc(n):
		return 0, []error{&huma.ErrorDetail{Location: loc, Message: "invalid integer", Value: s}}
	case n > maxSafeInt:
		return 0, []error{&huma.ErrorDetail{Location: loc, Message: "expected number <= 9007199254740991"}}
	case n < -maxSafeInt:
		return 0, []error{&huma.ErrorDetail{Location: loc, Message: "expected number >= -9007199254740991"}}
	case n < float64(lo):
		return 0, []error{&huma.ErrorDetail{Location: loc, Message: "expected number >= " + strconv.Itoa(lo)}}
	case n > float64(hi):
		return 0, []error{&huma.ErrorDetail{Location: loc, Message: "expected number <= " + strconv.Itoa(hi)}}
	}
	return int(n), nil
}

// ---- outputs ----

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.

// ActivityActorDTO is `actor` of a row: the account or operator id with the name and role the join found.
type ActivityActorDTO struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
	Role *string `json:"role"`
}

// ActivityItemDTO is one row of the timeline (old ActivityItem).
type ActivityItemDTO struct {
	ID       string            `json:"id" doc:"a<audit id>, s<session id>i (tablet in) or s<session id>o (tablet out)."`
	At       jsjson.Time       `json:"at"`
	Kind     string            `json:"kind" enum:"login,logout,login_failed,change,tablet_in,tablet_out"`
	Actor    *ActivityActorDTO `json:"actor"`
	Action   string            `json:"action"`
	Entity   *string           `json:"entity"`
	EntityID *string           `json:"entityId"`
	IP       *string           `json:"ip"`
	UA       *string           `json:"ua"`
	Data     json.RawMessage   `json:"data" doc:"The audit data object as stored (keys in jsonb order), or {shift, hm} of a tablet row."`
}

// ActivitySummaryDTO is `summary`: the numbers of the whole period, whatever the filters.
type ActivitySummaryDTO struct {
	Logins  int32 `json:"logins"`
	Failed  int32 `json:"failed"`
	Users   int32 `json:"users"`
	Changes int32 `json:"changes"`
	Tablet  int32 `json:"tablet"`
}

// ActivityUserDTO is one choice of the User filter.
type ActivityUserDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

// ActivityDataDTO is the old ActivityData in the key order of the old object (`{ periodLabel, ...list, summary, users }`
// with list `{ total, items }`).
type ActivityDataDTO struct {
	PeriodLabel string             `json:"periodLabel"`
	Total       int32              `json:"total" doc:"Rows that match the filters, before the limit."`
	Items       []ActivityItemDTO  `json:"items"`
	Summary     ActivitySummaryDTO `json:"summary"`
	Users       []ActivityUserDTO  `json:"users"`
}

// ActivityOutputBody is `{ data }` of the JSON answer.
type ActivityOutputBody struct {
	Data ActivityDataDTO `json:"data"`
}
