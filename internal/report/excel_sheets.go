package report

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// The report types of REPORT_TYPES (M:reports/reports.controller.ts:63) and their titles, in the request language.
const (
	typeProduction   = "production"
	typeRitase       = "ritase"
	typeFuel         = "fuel"
	typeOverspeed    = "overspeed"
	typeAvailability = "availability"
	typeTimeModel    = "timemodel"
	typeP2H          = "p2h"
)

var reportTypes = []string{typeProduction, typeRitase, typeFuel, typeOverspeed, typeAvailability, typeTimeModel, typeP2H}

var reportTitles = map[string]string{
	typeProduction:   "Laporan Produksi Harian",
	typeRitase:       "Laporan Ritase per Unit",
	typeFuel:         "Laporan Fuel & Fuel Ratio",
	typeOverspeed:    "Laporan Overspeed",
	typeAvailability: "Laporan Breakdown & Ketersediaan",
	typeTimeModel:    "Laporan Jam Kerja Unit",
	typeP2H:          "Laporan P2H & Kesiapan Kerja",
}

// Display labels of enum codes (A:lib/status.ts SUSPECT_REASON, OVERSPEED_STATUS, CLASS_LABEL), translated on read.
var (
	suspectReasonLabel = map[string]string{
		"load_without_dump": "Muat tanpa buang", "dump_without_load": "Buang tanpa muat",
		"dwell_too_short": "Durasi muat/buang terlalu singkat", "cycle_too_long": "Siklus lebih dari 120 menit",
		"voided": "Tidak dihitung oleh control room", "shift_closed": "Datang setelah shift ditutup", "duplicate": "Sudah ditambah control room",
	}
	overspeedStatusLabel = map[string]string{"new": "Baru", "acknowledged": "Diterima", "coached": "Sudah dibina", "closed": "Ditutup"}
	classLabel           = map[string]string{
		"dump_truck": "Dump truck", "excavator": "Excavator", "dozer": "Dozer", "grader": "Grader", "water_truck": "Water truck",
		"fuel_truck": "Fuel truck", "light_vehicle": "Light vehicle", "adt": "ADT", "wheel_loader": "Wheel loader",
		"compactor": "Compactor", "tower_light": "Tower light", "genset": "Genset", "manhaul": "Manhaul", "support": "Unit support",
	}
)

// labelOf is labelOf of A:lib/status.ts: null stays null, a code without a label is shown as it is.
func (b reportBuilder) labelOf(table map[string]string, code *string) any {
	if code == nil {
		return nil
	}
	if l, ok := table[*code]; ok {
		return b.tr(l)
	}
	return *code
}

// Column widths of the old sheet builders (characters).
const (
	w6  = 6
	w20 = 20
	w40 = 40
	w7  = 7
	w8  = 8
	w9  = 9
	w10 = 10
	w11 = 11
	w12 = 12
	w13 = 13
	w14 = 14
	w15 = 15
	w16 = 16
	w17 = 17
	w18 = 18
	w22 = 22
	w24 = 24
	w30 = 30
	w34 = 34
)

// Texts and keys that come up in more than one sheet.
const (
	hFleet       = "Fleet"
	hMaterial    = "Material"
	hUnit        = "Unit"
	hOperator    = "Operator"
	hTarget      = "Target"
	hRitase      = "Ritase"
	hTime        = "Waktu"
	hClass       = "Kelas"
	hPlan        = "Plan"
	hEWH         = "EWH (jam)"
	hBreakdownH  = "Breakdown (jam)"
	hProduction  = "Produksi"
	kUnitID      = "unitId"
	kFleetID     = "fleetId"
	kMaterial    = "material"
	hFront       = "Front loading"
	kFrontName   = "frontName"
	kVolume      = "volume"
	kRitase      = "ritase"
	kTs          = "ts"
	kCls         = "cls"
	kPlan        = "plan"
	secsPerMin   = 60
	roundTenths  = 10
	slotKeyStart = "h"
)

