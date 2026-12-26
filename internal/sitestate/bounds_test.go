package sitestate

import "testing"

// The box is the map of the active profile plus 0.01 degree, both edges included.
func TestSiteBounds(t *testing.T) {
	bka, mbma := t.Context(), WithState(t.Context(), State{Profile: "mbma"})
	if !LonInSite(bka, 116.81) || LonInSite(bka, 116.8099) || !LonInSite(bka, 116.8874) || LonInSite(bka, 116.8876) {
		t.Error("bka lon")
	}
	if !LatInSite(bka, -0.65) || LatInSite(bka, -0.6501) || !LatInSite(bka, -0.5873) || LatInSite(bka, -0.5872) {
		t.Error("bka lat")
	}
	if !LonInSite(mbma, 122) || !LatInSite(mbma, -2.9) || LonInSite(mbma, 116.85) || LatInSite(mbma, -0.62) {
		t.Error("mbma")
	}
	if OutsideMap(bka, [4]float64{116.0, -0.63, 116.83, -0.6}) || !OutsideMap(mbma, [4]float64{116.0, -0.63, 116.83, -0.6}) {
		t.Error("OutsideMap")
	}
}
