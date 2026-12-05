package mining

import "strings"

// FitQuestion is one question of the fit-to-work form shown on the tablet after P2H passes (A:lib/fit-check.ts
// FIT_QUESTIONS). RiskyWhen is the risky answer, Risk the part of the alert title. The question text is tablet
// UI and not needed here.
type FitQuestion struct {
	Key       string
	RiskyWhen bool
	Risk      string
}

// FitQuestions are the form questions in form order. Read only.
var FitQuestions = []FitQuestion{
	{Key: "slept6h", RiskyWhen: false, Risk: "tidur kurang dari 6 jam"},
	{Key: "medication", RiskyWhen: true, Risk: "sedang minum obat"},
	{Key: "problem", RiskyWhen: true, Risk: "sedang ada masalah"},
	{Key: "ready", RiskyWhen: false, Risk: "belum siap bekerja"},
}

// FitRisks lists the keys answered with the risky answer, in form order; empty (never nil) means fit.
// A key without an answer is not risky.
func FitRisks(answers map[string]bool) []string {
	out := []string{}
	for _, q := range FitQuestions {
		if v, ok := answers[q.Key]; ok && v == q.RiskyWhen {
			out = append(out, q.Key)
		}
	}
	return out
}

// FitAlertTitle is the alert title, e.g. "DT-103: operator belum fit (tidur kurang dari 6 jam, sedang minum obat)".
// The old code does not translate by locale: the title is stored in Indonesian (alert data) and translated on
// display. An unknown risk key is used as it is.
func FitAlertTitle(unitID string, risks []string) string {
	parts := make([]string, len(risks))
	for i, k := range risks {
		parts[i] = k
		for _, q := range FitQuestions {
			if q.Key == k {
				parts[i] = q.Risk
				break
			}
		}
	}
	return unitID + ": operator belum fit (" + strings.Join(parts, ", ") + ")"
}
