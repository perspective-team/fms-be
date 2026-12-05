package httpx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
)

// reason is one validation problem in both languages. The wording copies Zod v4 `locales/id` and
// `locales/en`, which the old backend showed. field is an extra path segment (a missing property),
// noPath drops the path (Zod reports unrecognized keys without one).
type reason struct {
	id, en, field string
	noPath        bool
}

type reasonRule struct {
	re *regexp.Regexp
	fn func(m []string, d *huma.ErrorDetail) reason
}

const (
	idInvalidType = "Input tidak valid: diharapkan %s, diterima %s"
	enInvalidType = "Invalid input: expected %s, received %s"
	typeNumber    = "number"
	typeString    = "string"
	typeBoolean   = "boolean"
	typeInt       = "int"
	typeArray     = "array"
)

// invalidType is zod's invalid_type text. The English one always says "received undefined": the old zodMessage
// (A:server/http.ts) rendered zod's built-in messages in Indonesian during the parse, and for English re-rendered
// the finished issue with z.locales.en(), which no longer carries the input.
func invalidType(expected, received string) reason {
	return reason{id: fmt.Sprintf(idInvalidType, expected, received), en: fmt.Sprintf(enInvalidType, expected, "undefined")}
}

// parsedType is Zod's name for the JS type of the value Huma reports back (JSON decoded or a raw string).
func parsedType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return typeString
	case bool:
		return typeBoolean
	case []any:
		return typeArray
	case map[string]any:
		return "object"
	default:
		return typeNumber
	}
}

type unit struct{ id, en string }

var units = map[string]unit{
	typeString: {"karakter", "characters"},
	typeArray:  {"item", "items"},
}

// bound renders too_small / too_big. op is Huma's operator (">=", "<", ...), origin the Zod origin.
func bound(op, origin, n string) reason {
	idHead, enHead := "Terlalu besar", "Too big"
	if strings.HasPrefix(op, ">") {
		idHead, enHead = "Terlalu kecil", "Too small"
	}
	if u, ok := units[origin]; ok {
		return reason{
			id: fmt.Sprintf("%s: diharapkan %s memiliki %s%s %s", idHead, origin, op, n, u.id),
			en: fmt.Sprintf("%s: expected %s to have %s%s %s", enHead, origin, op, n, u.en),
		}
	}
	return reason{
		id: fmt.Sprintf("%s: diharapkan %s menjadi %s%s", idHead, origin, op, n),
		en: fmt.Sprintf("%s: expected %s to be %s%s", enHead, origin, op, n),
	}
}

var boundOrigins = map[string]string{"array length": typeArray, "length": typeString, "number": typeNumber}

// formats maps a Huma format message prefix to Zod's format name (id, en). Order matters: date-time before date.
var formats = []struct {
	prefix string
	id, en string
}{
	{"expected string to be RFC 5322 email", "alamat email", "email address"},
	{"expected string to be RFC 3339 date-time", "tanggal dan waktu format ISO", "ISO datetime"},
	{"expected string to be RFC 3339 date", "tanggal format ISO", "ISO date"},
	{"expected string to be RFC 3339 time", "jam format ISO", "ISO time"},
	{"expected duration:", "durasi format ISO", "ISO duration"},
	{"expected string to be RFC 4122 uuid", "UUID", "UUID"},
	{"expected string to be RFC 3986", "URL", "URL"},
	{"expected string to be RFC 2673 ipv4", "alamat IPv4", "IPv4 address"},
	{"expected string to be RFC 2373 ipv6", "alamat IPv6", "IPv6 address"},
}

func formatReason(msg string) (reason, bool) {
	for _, f := range formats {
		if strings.HasPrefix(msg, f.prefix) {
			return reason{id: f.id + " tidak valid", en: "Invalid " + f.en}, true
		}
	}
	return reason{}, false
}

