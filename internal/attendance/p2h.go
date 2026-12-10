package attendance

// RawP2h is the stored P2H of a session (old StoredP2h of A:lib/p2h.ts): only the parts the control room reads.
// Findings is the snapshot of the template label, danger code and action of every X item (since Phase 7).
type RawP2h struct {
	Failed   []string              `json:"failed"`
	Warnings []string              `json:"warnings"`
	Reasons  map[string]*string    `json:"reasons"`
	Findings map[string]P2HFinding `json:"findings"`
}

// P2HFinding is one entry of RawP2h.Findings. A nil field is a JS undefined (or null): the view then falls back.
type P2HFinding struct {
	Label  *string `json:"label"`
	Code   *string `json:"code"`
	Action *string `json:"action"`
}

// P2H states of a session row.
const (
	P2HPass = "pass"
	P2HFail = "fail"
	P2HNone = "none"
)

// P2HState is p2hState: none without a P2H, fail when a stop item failed, else pass.
func P2HState(p *RawP2h) string {
	switch {
	case p == nil:
		return P2HNone
	case len(p.Failed) > 0:
		return P2HFail
	}
	return P2HPass
}

// P2HFindingView is one X item to show (old P2hFindingView): the label, the danger code (nil in old sessions), its action
// and the reason the operator gave.
type P2HFindingView struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	Code   *string `json:"code"`
	Action *string `json:"action"`
	Reason *string `json:"reason"`
}

// P2H item lists of a finding view.
const (
	P2HFailed   = "failed"
	P2HWarnings = "warnings"
)

// P2HFindingViews is p2hFindingViews: the stop items (P2HFailed) or the may-go items (P2HWarnings) of the session with
// the template label, else the label of the old fixed checklist, else the key. Never nil (an empty list is []).
func P2HFindingViews(p *RawP2h, which string) []P2HFindingView {
	var keys []string
	if p != nil {
		keys = p.Failed
		if which == P2HWarnings {
			keys = p.Warnings
		}
	}
	out := make([]P2HFindingView, len(keys))
	for i, key := range keys {
		v := P2HFindingView{Key: key, Label: key}
		if label, ok := legacyLabels[key]; ok {
			v.Label = label
		}
		if f, ok := p.Findings[key]; ok {
			if f.Label != nil {
				v.Label = *f.Label
			}
			v.Code, v.Action = f.Code, f.Action
		}
		v.Reason = p.Reasons[key]
		out[i] = v
	}
	return out
}

// LegacyP2HLabel is legacyP2hLabel: the label of the old fixed checklist, false for an unknown key.
func LegacyP2HLabel(key string) (string, bool) {
	l, ok := legacyLabels[key]
	return l, ok
}

// legacyLabels is the old fixed P2H checklist (dump truck, Site Bukit Arang): the fallback label of sessions saved
// without a template snapshot (P2H_SECTIONS of A:lib/p2h.ts).
var legacyLabels = map[string]string{
	"a01": "Level oli engine",
	"a02": "Level air radiator",
	"a03": "Level minyak kopling",
	"a04": "Level oli hidrolik",
	"a05": "Drain compressor tank (tangki udara)",
	"a06": "Drain water separator",
	"a07": "Level oli power steering",
	"a08": "Kebersihan alat",
	"a09": "Tidak ada keluhan dari operasi sebelumnya",
	"a10": "Kondisi radiator dan baut mounting kabin",
	"a11": "Kondisi kabin (kaca spion, kaca depan, wiper, tangga, bumper)",
	"a12": "Kondisi lampu kerja depan dan belakang",
	"a13": "Shock absorber, tie rod, king pin, dan baut lainnya",
	"a14": "Kondisi cylinder dump, baut bracket cylinder dump, dan hose hydraulic",
	"a15": "Baut mounting transmisi, mounting engine, propeller shaft, dan differential",
	"a16": "Kondisi ban dan baut roda",
	"a17": "Kondisi trunnion, cover bearing hub, dan final drive",
	"a18": "Kondisi dump, pin dump, tail gate, dan rantai lock tail gate",
	"a19": "Kondisi spring depan dan belakang, center pin, U-bolt, bracket spring, dan baut",
	"a20": "Kondisi fuel tank dan clamp pengikat",
	"a21": "Kondisi air cleaner dan pre-cleaner",
	"a22": "Tidak ada kebocoran oli, fuel, dan air radiator",
	"a23": "Chamber brake, hose angin, dan tidak ada kebocoran angin",
	"a24": "Center pin dan baut bracket",
	"b01": "Fungsi indikator dan kondisi monitor panel",
	"b02": "Fungsi brake, parking brake, dan auxiliary brake",
	"b03": "Fungsi steering",
	"b04": "Fungsi seat belt",
	"b05": "Fungsi lampu kerja depan dan belakang",
	"b06": "Fungsi mirror (spion)",
	"b07": "Fungsi wiper dan washer",
	"b08": "Fungsi klakson",
	"b09": "Fungsi hydraulic dump",
	"b10": "Fungsi transmisi",
	"b11": "Fungsi AC",
	"b12": "Kebersihan ruang kabin",
	"b13": "Tidak ada keluhan saat pengetesan unit",
	"b14": "Tidak ada kebocoran oli, air radiator, dan fuel saat mesin hidup",
	"b15": "Tidak ada kebocoran angin saat mesin hidup",
}
