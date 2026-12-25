package master

import (
	"errors"
	"testing"

	"github.com/perspective-team/fms-be/internal/siteconfig"
)

// The built-in sets of masterFiles (M:master/master.service.ts:31) for the bka profile: unit ids of units.json, operator
// and staff ids of operators.json, delay codes, and the codes of every quick message kind.
func TestBuiltInSets(t *testing.T) {
	bka, err := BuiltIn("bka")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		set  Set
		has  string
	}{
		{"unit", bka.Unit, "DT-101"},
		{"operator", bka.Operator, "OPR-1001"},
		{"staff is an operator too", bka.Operator, "STF-01"},
		{"delay", bka.Delay, "S01"},
		{"quick", bka.Quick, "Q01"},
	} {
		if !c.set.Has(c.has) {
			t.Errorf("%s: %q not in the set", c.name, c.has)
		}
		if c.set.Has("NOPE-1") {
			t.Errorf("%s: NOPE-1 is in the set", c.name)
		}
	}
	// a quick message code is not a delay code and the other way round
	if bka.Quick.Has("S01") || bka.Delay.Has("Q01") {
		t.Error("quick and delay sets are mixed")
	}
}

// The wbn profile has its own units, operators and quick messages, but no delay-codes.json: profilePath falls back to
// the bka file (S:config.ts:67).
func TestBuiltInSetsWbn(t *testing.T) {
	bka, err := BuiltIn("bka")
	if err != nil {
		t.Fatal(err)
	}
	wbn, err := BuiltIn("wbn")
	if err != nil {
		t.Fatal(err)
	}
	if !wbn.Operator.Has("OPR-W0001") || wbn.Operator.Has("OPR-1001") {
		t.Error("wbn operators are not the wbn file")
	}
	if !wbn.Unit.Has("ADT 16") || wbn.Unit.Has("DT-101") {
		t.Error("wbn units are not the wbn file")
	}
	if len(wbn.Delay) == 0 || len(wbn.Delay) != len(bka.Delay) || !wbn.Delay.Has("S01") {
		t.Errorf("wbn delay codes (%d) are not the bka file (%d)", len(wbn.Delay), len(bka.Delay))
	}
	if len(wbn.Quick) == 0 {
		t.Error("wbn quick message codes are empty")
	}
}

// The mbma profile has its own units and operators; delay codes and quick messages are the bka files.
func TestBuiltInSetsMbma(t *testing.T) {
	m, err := BuiltIn("mbma")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Operator.Has("OPR-M0001") || m.Operator.Has("OPR-1001") || len(m.Unit) != 191 || m.Unit.Has("DT-101") {
		t.Errorf("%d operators, %d units", len(m.Operator), len(m.Unit))
	}
	if !m.Delay.Has("S01") || !m.Quick.Has("Q01") {
		t.Error("no bka fallback")
	}
}

func TestBuiltInUnknownProfile(t *testing.T) {
	if _, err := BuiltIn("xyz"); !errors.Is(err, siteconfig.ErrUnknownProfile) {
		t.Errorf("err = %v, want ErrUnknownProfile", err)
	}
}
