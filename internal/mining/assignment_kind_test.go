package mining

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestAssignmentVectors(t *testing.T) {
	testvec.Run(t, "assignment", map[string]testvec.Handler{
		"constants":              vecAssignConstants,
		"supportTaskLabel":       vecSupportTaskLabel,
		"assignmentKind":         vecAssignmentKind,
		"statusOnAck":            vecStatusOnAck,
		"assignmentAcknowledged": vecAssignmentAcknowledged,
		"assignBlocked":          vecAssignBlocked,
		"isDeferredOrder":        vecKindBool(IsDeferredOrder),
		"isDumpAssign":           vecKindBool(IsDumpAssign),
		"deferredTrigger":        vecDeferredTrigger,
	})
}

func vecAssignConstants(t *testing.T, in, out json.RawMessage) {
	testvec.Decode(t, in, &struct{}{})
	match(t, out, map[string]any{
		"ASSIGNMENT_KINDS":  []AssignKind{KindFleet, KindLoader, KindSupport, KindNone},
		"ORDER_KINDS":       OrderKinds,
		"UNIT_ASSIGN_KINDS": UnitAssignKinds,
	})
}

// nullable is "" as JSON null (the old helpers return null where Go returns "").
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func vecAssignBlocked(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Kind   string
		Loaded bool
	}
	testvec.Decode(t, in, &i)
	match(t, out, nullable(AssignBlocked(i.Kind, i.Loaded)))
}

func vecKindBool(f func(string) bool) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct{ Kind string }
		testvec.Decode(t, in, &i)
		match(t, out, f(i.Kind))
	}
}

func vecDeferredTrigger(t *testing.T, in, out json.RawMessage) {
	var i struct{ Kind string }
	testvec.Decode(t, in, &i)
	match(t, out, nullable(DeferredTrigger(i.Kind)))
}

func vecSupportTaskLabel(t *testing.T, in, out json.RawMessage) {
	var i struct{ Role *string }
	testvec.Decode(t, in, &i)
	role := ""
	if i.Role != nil {
		role = *i.Role
	}
	label, ok := SupportTaskLabel(role)
	if !ok {
		match(t, out, nil)
		return
	}
	match(t, out, label)
}

func vecAssignmentKind(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Cls               *string
		Role              *string
		TruckFleetID      *string `json:"truckFleetId"`
		LoaderFleetActive *bool
	}
	testvec.Decode(t, in, &i)
	str := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	p := AssignParams{Cls: str(i.Cls), Role: str(i.Role), TruckFleetID: str(i.TruckFleetID)}
	p.LoaderFleetActive = i.LoaderFleetActive != nil && *i.LoaderFleetActive
	match(t, out, AssignmentKind(p))
}

func vecStatusOnAck(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Kind       string
		FleetID    *string `json:"fleetId"`
		ReasonCode *string
	}
	testvec.Decode(t, in, &i)
	fleet := ""
	if i.FleetID != nil {
		fleet = *i.FleetID
	}
	got, ok := StatusOnAck(i.Kind, fleet, i.ReasonCode)
	if !ok {
		match(t, out, nil)
		return
	}
	match(t, out, map[string]any{"status": got.Status, "reasonCode": got.ReasonCode})
}

func vecAssignmentAcknowledged(t *testing.T, in, out json.RawMessage) {
	var i struct {
		AcknowledgedAt *string
		LoginAt        string
	}
	testvec.Decode(t, in, &i)
	login, err := time.Parse(time.RFC3339Nano, i.LoginAt)
	if err != nil {
		t.Fatalf("loginAt %q: %v", i.LoginAt, err)
	}
	var ack *time.Time
	if i.AcknowledgedAt != nil {
		v, err := time.Parse(time.RFC3339Nano, *i.AcknowledgedAt)
		if err != nil {
			t.Fatalf("acknowledgedAt %q: %v", *i.AcknowledgedAt, err)
		}
		ack = &v
	}
	match(t, out, AssignmentAcknowledged(ack, login))
}
