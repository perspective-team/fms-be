package mining

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestUrgentVectors(t *testing.T) {
	testvec.Run(t, "urgent", map[string]testvec.Handler{
		"parseUrgentTarget": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ V json.RawMessage }
			testvec.Decode(t, in, &i)
			match(t, out, ParseUrgentTarget(i.V))
		},
		"urgentTargetMet": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				T    UrgentTarget
				Done UrgentProgress
			}
			testvec.Decode(t, in, &i)
			match(t, out, UrgentTargetMet(i.T, i.Done))
		},
	})
}
