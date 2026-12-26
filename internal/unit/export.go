package unit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// Column widths of the old export (units-export.ts).
const (
	colUnit     = 10
	colModel    = 22
	colStatus   = 13
	colReason   = 28
	colOperator = 24
	colFleet    = 10
	colRit      = 8
	colVolume   = 12
	colMatUnit  = 9
	colHM       = 11
	colFuel     = 14
)

// statusLabel is STATUS_LABEL of A:lib/status.ts: the Indonesian text, translated by the request language.
var statusLabel = map[string]string{
	"operating": "Operasi", "delay": "Delay", "standby": "Standby", "breakdown": "Breakdown", "maintenance": "Maintenance", "offline": "Offline",
}

// exportColumns are the columns of the unit table; Produksi and Fuel are gone without their key.
func exportColumns(ctx context.Context, can Access) []xlsx.Column {
	tr := func(id string) string { return i18n.Tr(ctx, id) }
	cols := []xlsx.Column{
		{Header: tr("Unit"), Key: "unit", Width: colUnit},
		{Header: tr("Model"), Key: "model", Width: colModel},
		{Header: tr("Status"), Key: "status", Width: colStatus},
		{Header: tr("Alasan"), Key: "reason", Width: colReason},
		{Header: tr("Operator"), Key: "operator", Width: colOperator},
		{Header: tr("Fleet"), Key: "fleet", Width: colFleet},
		{Header: tr("Rit"), Key: "rit", NumFmt: xlsx.FmtInt, Width: colRit},
	}
	if can.Production {
		cols = append(cols,
			xlsx.Column{Header: tr("Produksi"), Key: "volume", NumFmt: xlsx.FmtInt, Width: colVolume},
			xlsx.Column{Header: tr("Satuan"), Key: "materialUnit", Width: colMatUnit})
	}
	cols = append(cols, xlsx.Column{Header: tr("HM"), Key: "hm", NumFmt: xlsx.FmtDec1, Width: colHM})
	if can.Fuel {
		cols = append(cols, xlsx.Column{Header: tr("Fuel shift (L)"), Key: "fuelUsedL", NumFmt: xlsx.FmtInt, Width: colFuel})
	}
	return cols
}

// liveUnit is the part of a unit of the live snapshot (S:live.ts UnitLive) the export reads.
type liveUnit struct {
	ID         string   `json:"id"`
	St         string   `json:"st"`
	Rs         *string  `json:"rs"`
	OperatorID *string  `json:"operatorId"`
	LoggedIn   bool     `json:"loggedIn"`
	Rit        *float64 `json:"rit"`
	Hm         *float64 `json:"hm"`
}

// liveUnits is the units of `live:snapshot` (the old initialSnapshot().units): empty when the key is not there.
func liveUnits(ctx context.Context, rdb redis.Cmdable) ([]liveUnit, error) {
	raw, err := rdb.Get(ctx, realtime.KeyLiveSnapshot).Result()
	if errors.Is(err, redis.Nil) || (err == nil && raw == "") {
		return []liveUnit{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("unit: live snapshot: %w", err)
	}
	var units []liveUnit
	if err := json.Unmarshal([]byte(raw), &units); err != nil {
		return nil, fmt.Errorf("unit: live snapshot is not valid JSON: %w", err)
	}
	return units, nil
}

// reasonText is reasonText of A:lib/status.ts: "S06 Menunggu perintah", only the code when the name is not known.
func reasonText(code *string, name string, known bool) any {
	switch {
	case code == nil || *code == "":
		return nil
	case known && name != "":
		return *code + " " + name
	}
	return *code
}

// Export is exportUnits: the Excel of the unit table for the running shift (master, live snapshot and shift summary). It
// returns the file and its name.
func (s *Service) Export(ctx context.Context, ids []string, now time.Time, can Access) (file []byte, filename string, err error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return nil, "", err
	}
	rng, err := ResolveRange(ctx, report.PeriodQuery{Period: report.PresetShift}, now, cal)
	if err != nil {
		return nil, "", err
	}
	sh := cal.At(now)
	master, err := s.repo.List(ctx)
	if err != nil {
		return nil, "", err
	}
	live, err := liveUnits(ctx, s.rdb)
	if err != nil {
		return nil, "", err
	}
	summary, err := s.Summary(ctx, rng.From, rng.To, can)
	if err != nil {
		return nil, "", err
	}
	codes, err := s.masters.DelayCodes(ctx)
	if err != nil {
		return nil, "", err
	}
	ops, err := s.masters.Operators(ctx)
	if err != nil {
		return nil, "", err
	}
	reasonName := make(map[string]string, len(codes))
	for _, c := range codes {
		reasonName[c.Code] = i18n.TrData(ctx, c.Name)
	}
	operatorName := make(map[string]string, len(ops))
	for _, o := range ops {
		operatorName[o.ID] = o.Name
	}
	profile := sitestate.From(ctx).Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return nil, "", err
	}
	rows := exportRows(ctx, ids, newExportSources(master, live, summary, operatorName, reasonName, can))
	file, err = xlsx.Build(ctx, i18n.Tr(ctx, "Daftar unit"), rng.Label, cfg.Site.Name,
		[]xlsx.Sheet{{Name: i18n.Tr(ctx, "Unit"), Columns: exportColumns(ctx, can), Rows: rows}})
	if err != nil {
		return nil, "", err
	}
	return file, fmt.Sprintf("unit-%s-%s.xlsx", sh.ShiftDate, sh.Code), nil
}
