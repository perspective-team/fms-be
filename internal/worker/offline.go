package worker

import (
	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/mining"
)

// offlineStepMs: the offline interval starts one second after the last sample.
const offlineStepMs = 1000

// CheckOffline marks units without data for longer than the timeout as offline (W:processor.ts:1162). simNowMs is
// the site clock (sim clock, else wall clock) the caller read.
func (p *Processor) CheckOffline(simNowMs int64) {
	timeoutS := p.sc.Cfg.Rules.Offline.TimeoutS
	timeout := float64(timeoutS * msPerS) // float64(): no fused multiply-add with the sums below (arm64)
	p.eachUnit(func(u *LiveUnit) {
		if u.Offline || u.LastTs == 0 || float64(simNowMs-u.LastTs) <= timeout {
			return
		}
		u.Offline = true
		p.transition(u, u.LastTs+offlineStepMs, mining.StatusOffline, nil, u.Activity, sourceAuto)
		lon, lat := float64(u.Lon), float64(u.Lat)
		p.alert(alert.New{
			Type: "offline", Severity: sevWarning, UnitID: ptr(u.ID), Title: "Sinyal " + u.ID + " hilang",
			Message: ptr("Tidak ada data lebih dari " + jsNumber(timeoutS) + " detik. Data yang tertahan di perangkat " +
				"akan masuk otomatis saat sinyal pulih."),
			LocationLabel: ptr(p.sc.Locator.Describe(lon, lat).Label), Lon: &lon, Lat: &lat,
			TargetRoles: []string{roleDispatcher}, CreatedAt: jsDate(float64(u.LastTs) + timeout),
		}, false)
	})
}
