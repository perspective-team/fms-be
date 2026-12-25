package tablet

import "testing"

// OPERATOR_ID_RE of S:domain-enums.ts: the letter of the site may be any capital (W for wbn, M for mbma).
func TestOperatorIDPattern(t *testing.T) {
	for id, want := range map[string]bool{
		"OPR-1001": true, "OPR-W0001": true, "OPR-M0382": true, "STF-01": true,
		"OPR-m0382": false, "OPR-MM382": false, "OPR-M382": false, "STF-M01": false, "OPR-10011": false,
	} {
		if got := operatorIDRe.MatchString(id); got != want {
			t.Errorf("%s: %v, want %v", id, got, want)
		}
	}
}