// row is one sheet row: an object in the key order of the old object literal, so the JSON preview and the workbook read
// the same values. A value is a string, a float, an int64, a bool, nil, a jsjson.Num or jsjson.Time, or (kept only in
// the preview) the `actual` array of a fleet.
type row = jsjson.Object[any]

// ReportColumnDTO is one column of a sheet. The key order is the one of every old literal (header, key, numFmt, width,
// planKey); a missing width, format or plan key is left out.
type ReportColumnDTO struct {
	Header  string  `json:"header"`
	Key     string  `json:"key"`
	NumFmt  string  `json:"numFmt,omitempty"`
	Width   float64 `json:"width,omitempty"`
	PlanKey string  `json:"planKey,omitempty"`
}

// ReportSheetDTO is a SheetSpec of the old excel.ts: the sheet of the JSON preview and of the workbook.
type ReportSheetDTO struct {
	Name string `json:"name"`
	Note string `json:"note,omitempty"`
	// Summary marks a period summary table (the preview does not filter or sort it).
	Summary bool              `json:"summary,omitempty"`
	Columns []ReportColumnDTO `json:"columns"`
	Rows    []row             `json:"rows"`
}

// ReportBookDTO is `{title, periodLabel, haul, sheets}` of buildReport (the data of GET /api/reports/{type}).
type ReportBookDTO struct {
	Title       string           `json:"title"`
	PeriodLabel string           `json:"periodLabel"`
	Haul        *string          `json:"haul" enum:"internal,external,all" doc:"The haul tab of the report, null when it has none."`
	Sheets      []ReportSheetDTO `json:"sheets"`
}

func textCol(header, key string, width float64) ReportColumnDTO {
	return ReportColumnDTO{Header: header, Key: key, Width: width}
}

func numCol(header, key, numFmt string, width float64) ReportColumnDTO {
	return ReportColumnDTO{Header: header, Key: key, NumFmt: numFmt, Width: width}
}

// rowOf is the object spread `{...v}` of a DTO: its JSON keys in their order.
func rowOf(v any) (row, error) {
	b, err := jsjson.Marshal(v)
	if err != nil {
		return row{}, err
	}
	var r row
	return r, json.Unmarshal(b, &r)
}

// rowsOf spreads each item into a row; extra then adds or replaces keys (a replaced key keeps its place, like a JS spread).
func rowsOf[T any](list []T, extra func(T, *row)) ([]row, error) {
	out := make([]row, len(list))
	for i, v := range list {
		r, err := rowOf(v)
		if err != nil {
			return nil, fmt.Errorf("report: excel row: %w", err)
		}
		if extra != nil {
			extra(v, &r)
		}
		out[i] = r
	}
	return out, nil
}

// numOrNil is a nullable number as a row value.
func numOrNil(n *jsjson.Num) any {
	if n == nil {
		return nil
	}
	return *n
}

// hours is `Math.round((s / 3600) * 10) / 10`.
func hours(s float64) float64 {
	return jsmath.Round(float64(s/secondsPerHour*roundTenths)) / roundTenths
}

// cells is a row as the cell values of xlsx.Build; the arrays of the preview are not cells.
func cells(r row) map[string]any {
	m := map[string]any{}
	for _, k := range r.Keys() {
		v, _ := r.Get(k)
		switch x := v.(type) {
		case nil, string, float64, int64, bool:
			m[k] = x
		case jsjson.Num:
			m[k] = float64(x)
		case jsjson.Time:
			m[k] = time.Time(x)
		}
	}
	return m
}

func (s ReportSheetDTO) sheet() xlsx.Sheet {
	cols := make([]xlsx.Column, len(s.Columns))
	for i, c := range s.Columns {
		cols[i] = xlsx.Column{Header: c.Header, Key: c.Key, Width: c.Width, NumFmt: c.NumFmt, PlanKey: c.PlanKey}
	}
	rows := make([]map[string]any, len(s.Rows))
	for i, r := range s.Rows {
		rows[i] = cells(r)
	}
	return xlsx.Sheet{Name: s.Name, Note: s.Note, Columns: cols, Rows: rows}
}

var fileSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Export is the file branch of reportController: the book as a workbook (format xlsx) or a CSV (format csv) of the site,
// and the file name `title.toLowerCase().replace(/[^a-z0-9]+/g, '-') + '.' + format`.
func (s *Service) Export(ctx context.Context, b ReportBookDTO, format string) (file []byte, name string, err error) {
	cfg, err := siteFileConfig(ctx)
	if err != nil {
		return nil, "", err
	}
	name = fileSlugRe.ReplaceAllString(strings.ToLower(b.Title), "-") + "." + format
	if format == formatCSV {
		return buildCSV(ctx, b.Title, b.PeriodLabel, cfg.Site.Name, b.Sheets), name, nil
	}
	sheets := make([]xlsx.Sheet, len(b.Sheets))
	for i, sh := range b.Sheets {
		sheets[i] = sh.sheet()
	}
	file, err = xlsx.Build(ctx, b.Title, b.PeriodLabel, cfg.Site.Name, sheets)
	if err != nil {
		return nil, "", err
	}
	return file, name, nil
}

// reportBuilder builds the sheets of one report type (buildReport of the old controller).
type reportBuilder struct {
	ctx context.Context
	s   *Service
	p   Period
	// view is the haul tab of the report; split is false when the report or the site has none (view is then haulAll).
	view  string
	split bool
}

func (b reportBuilder) tr(id string, args ...any) string { return i18n.Tr(b.ctx, id, args...) }

func (b reportBuilder) trData(s string) string { return i18n.TrData(b.ctx, s) }

// Report is buildReport: the title, the period label and the sheets of a report type (one of reportTypes). The JSON
// preview and the workbook come from the same book, so their numbers are equal. view is the haul tab: P2H and overspeed
// are always every unit.
func (s *Service) Report(ctx context.Context, typ string, p Period, view string) (ReportBookDTO, error) {
	b := reportBuilder{ctx: ctx, s: s, p: p, view: haulAll}
	book := ReportBookDTO{Title: b.tr(reportTitles[typ]), PeriodLabel: p.Label}
	var err error
	if slices.Contains(splitTypes, typ) {
		if b.split, err = s.HasHaulGroups(ctx); err != nil {
			return ReportBookDTO{}, err
		}
	}
	if b.split {
		b.view, book.Haul = view, &view
		if view != haulAll {
			book.Title += ", " + b.tr(haulLabel[view])
		}
	}
	book.Sheets, err = b.sheets(typ)
	if err != nil {
		return ReportBookDTO{}, err
	}
	return book, nil
}

func (b reportBuilder) sheets(typ string) (sheets []ReportSheetDTO, err error) {
	switch typ {
	case typeProduction:
		sheets, err = b.production()
	case typeRitase:
		sheets, err = b.ritase()
	case typeFuel:
		sheets, err = b.fuel()
	case typeOverspeed:
		sheets, err = b.overspeed()
	case typeAvailability, typeTimeModel:
		sheets, err = b.availability(typ == typeAvailability)
	case typeP2H:
		sheets, err = b.p2h()
	default:
		err = fmt.Errorf("report: unknown report type %q", typ)
	}
	return sheets, err
}

// ---- production ----

