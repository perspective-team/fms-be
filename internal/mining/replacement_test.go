package mining

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

// Port of D:replacement.test.ts and D:loader-replacement.test.ts, plus the Go branches the old tests did not reach.

func f64(v float64) *float64 { return &v }
func sp(s string) *string    { return &s }

// closeTo is vitest toBeCloseTo(want, digits).
func closeTo(t *testing.T, what string, got, want float64, digits int) {
	t.Helper()
	if math.Abs(got-want) >= math.Pow(10, float64(-digits))/2 {
		t.Errorf("%s = %v, want %v (%d digits)", what, got, want, digits)
	}
}

func ids(prefix string, from, to int) []string {
	out := []string{}
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("%s%03d", prefix, i))
	}
	return out
}

var (
	rF2 = ReplacementFleet{
		ID: "F2", Name: "Fleet EX-02", IsActive: true, LoaderUnitID: sp("EX-02"),
		LoaderPasses: map[string]float64{"HD465-7R": 5, "HD785-7": 8, "HD-FAKE": 6}, MaterialCode: "OB",
		LoadMin: 2.8, CycleMinNoQueue: 18.7, TruckIDs: ids("DT-", 201, 209),
	}
	rF1 = ReplacementFleet{
		ID: "F1", Name: "Fleet EX-01", IsActive: true, LoaderUnitID: sp("EX-01"),
		LoaderPasses: map[string]float64{"HD785-7": 5}, MaterialCode: "OB",
		LoadMin: 3.1, CycleMinNoQueue: 23.2, TruckIDs: ids("DT-", 101, 107),
	}
	rF3 = ReplacementFleet{
		ID: "F3", Name: "Fleet EX-03", IsActive: true, LoaderUnitID: sp("EX-03"),
		LoaderPasses: map[string]float64{"FMX440-8x4": 8, "HD465-7R": 6}, MaterialCode: "COAL",
		LoadMin: 4, CycleMinNoQueue: 28.6, TruckIDs: ids("DT-", 301, 304),
	}
	rF4 = ReplacementFleet{
		ID: "F4", Name: "Fleet EX-04", IsActive: true, LoaderUnitID: sp("EX-04"),
		LoaderPasses: map[string]float64{"HD465-7R": 5, "HD785-7": 8}, MaterialCode: "OB",
		LoadMin: 2.8, CycleMinNoQueue: 24.2, TruckIDs: ids("DT-", 210, 213),
	}
	rFleets = []ReplacementFleet{rF1, rF2, rF3, rF4}
	rPay    = map[string]map[string]float64{
		"HD785-7": {"OB": 40}, "HD465-7R": {"OB": 24}, "FMX440-8x4": {"COAL": 30}, "HD-FAKE": {"COAL": 10},
	}
)

// rt is the old t(): fleet "" and eta < 0 are null.
func rt(unit, model, fleet string, eta float64, st UnitStatus) ReplacementTruck {
	tr := ReplacementTruck{UnitID: unit, ModelID: model, Status: st, Payloads: rPay[model]}
	if fleet != "" {
		tr.FleetID = sp(fleet)
	}
	if eta >= 0 {
		tr.EtaMin = f64(eta)
	}
	return tr
}

func rTrucks() []ReplacementTruck {
	return []ReplacementTruck{
		rt("DT-101", "HD785-7", "F1", 10, StatusOperating),
		rt("DT-102", "HD785-7", "F1", 4, StatusOperating),
		rt("DT-103", "HD785-7", "F1", 6, StatusBreakdown),
		rt("DT-204", "HD465-7R", "F2", 0, StatusBreakdown),
		rt("DT-206", "HD465-7R", "F2", 1, StatusOperating),
		rt("DT-210", "HD465-7R", "F4", -1, StatusOperating),
		rt("DT-299", "HD465-7R", "", 5, StatusStandby),
		rt("DT-301", "FMX440-8x4", "F3", 8, StatusOperating),
		rt("DT-305", "FMX440-8x4", "", 3, StatusStandby),
		rt("DT-900", "HD-FAKE", "", 2, StatusStandby),
	}
}

func candidateIDs(p ReplacementPlan) []string {
	out := []string{}
	for _, c := range p.Candidates {
		out = append(out, c.UnitID)
	}
	return out
}

