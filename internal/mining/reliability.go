package mining

const msPerHour = 3_600_000

// RepairSpan is one breakdown, times in Unix ms; ResolvedAtMs nil means still open.
type RepairSpan struct {
	ReportedAtMs int64  `json:"reportedAt"`
	ResolvedAtMs *int64 `json:"resolvedAt"`
}

// Reliability is MTBF and MTTR per unit; nil when there is nothing to divide by.
type Reliability struct {
	Count int      `json:"count"`
	MtbfH *float64 `json:"mtbfH"`
	MttrH *float64 `json:"mttrH"`
}

// UnitReliability computes MTBF (work hours per breakdown) and MTTR (mean repair hours of the closed
// ones). workS is work seconds (operating + delay) from the caller.
func UnitReliability(workS float64, repairs []RepairSpan) Reliability {
	r := Reliability{Count: len(repairs)}
	sum, done := 0.0, 0
	for _, x := range repairs {
		if x.ResolvedAtMs != nil {
			sum += max(0, float64(*x.ResolvedAtMs-x.ReportedAtMs))
			done++
		}
	}
	if done > 0 {
		v := sum / float64(done) / msPerHour // same order as TS: sum, / len, / H
		r.MttrH = &v
	}
	if r.Count > 0 {
		v := workS / secondsPerHour / float64(r.Count)
		r.MtbfH = &v
	}
	return r
}
