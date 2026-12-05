package mining

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestFitCheckVectors(t *testing.T) {
	testvec.Run(t, "fit-check", map[string]testvec.Handler{
		"constants":     vecFitConstants,
		"fitRisks":      vecFitRisks,
		"fitAlertTitle": vecFitAlertTitle,
	})
}

func vecFitConstants(t *testing.T, in, out json.RawMessage) {
	testvec.Decode(t, in, &struct{}{})
	qs := make([]map[string]any, len(FitQuestions))
	for k, q := range FitQuestions {
		qs[k] = map[string]any{"key": q.Key, "riskyWhen": q.RiskyWhen, "risk": q.Risk}
	}
	match(t, out, map[string]any{"FIT_QUESTIONS": qs})
}

func vecFitRisks(t *testing.T, in, out json.RawMessage) {
	var i struct{ Answers map[string]bool }
	testvec.Decode(t, in, &i)
	match(t, out, FitRisks(i.Answers))
}

func vecFitAlertTitle(t *testing.T, in, out json.RawMessage) {
	var i struct {
		UnitID string `json:"unitId"`
		Risks  []string
	}
	testvec.Decode(t, in, &i)
	match(t, out, FitAlertTitle(i.UnitID, i.Risks))
}
