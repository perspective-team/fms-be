package worker

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// The refuel row keeps consumed liters to 0.1 and the deviation to 0.01 (Math.round(x * k) / k).
const (
	tenths     = 10
	hundredths = 100
)

// jsString is JS String(x) of a number (exponent form where JS uses it); the old driver sent numbers as this text.
func jsString(f float64) string {
	b, _ := jsjson.Num(f).MarshalJSON() //nolint:errcheck // never fails
	return string(b)
}

func jsStringPtr(f *float64) *string {
	if f == nil {
		return nil
	}
	return ptr(jsString(*f))
}

// onRefuel records a refuel and checks it against the flow meter (W:processor.ts:1122).
func (p *Processor) onRefuel(e realtime.OpsRefuelRecorded, ts int64) {
	u := p.units[e.UnitID]
	if u == nil {
		return
	}
	var consumed, dev *float64
	if u.TotalAtLastRefuel != nil && u.FuelTotal != nil {
		consumed = ptr(float64(*u.FuelTotal) - float64(*u.TotalAtLastRefuel))
	}
	u.TotalAtLastRefuel = u.FuelTotal
	if consumed != nil {
		dev = mining.RefuelDeviationPct(e.Liters, *consumed)
	}
	threshold := p.sc.Cfg.Rules.Fuel.RefuelReconciliationPct
	unitID := u.ID
	row := refuelRow{
		UnitID: unitID, Ts: time.UnixMilli(ts), Liters: jsString(e.Liters), Source: e.Source, Hm: jsStringPtr(e.HM),
		Fuelman: e.Fuelman, Lon: e.Lon, Lat: e.Lat,
	}
	if consumed != nil {
		row.Consumed = ptr(jsString(jsmath.Round(*consumed*tenths) / tenths))
	}
	if dev != nil {
		row.Deviation = ptr(jsString(jsmath.Round(*dev*hundredths) / hundredths))
	}
	p.w.Enqueue("refuel", func(ctx context.Context, db dbwriter.DB) error {
		id, ok, err := insertRefuel(ctx, db, row)
		if err != nil || !ok {
			return err // !ok: replayed batch, the refuel and its alert already exist (#5)
		}
		if dev == nil || !(math.Abs(*dev) > threshold) {
			return nil
		}
		used := 0.0
		if consumed != nil {
			used = *consumed
		}
		a, err := alert.Insert(ctx, db, alert.New{
			Type: "fuel_anomaly", Severity: sevWarning, UnitID: &unitID, RefTable: ptr("refuel_event"), RefID: &id,
			Title: "Selisih fuel " + unitID + ": " + strings.Replace(jsmath.ToFixed(*dev, 1), ".", ",", 1) + "%",
			Message: ptr("Isi ulang " + jsString(e.Liters) + " L, terbakar menurut flow meter " + jsString(jsmath.Round(used)) +
				" L sejak isi sebelumnya."),
			LocationLabel: ptr("Fuel Station"), Lon: e.Lon, Lat: e.Lat,
			TargetRoles: []string{roleDispatcher, roleMaintenance, "manager"}, CreatedAt: time.UnixMilli(ts),
			Payload: marshalPayload(struct {
				Liters       jsjson.Num  `json:"liters"`
				Consumed     *jsjson.Num `json:"consumed"`
				DeviationPct jsjson.Num  `json:"deviationPct"`
			}{jsjson.Num(e.Liters), (*jsjson.Num)(consumed), jsjson.Num(*dev)}),
		})
		if err != nil {
			return err
		}
		p.publishAfterCommit(ctx, realtime.Event{Type: evAlert, Data: a}, unitID)
		return nil
	})
}
