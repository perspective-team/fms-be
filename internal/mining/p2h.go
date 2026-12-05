package mining

// P2HAction is what a danger code of a P2H template asks for (D:p2h.ts). The meaning of a code differs per
// form, so the action is always read from the template's danger codes, never from the letter.
type P2HAction string

// P2H actions.
const (
	P2HStop      P2HAction = "stop"
	P2HFix24h    P2HAction = "fix_24h"
	P2HFixShift  P2HAction = "fix_shift"
	P2HFixWeekly P2HAction = "fix_weekly"
)

// P2HDangerCode is one entry of a template's danger codes. The json tags only decode the test vectors.
type P2HDangerCode struct {
	Action P2HAction `json:"action"`
	Label  string    `json:"label"`
}

// P2HDangerCodes maps a code to its entry.
type P2HDangerCodes map[string]P2HDangerCode

// P2HItem is the part of a template item that the decision needs.
type P2HItem struct {
	Key        string `json:"key"`
	DangerCode string `json:"dangerCode"`
}

// P2HAction returns the action of one danger code. A code missing in the template counts as stop: holding
// the unit is the safer choice.
func (c P2HDangerCodes) P2HAction(code string) P2HAction {
	if e, ok := c[code]; ok && e.Action != "" {
		return e.Action
	}
	return P2HStop
}

// P2HFindings splits the items answered X (false) in two: stop (the unit must not run: P2H fails, automatic
// breakdown) and warn (the unit may run, fix by the deadline of its code). An item without an answer is not
// a finding. Both slices are never nil; order follows items.
func P2HFindings(items []P2HItem, answers map[string]bool, codes P2HDangerCodes) (stop, warn []string) {
	stop, warn = []string{}, []string{}
	for _, it := range items {
		if v, ok := answers[it.Key]; !ok || v {
			continue
		}
		if codes.P2HAction(it.DangerCode) == P2HStop {
			stop = append(stop, it.Key)
		} else {
			warn = append(warn, it.Key)
		}
	}
	return stop, warn
}

// P2HAnswerGaps compares the answers with the template: the item keys that have no answer (template order,
// repeated keys repeat) and the answered keys the template does not have. Both are empty when valid and
// never nil. Unlike the old code, unknown has no defined order (a Go map has none); callers use only its
// length, like the old tablet service.
func P2HAnswerGaps(itemKeys []string, answers map[string]bool) (missing, unknown []string) {
	missing, unknown = []string{}, []string{}
	known := make(map[string]bool, len(itemKeys))
	for _, k := range itemKeys {
		known[k] = true
		if _, ok := answers[k]; !ok {
			missing = append(missing, k)
		}
	}
	for k := range answers {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	return missing, unknown
}