func (b reportBuilder) production() ([]ReportSheetDTO, error) {
	d, err := b.s.Production(b.ctx, b.p, b.view)
	if err != nil {
		return nil, err
	}
	o, err := b.s.Overview(b.ctx, b.p, b.view)
	if err != nil {
		return nil, err
	}
	fh, err := b.s.FleetHourlyReport(b.ctx, b.p, b.view)
	if err != nil {
		return nil, err
	}
	sheets, target, note := []ReportSheetDTO{b.summarySheet(o)}, hTarget, ""
	if o.Haul != nil {
		sheets, target = b.haulSheets(*o.Haul), hPlan
		if b.view == haulAll {
			note = b.tr(totalHauledNote)
		}
	}
	perFleet, err := b.perFleetSheets(fh)
	if err != nil {
		return nil, err
	}
	daily, err := rowsOf(d.Daily, func(x ReportDailyDTO, r *row) { r.Set(kMaterial, b.trData(x.MaterialName)) })
	if err != nil {
		return nil, err
	}
	return append(append(sheets, perFleet...), ReportSheetDTO{
		Name: b.tr("Harian 30 hari"), Note: note,
		Columns: []ReportColumnDTO{
			textCol(b.tr("Tanggal"), "day", w12), textCol(hMaterial, kMaterial, w12),
			numCol("Volume", kVolume, xlsx.FmtInt, w12), numCol(target, "target", xlsx.FmtInt, w12),
			numCol(b.tr(hRitase), kRitase, xlsx.FmtInt, 0),
		},
		Rows: daily,
	}), nil
}

// summarySheet is "Ringkasan": the actual, target, achievement and ritase of each material of the overview.
func (b reportBuilder) summarySheet(o OverviewDTO) ReportSheetDTO {
	rows := make([]row, len(o.Production))
	for i, x := range o.Production {
		var r row
		r.Set("m", b.trData(x.Name)+" ("+mining.UnitLabel(x.Unit)+")")
		r.Set("a", x.Actual)
		r.Set("t", x.Target)
		if x.Target != 0 {
			r.Set("p", num(float64(x.Actual)/float64(x.Target)))
		} else {
			r.Set("p", nil)
		}
		r.Set("r", int64(x.Ritase))
		rows[i] = r
	}
	return ReportSheetDTO{
		Name:    b.tr("Ringkasan"),
		Summary: true,
		Columns: []ReportColumnDTO{
			textCol(hMaterial, "m", w14), numCol(b.tr("Aktual"), "a", xlsx.FmtInt, w14), numCol(hTarget, "t", xlsx.FmtInt, w14),
			numCol(b.tr("Capaian"), "p", xlsx.FmtPct, w12), numCol(b.tr(hRitase), "r", xlsx.FmtInt, w10),
		},
		Rows: rows,
	}
}

// perFleetSheets is one table per material (OB and Coal apart); the hour columns follow the last shift of the period.
func (b reportBuilder) perFleetSheets(fh FleetHourlyDTO) ([]ReportSheetDTO, error) {
	var out []ReportSheetDTO
	for _, m := range fh.Materials {
		note := ""
		if fh.Shift != nil {
			note = b.tr("Actual per jam: {0}, rata-rata per shift di periode ini", b.trData(fh.Shift.Name))
			if b.split {
				note += ". " + b.tr("Plan bulanan klien dibagi ke fleet menurut kapasitasnya")
			}
		}
		cols := []ReportColumnDTO{
			textCol(hFleet, kFleetID, w7), textCol(b.tr("Nama fleet"), "fleetName", w18),
			textCol(b.tr(hFront), kFrontName, w22), textCol(hMaterial, kMaterial, w12),
			numCol(b.tr("Plan per jam"), kPlan, xlsx.FmtInt, w12),
		}
		for i, l := range fh.SlotLabels {
			cols = append(cols, ReportColumnDTO{Header: l, Key: slotKeyStart + strconv.Itoa(i), NumFmt: xlsx.FmtInt, Width: w7, PlanKey: kPlan})
		}
		cols = append(cols, numCol(b.tr(hProduction), kVolume, xlsx.FmtInt, w11), textCol("Problem productivity", "problem", w30))
		material := b.trData(m.Name)
		rows, err := rowsOf(m.Fleets, func(f ReportFleetHourlyDTO, r *row) {
			r.Set(kMaterial, material)
			r.Set(kPlan, numOrNil(f.PlanPerHour))
			for i, v := range f.Actual {
				r.Set(slotKeyStart+strconv.Itoa(i), numOrNil(v))
			}
		})
		if err != nil {
			return nil, err
		}
		out = append(out, ReportSheetDTO{Name: b.tr("Per fleet {0}", b.trData(m.Name)), Note: note, Columns: cols, Rows: rows})
	}
	return out, nil
}

