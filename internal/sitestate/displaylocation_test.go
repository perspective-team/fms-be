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
		{"site zone of the state", State{Calendar: shift.Calendar{Loc: makassar}}, jayapura, "Asia/Makassar"},
		{"site zone of another profile", State{Calendar: shift.Calendar{Loc: jayapura}}, nil, "Asia/Jayapura"},
		{"fallback without state", State{}, jayapura, "Asia/Jayapura"},
		{"default without state and fallback", State{}, nil, "Asia/Makassar"},
	}
	for _, c := range cases {
		if got := DisplayLocation(WithState(t.Context(), c.state), c.fallback).String(); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
