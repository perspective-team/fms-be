package sitestate

import (
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/shift"
)

func TestDisplayLocation(t *testing.T) {
	jayapura, err := time.LoadLocation("Asia/Jayapura")
	if err != nil {
		t.Fatal(err)
	}
	makassar, err := time.LoadLocation("Asia/Makassar")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		state    State
		fallback *time.Location
		want     string
	}{
		{"display zone wins", State{DisplayTZ: "Asia/Jakarta", Calendar: shift.Calendar{Loc: makassar}}, jayapura, "Asia/Jakarta"},
		{"site zone of the state when no display zone", State{Calendar: shift.Calendar{Loc: makassar}}, jayapura, "Asia/Makassar"},
		{"fallback without state", State{}, jayapura, "Asia/Jayapura"},
		{"default without state and fallback", State{}, nil, "Asia/Makassar"},
		{"unknown zone name uses the fallback", State{DisplayTZ: "Nowhere/Land"}, jayapura, "Asia/Jayapura"},
	}
	for _, c := range cases {
		if got := DisplayLocation(WithState(t.Context(), c.state), c.fallback).String(); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
