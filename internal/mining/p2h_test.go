package mining

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestP2HVectors(t *testing.T) {
	testvec.Run(t, "p2h", map[string]testvec.Handler{
		"p2hAction":     vecP2HAction,
		"p2hFindings":   vecP2HFindings,
		"p2hAnswerGaps": vecP2HAnswerGaps,
	})
}

func vecP2HAction(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Codes P2HDangerCodes
		Code  string
	}
	testvec.Decode(t, in, &i)
	match(t, out, i.Codes.P2HAction(i.Code))
}

func vecP2HFindings(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Items   []P2HItem
		Answers map[string]bool
		Codes   P2HDangerCodes
	}
	testvec.Decode(t, in, &i)
	stop, warn := P2HFindings(i.Items, i.Answers, i.Codes)
	match(t, out, map[string]any{"stop": stop, "warn": warn})
}

func vecP2HAnswerGaps(t *testing.T, in, out json.RawMessage) {
	var i struct {
		ItemKeys []string
		Answers  map[string]bool
	}
	testvec.Decode(t, in, &i)
	var want struct{ Missing, Unknown []string }
	testvec.Decode(t, out, &want)
	missing, unknown := P2HAnswerGaps(i.ItemKeys, i.Answers)
	// missing keeps template order. unknown is compared as a set: JS orders integer-like keys first, a Go
	// map has no order, and the old caller only reads its length.
	if !slices.Equal(missing, want.Missing) {
		t.Errorf("missing: got %v want %v", missing, want.Missing)
	}
	slices.Sort(unknown)
	slices.Sort(want.Unknown)
	if !slices.Equal(unknown, want.Unknown) {
		t.Errorf("unknown: got %v want %v", unknown, want.Unknown)
	}
}
