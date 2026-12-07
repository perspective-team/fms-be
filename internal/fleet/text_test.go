package fleet

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/testvec"
)

// TestFleetTextVectors runs fleetIssueText of the old app (A:lib/fleet-setting.ts, tools/vectors/cases/fleet-text.ts):
// the message of every issue code in both languages, with and without the loader name, a reference and unit lists.
func TestFleetTextVectors(t *testing.T) {
	testvec.Run(t, "fleet-text", map[string]testvec.Handler{
		"fleetIssueText": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Locale string
				Issue  mining.FleetIssue
				Loader *string
			}
			var want string
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			ctx := i18n.WithLocale(t.Context(), i18n.ParseLocale(i.Locale))
			if got := FleetIssueText(ctx, i.Issue, i.Loader); got != want {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		},
	})
}
