// Package format ports the server-side part of the old packages/domain/src/format.ts: numbers,
// distances, STA, HM input, time and date, in Indonesian (id-ID) or English (en-US numbers, en-GB dates).
// The output matches Node 24 Intl (ICU 78) byte for byte for the inputs in testdata/vectors/format.json.
package format

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

// Empty marks a value that is not there yet. A plain hyphen, never a long dash.
const Empty = "-"

const (
	metersPerKm  = 1000
	distanceStep = 10
	kmStep       = 10
	groupSize    = 3
	// staMeterDigits is the padStart(3, '0') of the metre part of an STA.
	staMeterDigits = 3
	// jsExpFrom is where JS String(x) switches to exponent form.
	jsExpFrom = 1e21
)

var tzLabels = map[string]string{
	"Asia/Jakarta":  "WIB",
	"Asia/Makassar": "WITA",
	"Asia/Jayapura": "WIT",
}

// TZLabel gives WIB, WITA or WIT for the three Indonesian zones, else the zone name itself.
func TZLabel(tz string) string {
	if l, ok := tzLabels[tz]; ok {
		return l
	}
	return tz
}

// Number is fmtNumber: Intl.NumberFormat with exactly decimals fraction digits.
// Like ICU it rounds the shortest round-trip decimal (1.005 gives 1,01 at 2 decimals, unlike toFixed),
// half away from zero, and keeps the minus sign of -0 and of negatives that round to zero.
func Number(l i18n.Locale, n float64, decimals int) string {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return Empty
	}
	digits := strconv.FormatFloat(math.Abs(n), 'f', -1, 64)
	intPart, frac, _ := strings.Cut(digits, ".")
	if len(frac) > decimals {
		up := frac[decimals] >= '5'
		frac = frac[:decimals]
		if up {
			intPart, frac = increment(intPart, frac)
		}
	}
	frac += strings.Repeat("0", decimals-len(frac))

	group, dec := ".", ","
	if l == i18n.LocaleEN {
		group, dec = ",", "."
	}
	var b strings.Builder
	if math.Signbit(n) {
		b.WriteByte('-')
	}
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%groupSize == 0 {
			b.WriteString(group)
		}
		b.WriteRune(c)
	}
	if decimals > 0 {
		b.WriteString(dec)
		b.WriteString(frac)
	}
	return b.String()
}

// increment adds one unit in the last place of the decimal digits intPart.frac.
func increment(intPart, frac string) (string, string) {
	d := []byte(intPart + frac)
	i := len(d) - 1
	for ; i >= 0 && d[i] == '9'; i-- {
		d[i] = '0'
	}
	if i < 0 {
		d = append([]byte{'1'}, d...)
	} else {
		d[i]++
	}
	cut := len(d) - len(frac)
	return string(d[:cut]), string(d[cut:])
}

var unitRules = []struct {
	re  *regexp.Regexp
	out string
}{
	{regexp.MustCompile(`/jam\b`), "/h"},
	{regexp.MustCompile(`\bjam\b`), "h"},
	{regexp.MustCompile(`\bmnt\b`), "min"},
	{regexp.MustCompile(`\bdtk\b`), "sec"},
	{regexp.MustCompile(`\brit\b`), "trip"},
}

// LocalUnit is localUnit: Indonesian unit names in English (km/jam to km/h, mnt to min), id unchanged.
func LocalUnit(l i18n.Locale, unit string) string {
	if l != i18n.LocaleEN {
		return unit
	}
	for _, r := range unitRules {
		unit = r.re.ReplaceAllLiteralString(unit, r.out)
	}
	return unit
}

// Speed is fmtSpeed: `32 km/jam`.
func Speed(l i18n.Locale, kmh float64) string {
	if math.IsNaN(kmh) || math.IsInf(kmh, 0) {
		return Empty
	}
	return Number(l, jsmath.Round(kmh), 0) + " " + LocalUnit(l, "km/jam")
}

// Km is fmtKm: `KM 5,0`.
func Km(l i18n.Locale, km float64) string {
	if math.IsNaN(km) || math.IsInf(km, 0) {
		return Empty
	}
	// float64() rounds the product first; inlined into Round, arm64 would fuse it into x-floor(x) (FMA), 5.05 gave KM 5,0.
	return "KM " + Number(l, jsmath.Round(float64(km*kmStep))/kmStep, 1)
}

// Distance is fmtDistance: below 1 km in meters rounded to 10 m (`600 m`), else km (`1,2 km`).
func Distance(l i18n.Locale, meters float64) string {
	if math.IsNaN(meters) || math.IsInf(meters, 0) {
		return Empty
	}
	if meters < metersPerKm {
		return Number(l, jsmath.Round(meters/distanceStep)*distanceStep, 0) + " m"
	}
	return Number(l, meters/metersPerKm, 1) + " km"
}

// Sta is formatSta: road chainage `STA 1+250`, rounded to the meter, at least 0, same in every language.
// The math stays in float64 like JS, so NaN gives `STA NaN+NaN` and huge values print every digit
// (an int64 conversion would be undefined and differ per CPU). The NaN, Infinity and huge-value
// vectors are fn formatSta in testdata/vectors/sta-location.json (checked by internal/geo tests).
func Sta(m float64) string {
	v := max(0, jsmath.Round(m)) // builtin max keeps NaN like Math.max
	rest := jsString(math.Mod(v, metersPerKm))
	if len(rest) < staMeterDigits {
		rest = strings.Repeat("0", staMeterDigits-len(rest)) + rest
	}
	return "STA " + jsString(math.Floor(v/metersPerKm)) + "+" + rest
}

// jsString is JS String(x) for the non-negative whole numbers, NaN and Infinity that Sta prints.
func jsString(x float64) string {
	switch {
	case math.IsNaN(x):
		return "NaN"
	case math.IsInf(x, 1):
		return "Infinity"
	case x >= jsExpFrom:
		return strconv.FormatFloat(x, 'g', -1, 64) // 1e+21, like JS from 1e21 up
	}
	return strconv.FormatFloat(x, 'f', -1, 64)
}

// HmInput is fmtHmInput: the typed HM format, one decimal with a comma, no grouping (`15780,2`).
func HmInput(n float64) string {
	return strings.Replace(jsmath.ToFixed(n, 1), ".", ",", 1)
}

// Time is fmtTime: 24 h clock in loc, `10.42` (id) or `10:42` (en).
func Time(l i18n.Locale, loc *time.Location, t time.Time) string {
	if l == i18n.LocaleEN {
		return t.In(loc).Format("15:04")
	}
	return t.In(loc).Format("15.04")
}

var months = map[i18n.Locale][12]string{
	i18n.LocaleID: {"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"},
	i18n.LocaleEN: {"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sept", "Oct", "Nov", "Dec"},
}

// Date is fmtDate: `5 Nov 2026` in loc (id-ID or en-GB short month names).
func Date(l i18n.Locale, loc *time.Location, t time.Time) string {
	if l != i18n.LocaleEN {
		l = i18n.LocaleID
	}
	t = t.In(loc)
	return fmt.Sprintf("%d %s %d", t.Day(), months[l][t.Month()-1], t.Year())
}

// DateShort is fmtDateShort: `5 Nov` in loc.
func DateShort(l i18n.Locale, loc *time.Location, t time.Time) string {
	d := Date(l, loc, t)
	return d[:strings.LastIndexByte(d, ' ')]
}