func TestPlanReplacement(t *testing.T) {
	without206 := func() []ReplacementTruck {
		ts := rTrucks()
		for i := range ts {
			if ts[i].UnitID == "DT-206" {
				ts[i].Status = StatusMaintenance
			}
		}
		return ts
	}
	without305 := slices.DeleteFunc(rTrucks(), func(x ReplacementTruck) bool { return x.UnitID == "DT-305" })
	// two other fleets whose MF differs by less than 1e-9: the ETA decides, not the MF
	tieA := ReplacementFleet{
		ID: "FA", LoaderPasses: map[string]float64{"HD465-7R": 5}, MaterialCode: "OB",
		LoadMin: 2.8 + 1e-12, CycleMinNoQueue: 18.7, TruckIDs: []string{"A1", "A2"},
	}
	tieB := tieA
	tieB.ID, tieB.LoadMin, tieB.TruckIDs = "FB", 2.8, []string{"B1", "B2"}
	tieT := ReplacementFleet{
		ID: "FT", LoaderPasses: map[string]float64{"HD465-7R": 5}, MaterialCode: "OB",
		LoadMin: 3, CycleMinNoQueue: 15, TruckIDs: []string{"T1", "T2"},
	}
	// FS keeps MF >= 1 after giving a truck (short false); FO has one truck and drops to 0 (short true)
	fs := ReplacementFleet{ID: "FS", LoadMin: 3, CycleMinNoQueue: 15, TruckIDs: ids("S-", 1, 10)}
	fo := ReplacementFleet{ID: "FO", LoadMin: 3, CycleMinNoQueue: 15, TruckIDs: []string{"O-1"}}
	hd := func(unit, fleet string, eta float64) ReplacementTruck {
		return rt(unit, "HD465-7R", fleet, eta, StatusOperating)
	}

	cases := []struct {
		name   string
		broken string
		target ReplacementFleet
		fleets []ReplacementFleet
		trucks []ReplacementTruck
		check  func(t *testing.T, p ReplacementPlan)
	}{
		{"konteks MF tanpa truk rusak", "DT-204", rF2, rFleets, rTrucks(), func(t *testing.T, p ReplacementPlan) {
			closeTo(t, "mfWithout", p.Context.MFWithout, 1.198, 3)
			if !p.Context.Enough || p.Context.TrucksWithout != 8 {
				t.Errorf("context = %+v", p.Context)
			}
		}},
		{"urutan kandidat: standby dulu, lalu fleet lain urut MF asal", "DT-204", rF2, rFleets, rTrucks(), checkTruckOrder},
		{"daftar tidak bisa dipakai dengan alasan", "DT-204", rF2, rFleets, rTrucks(), checkTruckUnavailable},
		{"truk lain di fleet target yang breakdown/maintenance ikut tidak dihitung", "DT-204", rF2, rFleets, without206(), func(t *testing.T, p ReplacementPlan) {
			if p.Context.TrucksWithout != 7 {
				t.Errorf("trucksWithout = %d", p.Context.TrucksWithout)
			}
			closeTo(t, "mfWithout", p.Context.MFWithout, 7*2.8/18.7, 3)
			closeTo(t, "targetMfAfter", p.Candidates[0].TargetMFAfter, 8*2.8/18.7, 3)
		}},
		{"target FMX tanpa FMX bebas: kandidat kosong", "DT-301", rF3, rFleets, without305, func(t *testing.T, p ReplacementPlan) {
			if p.Candidates == nil || len(p.Candidates) != 0 {
				t.Errorf("candidates = %#v", p.Candidates)
			}
		}},
		{
			"MF beda < 1e-9 dianggap sama: ETA yang menentukan", "T1", tieT,
			[]ReplacementFleet{tieA, tieB, tieT},
			[]ReplacementTruck{hd("A1", "FA", 5), hd("A2", "FA", 6), hd("B1", "FB", 2), hd("B2", "FB", 9)},
			func(t *testing.T, p ReplacementPlan) {
				if got := candidateIDs(p); !slices.Equal(got, []string{"B1", "A1", "A2", "B2"}) {
					t.Errorf("candidates = %v", got)
				}
			},
		},
		{
			"short: false bila MF asal tetap >= 1, true bila fleet asal habis", "T1", tieT,
			[]ReplacementFleet{tieT, fs, fo},
			[]ReplacementTruck{hd("S-001", "FS", 1), hd("O-1", "FO", 1)},
			checkShort,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.check(t, PlanReplacement(c.broken, c.target, c.fleets, c.trucks))
		})
	}
}

