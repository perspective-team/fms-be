package mining

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

const (
	rainPrefix  = "hujan"
	minWorkHour = 0.1
)

// IsRain reports whether a weather condition is rain (hujan_ringan, hujan_lebat, ...).
func IsRain(condition string) bool { return strings.HasPrefix(condition, rainPrefix) }

// WeatherSpan is one weather_log row; EndedAt nil means still going.
type WeatherSpan struct {
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt"`
	Condition string     `json:"condition"`
}

// Window is a time range [From, To).
type Window struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// RainWindows clips the rain spans to [from, to), sorted by start (stable). Open spans run until to.
// Times are handled in whole milliseconds, like JS Date.
func RainWindows(spans []WeatherSpan, from, to time.Time) []Window {
	out := []Window{}
	for _, s := range spans {
		if !IsRain(s.Condition) {
			continue
		}
		end := to
		if s.EndedAt != nil {
			end = *s.EndedAt
		}
		a := max(s.StartedAt.UnixMilli(), from.UnixMilli())
		b := min(end.UnixMilli(), to.UnixMilli())
		if b > a {
			out = append(out, Window{From: time.UnixMilli(a).UTC(), To: time.UnixMilli(b).UTC()})
		}
	}
	slices.SortStableFunc(out, func(x, y Window) int { return cmp.Compare(x.From.UnixMilli(), y.From.UnixMilli()) })
	return out
}

// RainSeconds is the rain seconds inside [from, to), summed in window order.
func RainSeconds(spans []WeatherSpan, from, to time.Time) float64 {
	sum := 0.0
	for _, w := range RainWindows(spans, from, to) {
		sum += float64(w.To.UnixMilli()-w.From.UnixMilli()) / msPerSecond
	}
	return sum
}

// EffectiveWorkingHours is elapsed shift time minus rain, in hours, never negative.
func EffectiveWorkingHours(elapsedS, rainS float64) float64 {
	return max(0, elapsedS-rainS) / secondsPerHour
}

// ProdPerWorkHour is volume per rain-free work hour, with at least 0.1 h in the denominator.
func ProdPerWorkHour(volume, workH float64) float64 {
	return volume / max(minWorkHour, workH)
}
