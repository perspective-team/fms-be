// Package i18n translates user-facing text. The Indonesian source string is the key, like the old tr().
package i18n

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Locale is a display language.
type Locale string

const (
	LocaleID Locale = "id"
	LocaleEN Locale = "en"
)

// LocaleCookie is the cookie the web app uses to store the language (same name as the old backend).
const LocaleCookie = "fms_lang"

type localeKey struct{}

// WithLocale returns a context that carries the locale for Tr.
func WithLocale(ctx context.Context, l Locale) context.Context {
	return context.WithValue(ctx, localeKey{}, l)
}

// LocaleFrom returns the locale in ctx, Indonesian when none is set.
func LocaleFrom(ctx context.Context) Locale {
	if l, ok := ctx.Value(localeKey{}).(Locale); ok {
		return l
	}
	return LocaleID
}

// ParseLocale mirrors the old parseLocale: only exactly "en" is English, anything else is Indonesian.
func ParseLocale(v string) Locale {
	if v == string(LocaleEN) {
		return LocaleEN
	}
	return LocaleID
}

var (
	contextSuffix = regexp.MustCompile(`\|[a-z]+$`)
	placeholder   = regexp.MustCompile(`\{(\d+)\}`)
)

// Tr translates id into the locale of ctx and fills {0}, {1} with args. English comes from en.go
// (fms-be only texts) first, then from the old dictionary in data/en.json. Text missing from both is
// returned as written (Indonesian). A "|word" suffix only disambiguates keys and is dropped from the
// Indonesian text; the English text is found under the full key.
func Tr(ctx context.Context, id string, args ...any) string {
	out := contextSuffix.ReplaceAllString(id, "")
	if LocaleFrom(ctx) == LocaleEN {
		if v, ok := en[id]; ok {
			out = v
		} else if v, ok := cat.en[id]; ok {
			out = v
		}
	}
	if len(args) == 0 {
		return out
	}
	return placeholder.ReplaceAllStringFunc(out, func(m string) string {
		i, err := strconv.Atoi(m[1 : len(m)-1])
		if err != nil || i >= len(args) || args[i] == nil {
			return ""
		}
		return fmt.Sprint(args[i])
	})
}

// List is fmtList (Intl.ListFormat, long conjunction): "A", "A dan B", "A, B, dan C".
func List(ctx context.Context, items []string) string {
	and := "dan"
	if LocaleFrom(ctx) == LocaleEN {
		and = "and"
	}
	switch n := len(items); n {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2: //nolint:mnd // two items take no comma
		return items[0] + " " + and + " " + items[1]
	default:
		return strings.Join(items[:n-1], ", ") + ", " + and + " " + items[n-1]
	}
}
