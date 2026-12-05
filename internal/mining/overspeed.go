package mining

// Severity is an overspeed level.
type Severity string

// Overspeed levels.
const (
	SeverityMinor    Severity = "minor"
	SeverityMajor    Severity = "major"
	SeverityCritical Severity = "critical"
)

// OverspeedLabel is the Indonesian label per level.
var OverspeedLabel = map[Severity]string{
	SeverityMinor:    "Ringan",
	SeverityMajor:    "Sedang",
	SeverityCritical: "Berat",
}

// SeverityRules bounds the levels by km/h over the limit.
type SeverityRules struct {
	MinorMaxOverKmh float64 `json:"minor_max_over_kmh"`
	MajorMaxOverKmh float64 `json:"major_max_over_kmh"`
}

// OverspeedRules is the overspeed rule set (site_setting shape).
type OverspeedRules struct {
	ToleranceKmh float64       `json:"tolerance_kmh"`
	MinDurationS float64       `json:"min_duration_s"`
	Severity     SeverityRules `json:"severity"`
}

// DefaultOverspeedRules is DEFAULT_OVERSPEED_RULES of the old code.
var DefaultOverspeedRules = OverspeedRules{
	ToleranceKmh: defaultToleranceKmh,
	MinDurationS: defaultMinDurationS,
	Severity:     SeverityRules{MinorMaxOverKmh: defaultMinorMaxOverKmh, MajorMaxOverKmh: defaultMajorMaxOverKmh},
}

const (
	defaultToleranceKmh    = 3
	defaultMinDurationS    = 5
	defaultMinorMaxOverKmh = 10
	defaultMajorMaxOverKmh = 20
)

// Safety score penalty per event and the hour base it is spread over.
const (
	penaltyMinor    = 3
	penaltyMajor    = 8
	penaltyCritical = 20
	scoreMax        = 100
	scoreHourBase   = 100
)

// OverspeedSeverity grades a peak speed against the limit.
func OverspeedSeverity(peakKmh, limitKmh float64, r OverspeedRules) Severity {
	over := peakKmh - limitKmh
	if over <= r.Severity.MinorMaxOverKmh {
		return SeverityMinor
	}
	if over <= r.Severity.MajorMaxOverKmh {
		return SeverityMajor
	}
	return SeverityCritical
}

// SeverityCounts is the number of overspeed events per level.
type SeverityCounts struct {
	Minor    float64 `json:"minor"`
	Major    float64 `json:"major"`
	Critical float64 `json:"critical"`
}

// SafetyScore is 100 - (3 minor + 8 major + 20 critical) per 100 work hours, clamped to 0..100;
// nil when workHours <= 0.
func SafetyScore(c SeverityCounts, workHours float64) *float64 {
	if workHours <= 0 {
		return nil
	}
	// float64() keeps each product rounded on its own, like JS (no FMA).
	penalty := float64(penaltyMinor*c.Minor) + float64(penaltyMajor*c.Major) + float64(penaltyCritical*c.Critical)
	s := max(0, min(scoreMax, scoreMax-(penalty*scoreHourBase)/workHours))
	return &s
}