// ---- ritase ----

func (b reportBuilder) ritase() ([]ReportSheetDTO, error) {
	d, err := b.s.Production(b.ctx, b.p, b.view)
	if err != nil {
		return nil, err
	}
	units, err := rowsOf(d.Units, func(u ReportUnitCycleDTO, r *row) {
		if u.AvgCycleS != nil {
			r.Set("ct", num(float64(*u.AvgCycleS)/secsPerMin))
		} else {
			r.Set("ct", nil)
		}
	})
	if err != nil {
		return nil, err
	}
	suspects, err := rowsOf(d.Suspects, func(s ReportSuspectDTO, r *row) {
		r.Set(kTs, s.DumpEndAt)
		r.Set("suspectReason", b.labelOf(suspectReasonLabel, s.SuspectReason))
	})
	if err != nil {
		return nil, err
	}
	return []ReportSheetDTO{
		{
			Name: b.tr("Ritase per unit"),
			Columns: []ReportColumnDTO{
				textCol(hUnit, kUnitID, w9), textCol(hOperator, "operatorName", w22), textCol(hFleet, kFleetID, w7),
				textCol(b.tr(hFront), kFrontName, w22), numCol(b.tr(hRitase), kRitase, xlsx.FmtInt, 0),
				numCol("Volume", kVolume, xlsx.FmtInt, w11), numCol(b.tr("Payload rata-rata"), "avgPayload", xlsx.FmtDec1, w16),
				numCol(b.tr("CT rata-rata (mnt)"), "ct", xlsx.FmtDec1, w17), numCol(b.tr("Rit/jam"), "ritPerHour", xlsx.FmtDec2, 0),
			},
			Rows: units,
		},
		{
			Name: b.tr("Perlu dicek"),
			Columns: []ReportColumnDTO{
				numCol(b.tr(hTime), kTs, xlsx.FmtDT, w18), textCol(hUnit, kUnitID, w9), textCol(hFleet, kFleetID, w7),
				textCol(b.tr("Alasan"), "suspectReason", w22),
			},
			Rows: suspects,
		},
	}, nil
}

// ---- fuel ----

