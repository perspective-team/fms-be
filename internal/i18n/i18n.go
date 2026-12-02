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

// FromAcceptLanguage picks a locale for clients without the cookie (Android).
// shortcut: q-values are ignored and the first en or id tag wins, upgrade if a client sends odd weights.
func FromAcceptLanguage(header string) Locale {
	for part := range strings.SplitSeq(header, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
		switch Locale(primary) {
		case LocaleEN, LocaleID:
			return Locale(primary)
		}
	}
	return LocaleID
}

var (
	contextSuffix = regexp.MustCompile(`\|[a-z]+$`)
	placeholder   = regexp.MustCompile(`\{(\d+)\}`)
)

// Tr translates id into the locale of ctx and fills {0}, {1} with args. Text missing from the
// dictionary is returned as written (Indonesian). A "|word" suffix only disambiguates keys and is dropped.
func Tr(ctx context.Context, id string, args ...any) string {
	out := contextSuffix.ReplaceAllString(id, "")
	if LocaleFrom(ctx) == LocaleEN {
		if v, ok := en[id]; ok {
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
