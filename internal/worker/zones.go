package worker

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/interp"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// ZoneEvent is the `zone` UI event data (W:processor.ts:606 literal order).
type ZoneEvent struct {
	UnitID     string      `json:"unitId"`
	GeofenceID string      `json:"geofenceId"`
	Kind       string      `json:"kind"`
	TS         jsjson.Time `json:"ts"`
}

// handleZones writes the zone visits and publishes enter/exit (W:processor.ts:592). Destination boxes are written
// but not published (the tablet and the feed would flood every lap).
func (p *Processor) handleZones(u *LiveUnit, r *interp.Interpretation) {
	unitID := u.ID
	for _, ex := range r.Exited {
		g, enteredAt, exitedAt, maxSpeed := ex.Geofence, ex.EnteredAt, ex.ExitedAt, ex.MaxSpeedKmh
		p.w.Enqueue("geofence-event", func(ctx context.Context, db dbwriter.DB) error {
			return insertGeofenceEvent(ctx, db, unitID, g.ID, enteredAt, exitedAt,
				int32(jsmath.Round(float64(exitedAt-enteredAt)/msPerS)), maxSpeed)
		})
		if g.Type != geo.GeofenceSpeedZone && g.Type != geo.GeofenceDestination {
			p.Publish(realtime.Event{Type: "zone", Data: ZoneEvent{unitID, g.ID, "exit", jsjson.TimeMs(r.TS)}}, unitID)
		}
	}
	for _, g := range r.Entered {
		if facility, ok := g.Props["facility"].(string); ok && g.Type == geo.GeofenceFacility && facility != "" &&
			p.dispatch != nil {
			p.dispatch.OnFacility(unitID, facility, r.TS)
		}
		if g.Type != geo.GeofenceSpeedZone && g.Type != geo.GeofenceCheckpoint && g.Type != geo.GeofenceDestination {
			p.Publish(realtime.Event{Type: "zone", Data: ZoneEvent{unitID, g.ID, "enter", jsjson.TimeMs(r.TS)}}, unitID)
		}
		if g.Type == geo.GeofenceRestricted {
			ll := p.sc.Proj.ToLonLat(r.XY.X, r.XY.Y)
			p.alert(alert.New{
				Type: "geofence_violation", Severity: sevCritical, UnitID: ptr(unitID), RefTable: ptr("geofence"),
				Title:         unitID + " masuk " + g.Name,
				Message:       ptr("Unit masuk area terlarang. Hubungi operator dan arahkan keluar dari area."),
				LocationLabel: ptr(g.Name), Lon: ptr(ll[0]), Lat: ptr(ll[1]),
				TargetRoles: p.sc.Cfg.Rules.GeofenceRestrictedAlertRoles, CreatedAt: time.UnixMilli(r.TS),
				Payload: marshalPayload(struct {
					GeofenceID string `json:"geofenceId"`
				}{g.ID}),
			}, false)
		}
	}
}