func (b reportBuilder) fuel() ([]ReportSheetDTO, error) {
	d, err := b.s.Fuel(b.ctx, b.p, b.view)
	if err != nil {
		return nil, err
	}
	units, err := rowsOf(d.Units, nil)
	if err != nil {
		return nil, err
	}
	fleets, err := rowsOf(d.Fleets, func(f ReportFuelFleetDTO, r *row) { r.Set(kMaterial, b.trData(f.MaterialName)) })
	if err != nil {
		return nil, err
	}
	refuels, err := rowsOf(d.Refuels, func(x ReportRefuelDTO, r *row) {
		r.Set(kTs, x.Ts)
		flag := ""
		if x.Flagged {
			flag = b.tr("Ya")
		}
		r.Set("flag", flag)
	})
	if err != nil {
		return nil, err
	}
	var sheets []ReportSheetDTO
	ratio, target := numCol("Fuel ratio", "ratio", xlsx.FmtDec2, w11), numCol(hTarget, "target", xlsx.FmtDec2, 0)
	if d.Haul != nil {
		sheets = append(sheets, b.haulFuelSheet(d.Haul.Groups))
		ratio, target = numCol(hTonKmRatio, "ratio", xlsx.FmtDec3, w20), numCol(hPlan, "target", xlsx.FmtDec3, 0)
	}
	return append(sheets, []ReportSheetDTO{
		{
			Name: b.tr("Per unit"),
			Columns: []ReportColumnDTO{
				textCol(hUnit, kUnitID, w9), textCol("Model", "modelId", w12),
				numCol(b.tr("Fuel masuk (L)"), "inL", xlsx.FmtInt, w11), numCol(b.tr("Fuel balik ke tangki (L)"), "outL", xlsx.FmtInt, w11),
				numCol(b.tr("Terpakai (L)"), "usedL", xlsx.FmtInt, w12), numCol(b.tr("HM"), "engineH", xlsx.FmtDec1, 0),
				numCol(b.tr("Fuel rate (L/jam)"), "rateLph", xlsx.FmtDec1, w16), numCol(b.tr("Standar (L/jam)"), "standardLph", xlsx.FmtDec1, w15),
				numCol(b.tr("Fuel idle (L)"), "idleFuelL", xlsx.FmtDec1, w12),
			},
			Rows: units,
		},
		{
			Name: b.tr("Fuel ratio fleet"),
			Columns: []ReportColumnDTO{
				textCol(hFleet, kFleetID, w8), textCol(hMaterial, kMaterial, w12), numCol(b.tr(hProduction), kVolume, xlsx.FmtInt, w12),
				numCol("Fuel (L)", "liter", xlsx.FmtInt, w12), ratio, target,
			},
			Rows: fleets,
		},
		{
			Name: b.tr("Isi ulang"),
			Columns: []ReportColumnDTO{
				numCol(b.tr(hTime), kTs, xlsx.FmtDT, w18), textCol(hUnit, kUnitID, w9), numCol(b.tr("Isi (L)"), "liters", xlsx.FmtDec1, w10),
				numCol(b.tr("Terpakai flow meter (L)"), "consumedSincePrevL", xlsx.FmtDec1, w22),
				numCol(b.tr("Selisih (%)"), "deviationPct", xlsx.FmtDec1, w11), textCol(b.tr("Perlu dicek"), "flag", w11),
			},
			Rows: refuels,
		},
	}...), nil
}

// ---- overspeed ----

func (b reportBuilder) overspeed() ([]ReportSheetDTO, error) {
	d, err := b.s.Safety(b.ctx, b.p)
	if err != nil {
		return nil, err
	}
	severity := map[string]string{"minor": b.tr("Ringan"), "major": b.tr("Sedang"), "critical": b.tr("Berat")}
	events, err := rowsOf(d.Events, func(e ReportOverspeedDTO, r *row) {
		r.Set(kTs, e.StartedAt)
		if sev, ok := severity[e.Severity]; ok { // an unknown severity is `undefined`: no key
			r.Set("sev", sev)
		}
		r.Set("status", b.labelOf(overspeedStatusLabel, &e.Status))
	})
	if err != nil {
		return nil, err
	}
	operators, err := rowsOf(d.Operators, nil)
	if err != nil {
		return nil, err
	}
	return []ReportSheetDTO{
		{
			Name: b.tr("Kejadian overspeed"),
			Columns: []ReportColumnDTO{
				numCol(b.tr(hTime), kTs, xlsx.FmtDT, w18), textCol(hUnit, kUnitID, w9), textCol(hOperator, "operatorName", w22),
				textCol(b.tr("Lokasi"), "locationLabel", w34), numCol(b.tr("Kecepatan tertinggi"), "maxSpeedKmh", xlsx.FmtInt, w15),
				numCol(b.tr("Batas"), "speedLimitKmh", xlsx.FmtInt, 0), numCol(b.tr("Durasi (dtk)"), "durationS", xlsx.FmtInt, w12),
				textCol(b.tr("Tingkat"), "sev", w10), textCol("Status", "status", w12),
			},
			Rows: events,
		},
		{
			Name: b.tr("Skor operator"),
			Columns: []ReportColumnDTO{
				textCol(hOperator, "name", w22), textCol("Crew", "crew", 0), numCol(b.tr("Ringan"), "minor", xlsx.FmtInt, 0),
				numCol(b.tr("Sedang"), "major", xlsx.FmtInt, 0), numCol(b.tr("Berat"), "critical", xlsx.FmtInt, 0),
				numCol(b.tr("Jam kerja"), "workH", xlsx.FmtDec1, 0), numCol(b.tr("Skor safety"), "score", xlsx.FmtInt, w12),
			},
			Rows: operators,
		},
	}, nil
}

