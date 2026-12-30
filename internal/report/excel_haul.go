package report

import (
	"time"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// splitTypes are the reports with a haul tab (SPLIT_TYPES).
var splitTypes = []string{typeProduction, typeRitase, typeFuel, typeAvailability, typeTimeModel}

// haulLabel is HAUL_LABEL of A:lib/haul-plan.ts.
var haulLabel = map[string]string{mining.HaulInternal: "Hauling internal", mining.HaulExternal: "Hauling eksternal"}

const (
	totalHauledNote = "Total diangkut menjumlahkan internal dan eksternal. Material yang sama bisa terhitung dua kali, jadi ini bukan angka produksi."
	nowNote         = "Capaian dihitung terhadap plan sampai saat ini."
	hPlanVsActual   = "Plan vs aktual"
	hGroup          = "Kelompok"
	hActualTon      = "Aktual (ton)"
	hPlanNow        = "Plan sampai saat ini"
	hAchieved       = "Capaian"
	hTonKmRatio     = "Fuel ratio (L/ton km)"
	kGroup          = "group"
	kActual         = "actual"
	kPct            = "pct"
)

// achieved is `share` of the old controller: actual over plan, null without a plan or with a plan of 0.
func achieved(actual jsjson.Num, plan *jsjson.Num) any {
	if plan == nil || *plan == 0 {
		return nil
	}
	return num(float64(actual) / float64(*plan))
}

// runningSum adds v to sum; once a value is missing the sum stays missing.
func runningSum(sum, v *jsjson.Num) *jsjson.Num {
	if sum == nil || v == nil {
		return nil
	}
	return ptr(*sum + *v)
}

// haulSheets is haulSheets: plan against actual per group, and the achievement per hour or per day like the
// Performance page.
func (b reportBuilder) haulSheets(h HaulReportDTO) []ReportSheetDTO {
	groups := make([]row, len(h.Groups))
	for i, g := range h.Groups {
		r := &groups[i]
		r.Set(kGroup, b.tr(haulLabel[g.Group]))
		r.Set(kActual, g.Production.Actual)
		r.Set(kPlan, numOrNil(g.Production.Plan.Now))
		r.Set(kPct, achieved(g.Production.Actual, g.Production.Plan.Now))
		r.Set("full", numOrNil(g.Production.Plan.Full))
		r.Set(kRitase, g.Ritase)
	}
	name, first, label, note := "Pencapaian per jam", "Jam", format.Time, ""
	if h.Daily {
		name, first, label = "Pencapaian per hari", "Tanggal", format.DateShort
	}
	if h.View == haulAll {
		note = b.tr(totalHauledNote)
	}
	points := make([]row, len(h.Points))
	lang, loc := i18n.LocaleFrom(b.ctx), sitestate.DisplayLocation(b.ctx, time.UTC)
	planSum, actualSum := ptr(num(0)), ptr(num(0))
	for i, x := range h.Points {
		planSum, actualSum = runningSum(planSum, x.Plan), runningSum(actualSum, x.Actual)
		r := &points[i]
		r.Set("t", label(lang, loc, time.Time(x.T)))
		r.Set(kActual, numOrNil(x.Actual))
		r.Set(kPlan, numOrNil(x.Plan))
		r.Set("actualSum", numOrNil(actualSum))
		r.Set("planSum", numOrNil(planSum))
	}
	return []ReportSheetDTO{
		{
			Name: b.tr(hPlanVsActual), Note: b.tr(nowNote), Summary: true,
			Columns: []ReportColumnDTO{
				textCol(b.tr(hGroup), kGroup, w20), numCol(b.tr(hActualTon), kActual, xlsx.FmtInt, w14),
				numCol(b.tr(hPlanNow), kPlan, xlsx.FmtInt, w20), numCol(b.tr(hAchieved), kPct, xlsx.FmtPct, w12),
				numCol(b.tr("Plan penuh"), "full", xlsx.FmtInt, w14), numCol(b.tr(hRitase), kRitase, xlsx.FmtInt, w10),
			},
			Rows: groups,
		},
		{
			Name: b.tr(name), Note: note,
			Columns: []ReportColumnDTO{
				textCol(b.tr(first), "t", w12),
				{Header: b.tr(hActualTon), Key: kActual, NumFmt: xlsx.FmtInt, Width: w14, PlanKey: kPlan},
				numCol(hPlan, kPlan, xlsx.FmtInt, w12), numCol(b.tr("Aktual kumulatif"), "actualSum", xlsx.FmtInt, w17),
				numCol(b.tr("Plan kumulatif"), "planSum", xlsx.FmtInt, w16),
			},
			Rows: points,
		},
	}
}

// haulFuelSheet is haulFuelSheet: the fuel and the fuel ratio of each group against the plan.
func (b reportBuilder) haulFuelSheet(list []HaulGroupDTO) ReportSheetDTO {
	rows := make([]row, len(list))
	for i, g := range list {
		r := &rows[i]
		r.Set(kGroup, b.tr(haulLabel[g.Group]))
		r.Set("fuel", g.Fuel.Actual)
		r.Set(kPlan, numOrNil(g.Fuel.Plan.Now))
		r.Set(kPct, achieved(g.Fuel.Actual, g.Fuel.Plan.Now))
		r.Set("ratio", numOrNil(g.FuelRatio.Actual))
		r.Set("ratioPlan", numOrNil(g.FuelRatio.Plan))
	}
	return ReportSheetDTO{
		Name: b.tr(hPlanVsActual), Note: b.tr(nowNote), Summary: true,
		Columns: []ReportColumnDTO{
			textCol(b.tr(hGroup), kGroup, w20), numCol("Fuel (L)", "fuel", xlsx.FmtInt, w12),
			numCol(b.tr(hPlanNow), kPlan, xlsx.FmtInt, w20), numCol(b.tr(hAchieved), kPct, xlsx.FmtPct, w12),
			numCol(hTonKmRatio, "ratio", xlsx.FmtDec3, w20), numCol(b.tr("Plan fuel ratio"), "ratioPlan", xlsx.FmtDec3, w16),
		},
		Rows: rows,
	}
}
