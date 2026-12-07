package unit

import "slices"

// StatusSpan is one span of the daily bar (StatusSpan of D:unit-history.ts). Times are epoch ms.
type StatusSpan struct {
	Status   string
	From, To int64
}

const (
	dayMs = 86_400_000
	// touchMs: a gap this small counts as touching (the log is rounded to seconds).
	touchMs = 1_000
)

// timelineByDay is timelineByDay of D:unit-history.ts: cut the spans per day, then tidy them so they read on the daily
// bar (touching spans of the same status merge, a span shorter than minMs is absorbed into its neighbour). dayStarts are
// the starts of the days (site midnight, epoch ms, ascending) and a day is 24 hours (the site zones have no DST). The
// totals per status must not come from this (they are flattened): use the SQL numbers.
func timelineByDay(spans []StatusSpan, dayStarts []int64, minMs int64) [][]StatusSpan {
	sorted := slices.Clone(spans)
	slices.SortStableFunc(sorted, func(a, b StatusSpan) int {
		switch {
		case a.From < b.From:
			return -1
		case a.From > b.From:
			return 1
		}
		return 0
	})
	out := make([][]StatusSpan, len(dayStarts))
	for i, start := range dayStarts {
		end := start + dayMs
		clipped := []StatusSpan{}
		for _, s := range sorted {
			if s.From < end && s.To > start {
				clipped = append(clipped, StatusSpan{Status: s.Status, From: max(s.From, start), To: min(s.To, end)})
			}
		}
		out[i] = compactSpans(clipped, minMs)
	}
	return out
}

// compactSpans is compactSpans of D:unit-history.ts: merge touching spans of the same status and absorb short spans
// into their neighbour. The input is ascending.
func compactSpans(spans []StatusSpan, minMs int64) []StatusSpan {
	out := []StatusSpan{}
	for _, s := range spans {
		if s.To <= s.From {
			continue
		}
		if n := len(out); n > 0 {
			last := &out[n-1]
			touching := s.From-last.To <= touchMs
			if touching && (last.Status == s.Status || s.To-s.From < minMs) {
				last.To = max(last.To, s.To)
				continue
			}
			// a short span before (usually the first of the day) goes along with the next long one
			if touching && last.To-last.From < minMs {
				last.Status = s.Status
				last.To = max(last.To, s.To)
				continue
			}
		}
		out = append(out, s)
	}
	// the absorbing can make two neighbours the same status
	merged := []StatusSpan{}
	for _, s := range out {
		if n := len(merged); n > 0 && merged[n-1].Status == s.Status && s.From-merged[n-1].To <= touchMs {
			merged[n-1].To = s.To
			continue
		}
		merged = append(merged, s)
	}
	return merged
}