// ---- availability and time model ----

// availability is the "availability" and "timemodel" report: the same two sheets, and for availability the breakdown
// categories as a third.
func (b reportBuilder) availability(withCategories bool) ([]ReportSheetDTO, error) {
	d, err := b.s.BreakdownStats(b.ctx, b.p, b.view)
	if err != nil {
		return nil, err
	}
	o, err := b.s.Overview(b.ctx, b.p, b.view)
	if err != nil {
		return nil, err
	}
	perUnit, err := rowsOf(d.PerUnit, func(u ReportBreakdownUnitDTO, r *row) { r.Set(kCls, b.labelOf(classLabel, &u.Cls)) })
	if err != nil {
		return nil, err
	}
	sheets := []ReportSheetDTO{
		{
			Name: b.tr("PA per unit"),
			Columns: []ReportColumnDTO{
				textCol(hUnit, kUnitID, w9), textCol(b.tr(hClass), kCls, w12), numCol("PA", "pa", xlsx.FmtPct, 0),
				numCol("UA", "ua", xlsx.FmtPct, 0), numCol(b.tr(hEWH), "ewhH", xlsx.FmtDec1, w11), numCol(b.tr(hBreakdownH), "breakdownH", xlsx.FmtDec1, w15),
			},
			Rows: perUnit,
		},
		{
			Name: b.tr("Model waktu per kelas"),
			Columns: []ReportColumnDTO{
				textCol(b.tr(hClass), kCls, w14), numCol(b.tr("Operasi (jam)"), "op", xlsx.FmtDec1, w13),
				numCol(b.tr("Delay (jam)"), "de", xlsx.FmtDec1, w12), numCol(b.tr("Standby (jam)"), "sb", xlsx.FmtDec1, w13),
				numCol(b.tr(hBreakdownH), "bd", xlsx.FmtDec1, w15), numCol("PA", "pa", xlsx.FmtPct, 0),
				numCol("UA", "ua", xlsx.FmtPct, 0), numCol("EU", "eu", xlsx.FmtPct, 0),
				numCol(b.tr(hEWH), "ewh", xlsx.FmtDec1, w11),
			},
			Rows: b.timeByClassRows(o.TimeByClass),
		},
	}
	if !withCategories {
		return sheets, nil
	}
	cats, err := rowsOf(d.Categories, nil)
	if err != nil {
		return nil, err
	}
	return append(sheets, ReportSheetDTO{
		Name: b.tr("Kategori breakdown"),
		Columns: []ReportColumnDTO{
			textCol(b.tr("Kategori"), "name", w24), numCol(b.tr("Jumlah"), "count", xlsx.FmtInt, 0), numCol(b.tr("Total jam"), "hours", xlsx.FmtDec1, 0),
		},
		Rows: cats,
	}), nil
}

// timeByClassRows is the "Model waktu per kelas" rows: hours per status (breakdown includes maintenance) and the model fractions.
func (b reportBuilder) timeByClassRows(list []ReportClassTimeDTO) []row {
	rows := make([]row, len(list))
	for i, c := range list {
		sec := func(s mining.UnitStatus) float64 { return secondsOf(c.Seconds, string(s)) }
		var r row
		r.Set(kCls, b.labelOf(classLabel, &c.Cls))
		r.Set("op", num(hours(sec(mining.StatusOperating))))
		r.Set("de", num(hours(sec(mining.StatusDelay))))
		r.Set("sb", num(hours(sec(mining.StatusStandby))))
		r.Set("bd", num(hours(sec(mining.StatusBreakdown)+sec(mining.StatusMaintenance))))
		r.Set("pa", numOrNil(c.Model.PA))
		r.Set("ua", numOrNil(c.Model.UA))
		r.Set("eu", numOrNil(c.Model.EU))
		r.Set("ewh", num(hours(float64(c.Model.EWH))))
		rows[i] = r
	}
	return rows
}