func checkTruckOrder(t *testing.T, p ReplacementPlan) {
	if got := candidateIDs(p); !slices.Equal(got, []string{"DT-299", "DT-102", "DT-101", "DT-210"}) {
		t.Fatalf("candidates = %v", got)
	}
	if c := p.Candidates[0]; c.Group != GroupStandby || c.Source != nil {
		t.Errorf("DT-299 = %+v", c)
	}
	c := p.Candidates[1]
	if c.Group != GroupOtherFleet || c.Source == nil || c.Source.FleetID != "F1" || !c.Source.Short {
		t.Fatalf("DT-102 = %+v", c)
	}
	// DT-103 (F1) breakdown: MF F1 counts 6 trucks, not 7
	closeTo(t, "mfBefore", c.Source.MFBefore, 0.802, 3)
	closeTo(t, "mfAfter", c.Source.MFAfter, 0.668, 3)
	closeTo(t, "targetMfAfter", c.TargetMFAfter, 1.348, 3)
}

func checkTruckUnavailable(t *testing.T, p ReplacementPlan) {
	for _, u := range []Unavailable{
		{"DT-305", "FMX440-8x4", "model_incompatible"},
		{"DT-103", "HD785-7", "breakdown"},
		{"DT-900", "HD-FAKE", "no_payload"},
	} {
		if !slices.Contains(p.Unavailable, u) {
			t.Errorf("unavailable misses %+v: %+v", u, p.Unavailable)
		}
	}
	all := candidateIDs(p)
	for _, u := range p.Unavailable {
		all = append(all, u.UnitID)
	}
	if slices.Contains(all, "DT-204") || slices.Contains(all, "DT-206") {
		t.Errorf("target trucks listed: %v", all)
	}
	if !slices.IsSortedFunc(p.Unavailable, byUnit) {
		t.Errorf("unavailable not sorted: %+v", p.Unavailable)
	}
}

func checkShort(t *testing.T, p ReplacementPlan) {
	if got := candidateIDs(p); !slices.Equal(got, []string{"S-001", "O-1"}) {
		t.Fatalf("candidates = %v", got)
	}
	s, o := p.Candidates[0].Source, p.Candidates[1].Source
	closeTo(t, "FS mfBefore", s.MFBefore, 2, 9)
	closeTo(t, "FS mfAfter", s.MFAfter, 1.8, 9)
	if s.Short {
		t.Error("FS short = true")
	}
	if o.MFAfter != 0 || !o.Short {
		t.Errorf("FO source = %+v", o)
	}
}

