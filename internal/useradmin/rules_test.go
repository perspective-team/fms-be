package useradmin

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestDenialVectors(t *testing.T) {
	kinds := map[string]actionKind{
		"create": actCreate, "grant": actGrant, "status": actStatus, "reset": actReset, "global_role": actGlobalRole,
	}
	seen := map[string]bool{}
	testvec.Run(t, "user-admin", map[string]testvec.Handler{"userDenial": func(t *testing.T, in, out json.RawMessage) {
		var c struct {
			Actor  actor
			Target *account
			Action struct {
				Kind       string
				SiteIDs    []string
				SiteID     string
				IsActive   *bool
				GlobalRole *string
				Value      *string
			}
		}
		var want *string
		if err := json.Unmarshal(in, &c); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out, &want); err != nil {
			t.Fatal(err)
		}
		act := action{
			kind: kinds[c.Action.Kind], siteIDs: c.Action.SiteIDs, siteID: c.Action.SiteID, isActive: c.Action.IsActive,
			globalRole: c.Action.GlobalRole,
		}
		if act.kind == actGlobalRole {
			act.globalRole = c.Action.Value
		}
		got, exp := denial(c.Actor, c.Target, act), ""
		if want != nil {
			exp = *want
		}
		seen[exp] = true
		if got != exp {
			t.Errorf("got %q, want %q", got, exp)
		}
	}})
	for code := range denialText {
		if !seen[code] {
			t.Errorf("no case ends in %s", code)
		}
	}
}
