package detect

// IdleRules: engine on, slower than max_speed_kmh, for at least min_minutes.
type IdleRules struct {
	MinMinutes  float64 `json:"min_minutes"`
	MaxSpeedKmh float64 `json:"max_speed_kmh"`
}

// DefaultIdleRules is the IdleDetector constructor default of the old code.
var DefaultIdleRules = IdleRules{MinMinutes: defaultIdleMinMinutes, MaxSpeedKmh: defaultIdleMaxSpeedKmh}

const (
	defaultIdleMinMinutes  = 5
	defaultIdleMaxSpeedKmh = 1
)

// IdleSample is one reading; Excluded means inside a work area or not supposed to work.
type IdleSample struct {
	TS       int64   `json:"ts"`
	SpeedKmh float64 `json:"speedKmh"`
	Ignition bool    `json:"ignition"`
	Excluded bool    `json:"excluded"`
}

// IdleKind is the idle signal type.
type IdleKind string

// Idle signal kinds.
const (
	IdleStart IdleKind = "idle_start"
	IdleEnd   IdleKind = "idle_end"
)

// IdleSignal is an idle start or end; Seconds is nil for a start.
type IdleSignal struct {
	Kind    IdleKind `json:"kind"`
	Since   int64    `json:"since"`
	Seconds *float64 `json:"seconds,omitempty"`
}

// Idle tracks one unit's idle period (IdleDetector).
type Idle struct {
	rules    IdleRules
	since    *int64
	reported bool
}

// NewIdle returns a detector with the given rules.
func NewIdle(r IdleRules) *Idle { return &Idle{rules: r} }

// SetRules replaces the rules of a running detector (the old detector held the rules object the worker mutates).
func (d *Idle) SetRules(r IdleRules) { d.rules = r }

// IdleSince is the start of a reported idle period, nil otherwise.
func (d *Idle) IdleSince() *int64 {
	if !d.reported || d.since == nil {
		return nil
	}
	since := *d.since
	return &since
}

// Update feeds one sample and returns a start or end signal, if any.
func (d *Idle) Update(s IdleSample) *IdleSignal {
	if !(s.Ignition && s.SpeedKmh < d.rules.MaxSpeedKmh && !s.Excluded) {
		since, wasReported := d.since, d.reported
		d.since, d.reported = nil, false
		if !wasReported || since == nil {
			return nil
		}
		sec := float64(s.TS-*since) / msPerS
		return &IdleSignal{Kind: IdleEnd, Since: *since, Seconds: &sec}
	}
	if d.since == nil {
		ts := s.TS
		d.since = &ts
	}
	if !d.reported && float64(s.TS-*d.since) >= d.rules.MinMinutes*msPerMin {
		d.reported = true
		return &IdleSignal{Kind: IdleStart, Since: *d.since}
	}
	return nil
}