func TestByEta(t *testing.T) {
	eta := func(v float64) ReplacementTruck {
		if v < 0 {
			return ReplacementTruck{}
		}
		return ReplacementTruck{EtaMin: f64(v)}
	}
	cases := []struct {
		a, b float64 // < 0 is null
		want int
	}{
		{-1, 3, 1}, {3, -1, -1}, {-1, -1, 0}, {2, 5, -1}, {5, 2, 1}, {4, 4, 0},
	}
	for _, c := range cases {
		if got := byEta(eta(c.a), eta(c.b)); got != c.want {
			t.Errorf("byEta(%v, %v) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// Kalibrasi F2 di data/master/fleets.json
var calF2 = FleetCalibration{
	TruckModel: "HD465-7R", Trucks: 9, PassesPerTruck: 5, HaulKm: 2.34, LoadMin: 2.8, HaulLoadedMin: 8.2,
	DumpMin: 1.2, ReturnEmptyMin: 6.5, CycleTimeMinNoQueue: 18.7, MatchFactor: 1.36, QueueMinPerCycleEst: 6.8,
	ProductivityPerHour: 422, Unit: "BCM", PerShiftEst: 4010, RitasePerTruckPerShift: 18.6, FuelRatioEst: f64(0.92),
	Note: "seed",
}

var (
	lF2    = LoaderTarget{ID: "F2", Name: "Fleet EX-02", LoaderUnitID: "EX-02", TruckModels: []string{"HD465-7R"}, Calibration: calF2, WorkingTrucks: 8}
	pc850  = map[string]float64{"HD465-7R": 6, "FMX440-8x4": 8}
	pc1250 = map[string]float64{"HD465-7R": 5, "HD785-7": 8}
)

// opt is the old opt(): PC850-8, cycle 26, standby, no fleet.
func opt(unit string, over func(*LoaderOption)) LoaderOption {
	o := LoaderOption{UnitID: unit, ModelID: "PC850-8", Passes: pc850, CycleS: f64(26), Status: StatusStandby}
	if over != nil {
		over(&o)
	}
	return o
}

func loadAfter(passes, cycleS float64) float64 { return (passes*cycleS + 35) / 60 }

func TestLoaderSwap(t *testing.T) {
	b := LoaderSwapBase(calF2, LoaderSwap{Passes: 6, LoaderCycleS: 26})
	closeTo(t, "loadMin", b.LoadMin, loadAfter(6, 26), 6)
	closeTo(t, "cycle", b.CycleMinNoQueue, 18.7-2.8+loadAfter(6, 26), 6)
	if b.HaulKm != 2.34 {
		t.Errorf("haulKm = %v", b.HaulKm)
	}

	c := LoaderSwapCalibration(calF2, LoaderSwap{Passes: 6, LoaderCycleS: 26},
		SwapParams{PlanParams: PlanParams{Trucks: 9, Payload: 24, TruckWorkingLph: 52, LoaderWorkingLph: 48}, Note: "ganti"})
	want := FleetCalibration{
		TruckModel: "HD465-7R", PassesPerTruck: 6, HaulKm: 2.34, HaulLoadedMin: 8.2, DumpMin: 1.2,
		ReturnEmptyMin: 6.5, LoadMin: 3.2, CycleTimeMinNoQueue: 19.1, MatchFactor: 1.5, Unit: "BCM", Note: "ganti",
	}
	got := FleetCalibration{
		TruckModel: c.TruckModel, PassesPerTruck: c.PassesPerTruck, HaulKm: c.HaulKm,
		HaulLoadedMin: c.HaulLoadedMin, DumpMin: c.DumpMin, ReturnEmptyMin: c.ReturnEmptyMin, LoadMin: c.LoadMin,
		CycleTimeMinNoQueue: c.CycleTimeMinNoQueue, MatchFactor: c.MatchFactor, Unit: c.Unit, Note: c.Note,
	}
	if got != want {
		t.Errorf("calibration = %+v, want %+v", got, want)
	}
}

func loaderIDs(p LoaderReplacementPlan) []string {
	out := []string{}
	for _, c := range p.Candidates {
		out = append(out, c.Option.UnitID)
	}
	return out
}

func TestPlanLoaderReplacement(t *testing.T) {
	main := []LoaderOption{
		opt("EX-02", func(o *LoaderOption) { o.Status, o.ModelID, o.Passes = StatusBreakdown, "PC1250-8", pc1250 }),
		opt("EX-01", func(o *LoaderOption) {
			o.ModelID, o.Passes, o.CycleS, o.Status = "PC2000-8", map[string]float64{"HD785-7": 5}, f64(30), StatusOperating
		}),
		opt("EX-04", func(o *LoaderOption) {
			o.ModelID, o.Passes, o.CycleS, o.Status = "PC1250-8", pc1250, f64(27), StatusOperating
			o.Fleet = &LoaderOptionFleet{ID: "F4", Name: "Fleet EX-04", TruckIDs: []string{"DT-210", "DT-211", "DT-212", "DT-213"}}
		}),
		opt("EX-03", func(o *LoaderOption) {
			o.Status = StatusOperating
			o.Fleet = &LoaderOptionFleet{ID: "F3", Name: "Fleet EX-03", TruckIDs: []string{"DT-301", "DT-302"}}
		}),
		opt("EX-05", nil),
		opt("EX-06", func(o *LoaderOption) { o.Status = StatusMaintenance }),
		opt("EX-07", func(o *LoaderOption) { o.Status = StatusOffline }),
	}
	mixed := lF2
	mixed.TruckModels = []string{"HD465-7R", "HD785-7"}
	noModels := lF2
	noModels.TruckModels = nil
	// the calibration's model is not in TruckModels: passes come from TruckModels[0]
	otherModel := lF2
	otherModel.TruckModels = []string{"HD785-7"}
	idle := lF2
	idle.WorkingTrucks = 0

	cases := []struct {
		name    string
		target  LoaderTarget
		options []LoaderOption
		check   func(t *testing.T, p LoaderReplacementPlan)
	}{
		{"excavator rusak sendiri tidak ikut; bebas dulu, lalu fleet lain urut truk paling sedikit", lF2, main, func(t *testing.T, p LoaderReplacementPlan) {
			if got := loaderIDs(p); !slices.Equal(got, []string{"EX-05", "EX-03", "EX-04"}) {
				t.Fatalf("candidates = %v", got)
			}
			if c := p.Candidates[0]; c.Group != GroupIdle || c.Source != nil {
				t.Errorf("EX-05 = %+v", c)
			}
			if c := p.Candidates[1]; c.Group != GroupOtherFleet || *c.Source != (LoaderSource{"F3", "Fleet EX-03", 2}) {
				t.Errorf("EX-03 = %+v", c)
			}
		}},
		{"MF sesudah ganti memakai waktu muat excavator baru dan truk yang kerja", lF2, main, func(t *testing.T, p LoaderReplacementPlan) {
			load := loadAfter(6, 26)
			c := p.Candidates[0]
			closeTo(t, "loadMinAfter", c.LoadMinAfter, load, 6)
			closeTo(t, "targetMfAfter", c.TargetMFAfter, 8*load/(18.7-2.8+load), 6)
			if p.Trucks != 8 {
				t.Errorf("trucks = %d", p.Trucks)
			}
		}},
		{"tidak bisa dipakai: model truk tidak bisa dimuat, maintenance, offline", lF2, main, func(t *testing.T, p LoaderReplacementPlan) {
			want := []Unavailable{
				{"EX-01", "PC2000-8", "model_incompatible"},
				{"EX-06", "PC850-8", "maintenance"},
				{"EX-07", "PC850-8", "offline"},
			}
			if !slices.Equal(p.Unavailable, want) {
				t.Errorf("unavailable = %+v", p.Unavailable)
			}
		}},
		{
			"fleet truk campur: excavator harus bisa memuat semua modelnya", mixed,
			[]LoaderOption{opt("EX-05", nil), opt("EX-04", func(o *LoaderOption) { o.ModelID, o.Passes, o.CycleS = "PC1250-8", pc1250, f64(27) })},
			func(t *testing.T, p LoaderReplacementPlan) {
				if got := loaderIDs(p); !slices.Equal(got, []string{"EX-04"}) {
					t.Errorf("candidates = %v", got)
				}
				if !slices.Equal(p.Unavailable, []Unavailable{{"EX-05", "PC850-8", "model_incompatible"}}) {
					t.Errorf("unavailable = %+v", p.Unavailable)
				}
			},
		},
		{
			"tanpa TruckModels: model kalibrasi yang dipakai", noModels,
			[]LoaderOption{opt("EX-05", nil), opt("EX-01", func(o *LoaderOption) { o.ModelID, o.Passes = "PC2000-8", map[string]float64{"HD785-7": 5} })},
			func(t *testing.T, p LoaderReplacementPlan) {
				if got := loaderIDs(p); !slices.Equal(got, []string{"EX-05"}) {
					t.Errorf("candidates = %v", got)
				}
				if !slices.Equal(p.Unavailable, []Unavailable{{"EX-01", "PC2000-8", "model_incompatible"}}) {
					t.Errorf("unavailable = %+v", p.Unavailable)
				}
			},
		},
		{
			"passes model kalibrasi tidak ada: pakai TruckModels[0]", otherModel,
			[]LoaderOption{opt("EX-08", func(o *LoaderOption) { o.Passes = map[string]float64{"HD785-7": 8} })},
			func(t *testing.T, p LoaderReplacementPlan) {
				closeTo(t, "loadMinAfter", p.Candidates[0].LoadMinAfter, loadAfter(8, 26), 9)
			},
		},
		{
			"cycle kosong: default 28 detik", lF2,
			[]LoaderOption{opt("EX-05", func(o *LoaderOption) { o.CycleS = nil })},
			func(t *testing.T, p LoaderReplacementPlan) {
				closeTo(t, "loadMinAfter", p.Candidates[0].LoadMinAfter, loadAfter(6, 28), 9)
			},
		},
		{"tanpa truk kerja: MF 0", idle, []LoaderOption{opt("EX-05", nil)}, func(t *testing.T, p LoaderReplacementPlan) {
			if p.Trucks != 0 || p.Candidates[0].TargetMFAfter != 0 {
				t.Errorf("plan = %+v", p)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.check(t, PlanLoaderReplacement(c.target, c.options))
		})
	}
}
