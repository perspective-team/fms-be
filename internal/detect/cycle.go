package detect

import (
	"encoding/json"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

// CycleRules bounds a cycle: minimum load and dump dwell, maximum cycle length. SuspectIf is never read: the old
// tracker kept the whole site rules.ritase object, so it only rides along into worker:state (nil = DEFAULT_CYCLE_RULES).
type CycleRules struct {
	MinLoadDwellS float64   `json:"min_load_dwell_s"`
	MinDumpDwellS float64   `json:"min_dump_dwell_s"`
	MaxCycleMin   float64   `json:"max_cycle_min"`
	SuspectIf     *[]string `json:"suspect_if,omitempty"`
}

// DefaultCycleRules is DEFAULT_CYCLE_RULES of the old code.
var DefaultCycleRules = CycleRules{
	MinLoadDwellS: defaultMinLoadDwellS,
	MinDumpDwellS: defaultMinDumpDwellS,
	MaxCycleMin:   defaultMaxCycleMin,
}

const (
	defaultMinLoadDwellS = 60
	defaultMinDumpDwellS = 25
	defaultMaxCycleMin   = 120

	stopKmh = 3
	// foreignStopS: seconds stopped in a row in another fleet's box before it counts as arrival there.
	foreignStopS = 20
	msPerS       = 1000
	msPerMin     = 60_000
)

// ZoneRef is a work area the truck is in. Paired: the area has a destination box (2-box rules).
// Target nil means every area is a target; false means another fleet's area.
type ZoneRef struct {
	ID           string    `json:"id"`
	MaterialCode *string   `json:"materialCode"`
	LoaderUnitID LoaderRef `json:"loaderUnitId,omitzero"`
	Paired       bool      `json:"paired,omitempty"`
	Target       *bool     `json:"target,omitempty"`
}

func (z *ZoneRef) foreign() bool { return z.Target != nil && !*z.Target }

// LoaderRef is ZoneRef.loaderUnitId, which the old refs have in three forms: absent (old-path dump area), null
// (paired dumping area, load area without a loader) or a unit id.
type LoaderRef struct {
	ID  *string
	Set bool
}

// Loader is a present loaderUnitId (nil encodes as null).
func Loader(id *string) LoaderRef { return LoaderRef{ID: id, Set: true} }

// IsZero makes omitzero drop an absent loaderUnitId.
func (l LoaderRef) IsZero() bool { return !l.Set }

// MarshalJSON encodes the id or null.
func (l LoaderRef) MarshalJSON() ([]byte, error) { return jsjson.Marshal(l.ID) }

// UnmarshalJSON marks the key present; encoding/json calls it for null too, so null stays null.
func (l *LoaderRef) UnmarshalJSON(b []byte) error {
	l.Set = true
	return json.Unmarshal(b, &l.ID)
}

// CycleSample is one truck sample. StepM is the distance since the previous sample.
type CycleSample struct {
	TS            int64    `json:"ts"`
	SpeedKmh      float64  `json:"speedKmh"`
	StepM         float64  `json:"stepM"`
	LoadZone      *ZoneRef `json:"loadZone"`
	DumpZone      *ZoneRef `json:"dumpZone"`
	LoadQueueZone *ZoneRef `json:"loadQueueZone"`
	DumpQueueZone *ZoneRef `json:"dumpQueueZone"`
	AtLoader      bool     `json:"atLoader"`
	AtDumpPoint   bool     `json:"atDumpPoint"`
	Payload       *float64 `json:"payload"`
	// OffDuty: standby, break or breakdown; that time does not count toward max_cycle_min.
	OffDuty bool `json:"offDuty"`
}

// CycleActivity is the truck's phase.
type CycleActivity string

// Cycle activities ('spotting' only exists in old data).
const (
	ActivityQueueLoad CycleActivity = "queue_load"
	ActivitySpotting  CycleActivity = "spotting"
	ActivityLoading   CycleActivity = "loading"
	ActivityHauling   CycleActivity = "hauling"
	ActivityQueueDump CycleActivity = "queue_dump"
	ActivityDumping   CycleActivity = "dumping"
	ActivityReturning CycleActivity = "returning"
	ActivityTravel    CycleActivity = "travel"
)

// Cycle record statuses and suspect reasons.
const (
	StatusValid   = "valid"
	StatusSuspect = "suspect"
	ReasonTooLong = "cycle_too_long"
	ReasonNoDump  = "load_without_dump"
	ReasonNoLoad  = "dump_without_load"
)

// CycleRecord is one finished cycle (ritase). Times derived from dwell sums can carry a ms fraction,
// so they are float64 like in the TS.
type CycleRecord struct {
	Status          string   `json:"status"`
	SuspectReason   *string  `json:"suspectReason"`
	LoadGeofenceID  *string  `json:"loadGeofenceId"`
	LoaderUnitID    *string  `json:"loaderUnitId"`
	DumpGeofenceID  *string  `json:"dumpGeofenceId"`
	MaterialCode    *string  `json:"materialCode"`
	QueueLoadAt     *float64 `json:"queueLoadAt"`
	LoadStartAt     *float64 `json:"loadStartAt"`
	LoadEndAt       int64    `json:"loadEndAt"`
	DumpArriveAt    *float64 `json:"dumpArriveAt"`
	DumpStartAt     *int64   `json:"dumpStartAt"`
	DumpEndAt       int64    `json:"dumpEndAt"`
	QueueLoadS      *float64 `json:"queueLoadS"`
	LoadS           *float64 `json:"loadS"`
	HaulS           *float64 `json:"haulS"`
	QueueDumpS      *float64 `json:"queueDumpS"`
	DumpS           *float64 `json:"dumpS"`
	DistanceLoadedM float64  `json:"distanceLoadedM"`
	// MeasuredPayload is the highest measured payload while loaded (nil = use nominal).
	MeasuredPayload *float64 `json:"measuredPayload"`
}

// CycleClose closes the previous cycle when the truck arrives at a load area again.
type CycleClose struct {
	DumpEndAt      int64   `json:"dumpEndAt"`
	CycleEndAt     float64 `json:"cycleEndAt"`
	ReturnS        float64 `json:"returnS"`
	TotalS         float64 `json:"totalS"`
	DistanceEmptyM float64 `json:"distanceEmptyM"`
}

// LeftLoaded: a loaded truck started dumping but left before the dump dwell was reached (C-2).
type LeftLoaded struct {
	DumpGeofenceID string  `json:"dumpGeofenceId"`
	DumpStartAt    int64   `json:"dumpStartAt"`
	ExitedAt       int64   `json:"exitedAt"`
	DwellS         float64 `json:"dwellS"`
}

// CycleOutput is what one sample produced.
type CycleOutput struct {
	Record     *CycleRecord `json:"record,omitempty"`
	Close      *CycleClose  `json:"close,omitempty"`
	LeftLoaded *LeftLoaded  `json:"leftLoaded,omitempty"`
}

// OpenCycle is the last cycle, waiting to be closed on the next arrival.
type OpenCycle struct {
	DumpEndAt   int64    `json:"dumpEndAt"`
	QueueLoadAt *float64 `json:"queueLoadAt"`
}

// CycleState is the whole tracker state, in the key order of the TS `{ ...this }` snapshot.
type CycleState struct {
	Rules            CycleRules    `json:"rules"`
	Loaded           bool          `json:"loaded"`
	InLoad           *ZoneRef      `json:"inLoad"`
	InDump           *ZoneRef      `json:"inDump"`
	QueueLoadAt      *float64      `json:"queueLoadAt"`
	ArrivalAt        *int64        `json:"arrivalAt"`
	ArrivalConfirmed bool          `json:"arrivalConfirmed"`
	ReloadDwellS     float64       `json:"reloadDwellS"`
	LoadStartAt      *float64      `json:"loadStartAt"`
	LoadDwellS       float64       `json:"loadDwellS"`
	LoadEndAt        *int64        `json:"loadEndAt"`
	LoadZone         *ZoneRef      `json:"loadZone"`
	DumpArriveAt     *float64      `json:"dumpArriveAt"`
	DumpStartAt      *int64        `json:"dumpStartAt"`
	DumpDwellS       float64       `json:"dumpDwellS"`
	DistLoaded       float64       `json:"distLoaded"`
	DistEmpty        float64       `json:"distEmpty"`
	MaxPayload       *float64      `json:"maxPayload"`
	LastTs           *int64        `json:"lastTs"`
	OffDutyS         float64       `json:"offDutyS"`
	OpenCycle        *OpenCycle    `json:"openCycle"`
	LoadPaired       bool          `json:"loadPaired"`
	InLoadW          bool          `json:"inLoadW"`
	DumpPaired       bool          `json:"dumpPaired"`
	InDumpW          bool          `json:"inDumpW"`
	ForeignLoadStopS float64       `json:"foreignLoadStopS"`
	ForeignDumpStopS float64       `json:"foreignDumpStopS"`
	Activity         CycleActivity `json:"activity"`
}

// Cycle tracks one truck's cycles (CycleTracker). Pointer fields of the state are never written
// through, only replaced, so snapshots and outputs may share them.
type Cycle struct {
	CycleState
}

// NewCycle returns a tracker with the given rules.
func NewCycle(r CycleRules) *Cycle {
	return &Cycle{CycleState{Rules: r, Activity: ActivityTravel}}
}

// Snapshot returns the state to persist (a worker restart does not break a cycle).
func (c *Cycle) Snapshot() CycleState { return c.CycleState }

// Restore loads a snapshot but keeps the tracker's own rules. Fields an older snapshot lacks decode to
// their zero value, which equals the TS initial value; an empty activity stays 'travel'.
func (c *Cycle) Restore(s CycleState) {
	rules, activity := c.Rules, c.Activity
	c.CycleState = s
	c.Rules = rules
	if c.Activity == "" {
		c.Activity = activity
	}
}

func ptr[T any](v T) *T { return &v }

// Update feeds one sample.
func (c *Cycle) Update(s CycleSample) CycleOutput {
	var out CycleOutput
	dt := 0.0
	if c.LastTs != nil {
		dt = max(0, float64(s.TS-*c.LastTs)/msPerS)
	}
	c.LastTs = ptr(s.TS)
	stopped := s.SpeedKmh < stopKmh
	if s.OffDuty {
		c.OffDutyS += dt
	}
	if c.Loaded {
		c.DistLoaded += s.StepM
	} else {
		c.DistEmpty += s.StepM
	}
	if c.Loaded && s.Payload != nil {
		base := 0.0
		if c.MaxPayload != nil {
			base = *c.MaxPayload
		}
		c.MaxPayload = ptr(max(base, *s.Payload))
	}

	if c.LoadPaired || s.LoadQueueZone != nil || (s.LoadZone != nil && s.LoadZone.Paired) {
		c.updatePairedLoad(s, stopped, dt, &out)
	} else {
		c.updateLoad(s, stopped, dt, &out)
	}
	if c.DumpPaired || s.DumpQueueZone != nil || (s.DumpZone != nil && s.DumpZone.Paired) {
		c.updatePairedDump(s, stopped, dt, &out)
	} else {
		c.updateDump(s, stopped, dt, &out)
	}
	c.Activity = c.computeActivity(s, stopped)
	return out
}

// arrive: arrival at the load area closes the previous cycle and starts the queue time.
func (c *Cycle) arrive(at float64, out *CycleOutput) {
	c.ArrivalConfirmed = true
	if oc := c.OpenCycle; oc != nil {
		totalStart := float64(oc.DumpEndAt)
		if oc.QueueLoadAt != nil {
			totalStart = *oc.QueueLoadAt
		}
		out.Close = &CycleClose{
			DumpEndAt:      oc.DumpEndAt,
			CycleEndAt:     at,
			ReturnS:        jsmath.Round((at - float64(oc.DumpEndAt)) / msPerS),
			TotalS:         jsmath.Round((at - totalStart) / msPerS),
			DistanceEmptyM: jsmath.Round(c.DistEmpty),
		}
		c.OpenCycle = nil
	}
	c.QueueLoadAt = ptr(at)
	c.OffDutyS = 0
	c.DistEmpty = 0
}

// reload: loaded but loaded again next to the excavator, so the previous load had no dump.
func (c *Cycle) reload(s CycleSample, dt float64, out *CycleOutput) bool {
	c.ReloadDwellS += dt
	if c.ReloadDwellS < c.Rules.MinLoadDwellS {
		return false
	}
	out.Record = c.buildRecord(s.TS, StatusSuspect, ptr(ReasonNoDump))
	c.resetLoaded()
	c.OpenCycle = nil
	c.ArrivalConfirmed = true
	at := float64(s.TS) - float64(c.ReloadDwellS*msPerS)
	c.QueueLoadAt = ptr(at)
	c.LoadStartAt = ptr(at)
	c.LoadDwellS = c.ReloadDwellS
	return true
}

// finishDump: dump dwell reached and the truck left the area: record the cycle, the truck is empty.
func (c *Cycle) finishDump(s CycleSample, out *CycleOutput) {
	if c.Loaded {
		tooLong := c.QueueLoadAt != nil &&
			float64(s.TS)-*c.QueueLoadAt-float64(c.OffDutyS*msPerS) > float64(c.Rules.MaxCycleMin*msPerMin)
		if tooLong {
			out.Record = c.buildRecord(s.TS, StatusSuspect, ptr(ReasonTooLong))
		} else {
			out.Record = c.buildRecord(s.TS, StatusValid, nil)
		}
		c.OpenCycle = &OpenCycle{DumpEndAt: s.TS, QueueLoadAt: c.QueueLoadAt}
	} else {
		out.Record = c.buildRecord(s.TS, StatusSuspect, ptr(ReasonNoLoad))
		c.OpenCycle = nil
	}
	c.resetLoaded()
	c.DistEmpty = 0
}

// abortDump: left the dump area before the dwell; a loaded truck that started dumping is event C-2.
func (c *Cycle) abortDump(s CycleSample, out *CycleOutput) {
	if c.Loaded && c.InDump != nil && c.DumpStartAt != nil {
		out.LeftLoaded = &LeftLoaded{
			DumpGeofenceID: c.InDump.ID,
			DumpStartAt:    *c.DumpStartAt,
			ExitedAt:       s.TS,
			DwellS:         jsmath.Round(c.DumpDwellS),
		}
	}
	c.DumpStartAt = nil
	c.DumpDwellS = 0
}

func (c *Cycle) becomeLoaded(s CycleSample) {
	c.Loaded = true
	c.LoadEndAt = ptr(s.TS)
	c.LoadZone = c.InLoad
	c.DistLoaded = 0
	c.MaxPayload = nil
	if s.Payload != nil {
		p := *s.Payload
		if p == 0 {
			p = 0 // -0 to 0: maxPayload goes to worker:state as a plain number and JSON.stringify writes -0 as 0
		}
		c.MaxPayload = &p
	}
}

// updatePairedLoad: front side, 2-box rules (D = destination box, W = front area).
func (c *Cycle) updatePairedLoad(s CycleSample, stopped bool, dt float64, out *CycleOutput) {
	// old snapshot: inLoad from the old path means the truck is already inside W
	if c.InLoad != nil && !c.LoadPaired {
		c.LoadPaired = true
		c.InLoadW = !c.Loaded
	}
	w := pairedZone(s.LoadZone)
	if c.InLoadW && w == nil {
		if c.loadDone() {
			c.becomeLoaded(s)
		} else {
			c.LoadStartAt = nil
			c.LoadDwellS = 0
		}
		c.InLoadW = false
	}
	here := w
	if here == nil && !c.Loaded {
		here = s.LoadQueueZone
	}
	c.enterLoadBox(s, here, stopped, dt, out)
	if c.InLoad == nil || w == nil {
		return
	}
	if c.Loaded {
		if s.AtLoader && stopped && c.reload(s, dt, out) {
			c.InLoadW = true
		}
		return
	}
	c.InLoadW = true
	c.dwellLoad(s, stopped, dt)
}

func pairedZone(z *ZoneRef) *ZoneRef {
	if z != nil && z.Paired {
		return z
	}
	return nil
}

func (c *Cycle) loadDone() bool {
	return !c.Loaded && c.LoadStartAt != nil && c.LoadDwellS >= c.Rules.MinLoadDwellS
}

func (c *Cycle) dwellLoad(s CycleSample, stopped bool, dt float64) {
	if c.LoadStartAt == nil {
		c.LoadStartAt = ptr(float64(s.TS))
	}
	if stopped {
		c.LoadDwellS += dt
	}
}

func (c *Cycle) dwellDump(s CycleSample, stopped bool, dt float64) {
	if c.DumpStartAt == nil {
		c.DumpStartAt = ptr(s.TS)
	}
	if stopped {
		c.DumpDwellS += dt
	}
}

// leaveDump: out of the dump area; enough dwell is a cycle, less is an aborted dump.
func (c *Cycle) leaveDump(s CycleSample, out *CycleOutput) {
	if c.DumpDwellS >= c.Rules.MinDumpDwellS {
		c.finishDump(s, out)
	} else {
		c.abortDump(s, out)
	}
}

// enterLoadBox handles leaving and entering D or W of a paired front (here = the box the truck is in).
func (c *Cycle) enterLoadBox(s CycleSample, here *ZoneRef, stopped bool, dt float64, out *CycleOutput) {
	if c.InLoad != nil && (here == nil || here.ID != c.InLoad.ID) {
		c.leaveLoadBox()
	}
	// another fleet's box counts only after a long enough stop (not when giving way)
	if here != nil && c.InLoad == nil && !c.Loaded && here.foreign() && stopped {
		c.ForeignLoadStopS += dt
	} else {
		c.ForeignLoadStopS = 0
	}
	if here != nil && c.InLoad == nil && (c.Loaded || !here.foreign() || c.ForeignLoadStopS >= foreignStopS) {
		c.InLoad = here
		c.LoadPaired = true
		c.ReloadDwellS = 0
		if !c.Loaded {
			c.LoadStartAt = nil
			c.LoadDwellS = 0
			// arrival counts from the start of the stop
			c.arrive(float64(s.TS)-float64(c.ForeignLoadStopS*msPerS), out)
		}
		c.ForeignLoadStopS = 0
	}
}

// leaveLoadBox: left D and W without a load, so the arrival is cancelled.
func (c *Cycle) leaveLoadBox() {
	if !c.Loaded {
		c.QueueLoadAt = nil
	}
	c.InLoad = nil
	c.LoadPaired = false
	c.InLoadW = false
	c.ArrivalConfirmed = false
	c.ReloadDwellS = 0
}

// updatePairedDump: processor side, 2-box rules. An empty truck (or another fleet's processor)
// still needs the dump point to dump.
func (c *Cycle) updatePairedDump(s CycleSample, stopped bool, dt float64, out *CycleOutput) {
	if c.InDump != nil && !c.DumpPaired {
		c.DumpPaired = true
		c.InDumpW = true
	}
	w := pairedZone(s.DumpZone)
	if c.InDumpW && w == nil {
		c.leaveDump(s, out)
		c.InDumpW = false
	}
	here := w
	if here == nil && c.Loaded {
		here = s.DumpQueueZone
	}
	c.enterDumpBox(s, here, stopped, dt)
	if c.InDump == nil || w == nil {
		return
	}
	c.InDumpW = true
	// an empty truck, or another fleet's processor (a through road): dumping still needs the dump point
	if (!c.Loaded || c.InDump.foreign()) && (!s.AtDumpPoint || !stopped) {
		return
	}
	c.dwellDump(s, stopped, dt)
}

// enterDumpBox handles leaving and entering D or W of a paired processor.
func (c *Cycle) enterDumpBox(s CycleSample, here *ZoneRef, stopped bool, dt float64) {
	if c.InDump != nil && (here == nil || here.ID != c.InDump.ID) {
		c.InDump = nil
		c.DumpPaired = false
		c.InDumpW = false
		c.DumpArriveAt = nil
		c.DumpStartAt = nil
		c.DumpDwellS = 0
	}
	if here != nil && c.InDump == nil && here.foreign() && stopped {
		c.ForeignDumpStopS += dt
	} else {
		c.ForeignDumpStopS = 0
	}
	if here != nil && c.InDump == nil && (!here.foreign() || c.ForeignDumpStopS >= foreignStopS) {
		c.InDump = here
		c.DumpPaired = true
		c.DumpArriveAt = ptr(float64(s.TS) - float64(c.ForeignDumpStopS*msPerS))
		c.DumpStartAt = nil
		c.DumpDwellS = 0
		c.ForeignDumpStopS = 0
	}
}

// updateLoad: old path (front without a destination box).
func (c *Cycle) updateLoad(s CycleSample, stopped bool, dt float64, out *CycleOutput) {
	c.trackLoadZone(s)
	switch {
	case c.InLoad != nil && !c.Loaded:
		// a truck only passing another fleet's load area (not stopping) does not arrive
		if !c.ArrivalConfirmed && (stopped || s.AtLoader) && c.ArrivalAt != nil {
			c.arrive(float64(*c.ArrivalAt), out)
		}
		if s.AtLoader && stopped {
			c.dwellLoad(s, stopped, dt)
		}
	case c.InLoad != nil && c.Loaded && s.AtLoader && stopped:
		c.reload(s, dt, out)
	}
}

// trackLoadZone: entering or leaving the load area on the old path.
func (c *Cycle) trackLoadZone(s CycleSample) {
	switch {
	case s.LoadZone != nil && c.InLoad == nil:
		c.InLoad = s.LoadZone
		c.ArrivalAt = ptr(s.TS)
		c.ArrivalConfirmed = false
		c.ReloadDwellS = 0
		if !c.Loaded {
			c.LoadStartAt = nil
			c.LoadDwellS = 0
		}
	case s.LoadZone == nil && c.InLoad != nil:
		if c.loadDone() {
			c.becomeLoaded(s)
		}
		c.InLoad = nil
		c.ArrivalAt = nil
	}
}

// updateDump: old path (processor without a destination box).
func (c *Cycle) updateDump(s CycleSample, stopped bool, dt float64, out *CycleOutput) {
	switch {
	case s.DumpZone != nil && c.InDump == nil:
		c.InDump = s.DumpZone
		c.DumpArriveAt = ptr(float64(s.TS))
		c.DumpStartAt = nil
		c.DumpDwellS = 0
	case s.DumpZone == nil && c.InDump != nil:
		c.leaveDump(s, out)
		c.InDump = nil
	}
	if c.InDump != nil && s.AtDumpPoint && stopped {
		c.dwellDump(s, stopped, dt)
	}
}

// computeActivity: manoeuvring (spotting) counts as loading/dumping on purpose (demo request 8 Nov).
func (c *Cycle) computeActivity(s CycleSample, stopped bool) CycleActivity {
	if c.LoadPaired && c.InLoad != nil && !c.Loaded {
		return choose(c.InLoadW, ActivityLoading, ActivityQueueLoad)
	}
	if c.DumpPaired && c.InDump != nil {
		return choose(c.InDumpW, ActivityDumping, ActivityQueueDump)
	}
	if c.InLoad != nil && !c.Loaded && c.ArrivalConfirmed {
		return choose(working(c.LoadStartAt != nil, s.AtLoader, stopped), ActivityLoading, ActivityQueueLoad)
	}
	if c.InDump != nil {
		return choose(working(c.DumpStartAt != nil, s.AtDumpPoint, stopped), ActivityDumping, ActivityQueueDump)
	}
	if c.Loaded {
		return ActivityHauling
	}
	if c.OpenCycle != nil {
		return ActivityReturning
	}
	return ActivityTravel
}

// working: started and at the loader or dump point, or still moving (old path).
func working(started, atPoint, stopped bool) bool { return started && atPoint || !stopped }

func choose(cond bool, yes, no CycleActivity) CycleActivity {
	if cond {
		return yes
	}
	return no
}

func secBetween(a, b *float64) *float64 {
	if a == nil || b == nil {
		return nil
	}
	return ptr(jsmath.Round((*b - *a) / msPerS))
}

func asFloat(p *int64) *float64 {
	if p == nil {
		return nil
	}
	return ptr(float64(*p))
}

func (c *Cycle) buildRecord(now int64, status string, reason *string) *CycleRecord {
	nowF := ptr(float64(now))
	loadEndAt := now
	if c.LoadEndAt != nil {
		loadEndAt = *c.LoadEndAt
	}
	r := &CycleRecord{
		Status:          status,
		SuspectReason:   reason,
		DumpArriveAt:    c.DumpArriveAt,
		DumpStartAt:     c.DumpStartAt,
		LoadEndAt:       loadEndAt,
		DumpEndAt:       now,
		QueueDumpS:      secBetween(c.DumpArriveAt, asFloat(c.DumpStartAt)),
		DumpS:           secBetween(asFloat(c.DumpStartAt), nowF),
		DistanceLoadedM: jsmath.Round(c.DistLoaded),
		MeasuredPayload: c.MaxPayload,
	}
	if c.LoadZone != nil {
		r.LoadGeofenceID = ptr(c.LoadZone.ID)
		r.LoaderUnitID = c.LoadZone.LoaderUnitID.ID
		r.MaterialCode = c.LoadZone.MaterialCode
	}
	if c.InDump != nil {
		if reason == nil || *reason != ReasonNoDump {
			r.DumpGeofenceID = ptr(c.InDump.ID)
		}
		if r.MaterialCode == nil {
			r.MaterialCode = c.InDump.MaterialCode
		}
	}
	if c.Loaded {
		r.QueueLoadAt = c.QueueLoadAt
		r.LoadStartAt = c.LoadStartAt
		r.QueueLoadS = secBetween(c.QueueLoadAt, c.LoadStartAt)
		r.LoadS = secBetween(c.LoadStartAt, asFloat(c.LoadEndAt))
		r.HaulS = secBetween(asFloat(c.LoadEndAt), c.DumpArriveAt)
	}
	return r
}

func (c *Cycle) resetLoaded() {
	c.Loaded = false
	c.LoadEndAt = nil
	c.LoadZone = nil
	c.MaxPayload = nil
	c.DistLoaded = 0
}