func enumReason(joined string, v any) reason {
	vals := strings.Split(joined, ", ")
	if _, isString := v.(string); isString {
		for i := range vals {
			vals[i] = `"` + vals[i] + `"`
		}
	}
	if len(vals) == 1 {
		return reason{id: "Input tidak valid: diharapkan " + vals[0], en: "Invalid input: expected " + vals[0]}
	}
	list := strings.Join(vals, "|")
	return reason{id: "Pilihan tidak valid: diharapkan salah satu dari " + list, en: "Invalid option: expected one of " + list}
}

// paramReason covers path and query values Huma could not parse (the detail value is the raw string).
func paramReason(kind string, v any) reason {
	s, _ := v.(string)
	if kind == typeBoolean {
		return invalidType(typeBoolean, typeString)
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return invalidType(typeInt, typeNumber)
	}
	return invalidType(typeNumber, "NaN")
}

var reasonRules = []reasonRule{
	{regexp.MustCompile(`^expected required property (.+) to be present$`), func(m []string, _ *huma.ErrorDetail) reason {
		// Huma does not say which type was expected, so the type name is generic.
		return reason{
			id:    fmt.Sprintf(idInvalidType, "nilai", "undefined"),
			en:    fmt.Sprintf(enInvalidType, "value", "undefined"),
			field: m[1],
		}
	}},
	// record is never said by Huma; a Resolve reports a z.record field with it
	{regexp.MustCompile(`^expected (string|number|integer|boolean|array|object|record|null)$`), func(m []string, d *huma.ErrorDetail) reason {
		expected := m[1]
		if expected == "integer" {
			expected = typeNumber
			if _, isNum := d.Value.(float64); isNum {
				expected = typeInt
			}
		}
		return invalidType(expected, parsedType(d.Value))
	}},
	{regexp.MustCompile(`^invalid (integer|number|boolean)$`), func(m []string, d *huma.ErrorDetail) reason {
		return paramReason(m[1], d.Value)
	}},
	{regexp.MustCompile(`^expected (array length|length|number) (>=|<=|>|<) (.+)$`), func(m []string, _ *huma.ErrorDetail) reason {
		return bound(m[2], boundOrigins[m[1]], m[3])
	}},
	{regexp.MustCompile(`^expected value to be one of "(.*)"$`), func(m []string, d *huma.ErrorDetail) reason {
		return enumReason(m[1], d.Value)
	}},
	{regexp.MustCompile(`^expected string to match pattern (.+)$`), func(m []string, _ *huma.ErrorDetail) reason {
		return reason{id: "String tidak valid: harus sesuai pola /" + m[1] + "/", en: "Invalid string: must match pattern /" + m[1] + "/"}
	}},
	{regexp.MustCompile(`^unexpected property$`), func(_ []string, d *huma.ErrorDetail) reason {
		key := d.Location[strings.LastIndex(d.Location, ".")+1:]
		return reason{id: "Kunci tidak dikenali : " + key, en: "Unrecognized key: " + key, noPath: true}
	}},
}

var indexRe = regexp.MustCompile(`\[(\d+)\]`)

// describe turns one Huma detail into the "(path)" part and the reason text in the locale of the request.
// Kinds it does not know keep Huma's own text.
func describe(loc i18n.Locale, d *huma.ErrorDetail) (where, text string) {
	r := reason{id: d.Message, en: d.Message}
	if f, ok := formatReason(d.Message); ok {
		r = f
	}
	for _, rule := range reasonRules {
		if m := rule.re.FindStringSubmatch(d.Message); m != nil {
			r = rule.fn(m, d)
			break
		}
	}
	// Huma locations look like "body.items[3].name" or "path.id"; the old format has no source prefix.
	_, path, _ := strings.Cut(d.Location, ".")
	path = indexRe.ReplaceAllString(path, ".$1")
	if r.field != "" {
		path = strings.TrimPrefix(path+"."+r.field, ".")
	}
	if path != "" && !r.noPath {
		where = " (" + path + ")"
	}
	if loc == i18n.LocaleEN {
		return where, r.en
	}
	return where, r.id
}
