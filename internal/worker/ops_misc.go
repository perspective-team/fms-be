package worker

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// onFleetAssigned moves a unit to another fleet (W:processor.ts:833).
func (p *Processor) onFleetAssigned(e realtime.OpsFleetAssigned) {
	if info, ok := p.sc.Units.Get(e.UnitID); ok {
		// a new assignment: the truck's own dump area goes back to the fleet's
		info.FleetID, info.DumpGeofenceID = e.FleetID, nil
		p.sc.Units.Set(e.UnitID, info)
	}
}

// onOrderAcked tells the dispatcher an order was acknowledged (W:processor.ts:840).
func (p *Processor) onOrderAcked(e realtime.OpsOrderAcked, ts int64) {
	if p.dispatch == nil {
		return
	}
	var op *string
	if u := p.units[e.UnitID]; u != nil {
		op = u.SessionOperatorID.Val
	}
	p.dispatch.OnOrderAcked(e.OrderID, e.UnitID, ts, op)
}

// onWeather closes the open weather interval and opens the new one (W:processor.ts:878).
func (p *Processor) onWeather(e realtime.OpsWeatherChanged, ts int64) {
	p.w.Enqueue("weather", func(ctx context.Context, db dbwriter.DB) error {
		return changeWeather(ctx, db, time.UnixMilli(ts), e.Condition)
	})
}
