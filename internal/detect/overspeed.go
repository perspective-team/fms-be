// Package detect ports the old detectors (packages/domain/src/detectors.ts): overspeed, idle and
// cycle (ritase). Pure: the worker feeds samples per unit in order. Times are epoch ms.
package detect

import (
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
)

// SpeedSample is one speed reading against the limit at that spot.
type SpeedSample struct {
	TS       int64   `json:"ts"`
	SpeedKmh float64 `json:"speedKmh"`
	LimitKmh float64 `json:"limitKmh"`
	LimitRef *string `json:"limitRef"`
	Lon      float64 `json:"lon"`
	Lat      float64 `json:"lat"`
}

// LonLat is a position.
type LonLat struct {
	Lon float64 `json:"lon"`
	Lat float64 `json:"lat"`
}

// OverspeedEvent is a finished overspeed run.
type OverspeedEvent struct {
	StartedAt     int64           `json:"startedAt"`
	EndedAt       int64           `json:"endedAt"`
	DurationS     float64         `json:"durationS"`
	MaxSpeedKmh   float64         `json:"maxSpeedKmh"`
	AvgSpeedKmh   float64         `json:"avgSpeedKmh"`
	SpeedLimitKmh float64         `json:"speedLimitKmh"`
	Severity      mining.Severity `json:"severity"`
	ZoneRef       *string         `json:"zoneRef"`
	Peak          LonLat          `json:"peak"`
	Path          [][2]float64    `json:"path"`
}

type overspeedRun struct {
	start, last        int64
	max, sum, n, limit float64
	ref                *string
	peak               LonLat
	path               [][2]float64
}

// Overspeed tracks one unit's run over limit + tolerance (OverspeedDetector).
type Overspeed struct {
	rules mining.OverspeedRules
	cur   *overspeedRun
}

// NewOverspeed returns a detector with the given rules.
func NewOverspeed(r mining.OverspeedRules) *Overspeed { return &Overspeed{rules: r} }

// SetRules replaces the rules of a running detector (the old detector held the rules object the worker mutates).
func (d *Overspeed) SetRules(r mining.OverspeedRules) { d.rules = r }

// Active reports a run that already lasts min_duration_s (the overspeed ring on the map).
func (d *Overspeed) Active() bool {
	return d.cur != nil && float64(d.cur.last-d.cur.start) >= d.rules.MinDurationS*msPerS
}

// Update feeds one sample and returns the event that just finished, if any.
func (d *Overspeed) Update(s SpeedSample) *OverspeedEvent {
	if !(s.SpeedKmh > s.LimitKmh+d.rules.ToleranceKmh) {
		return d.Close(s.TS)
	}
	if d.cur == nil {
		d.cur = &overspeedRun{
			start: s.TS, last: s.TS, max: s.SpeedKmh, limit: s.LimitKmh, ref: s.LimitRef,
			peak: LonLat{s.Lon, s.Lat}, path: [][2]float64{},
		}
	}
	c := d.cur
	c.last = s.TS
	c.sum += s.SpeedKmh
	c.n++
	c.path = append(c.path, [2]float64{s.Lon, s.Lat})
	if s.SpeedKmh > c.max {
		c.max = s.SpeedKmh
		c.peak = LonLat{s.Lon, s.Lat}
		c.limit = s.LimitKmh
		c.ref = s.LimitRef
	}
	return nil
}

// Close ends the current run (for example when data stops) and returns it if it lasted long enough.
func (d *Overspeed) Close(endTS int64) *OverspeedEvent {
	c := d.cur
	d.cur = nil
	if c == nil {
		return nil
	}
	durationS := jsmath.Round(float64(c.last-c.start) / msPerS)
	if durationS < d.rules.MinDurationS {
		return nil
	}
	avg := c.max
	if c.n != 0 {
		avg = c.sum / c.n
	}
	return &OverspeedEvent{
		StartedAt:     c.start,
		EndedAt:       max(c.last, endTS),
		DurationS:     durationS,
		MaxSpeedKmh:   c.max,
		AvgSpeedKmh:   avg,
		SpeedLimitKmh: c.limit,
		Severity:      mining.OverspeedSeverity(c.max, c.limit, d.rules),
		ZoneRef:       c.ref,
		Peak:          c.peak,
		Path:          c.path,
	}
}
