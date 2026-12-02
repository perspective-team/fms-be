package pgnum_test

import (
	"encoding/json"
	"math"
	"testing"
	"uuid"

	"github.com/perspective-team/fms-be/internal/platform/pgnum"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

func TestRealKeepsShortestFloat32Text(t *testing.T) {
	pool := testenv.DB(t)
	var got pgnum.Real
	if err := pool.QueryRow(t.Context(), "SELECT 12.3::real").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if float64(got) != float64(12.3) {
		t.Fatalf("real 12.3 scanned as %v, want exactly 12.3", float64(got))
	}
}

func TestRealNullIntoPointerIsNil(t *testing.T) {
	pool := testenv.DB(t)
	var got *pgnum.Real
	if err := pool.QueryRow(t.Context(), "SELECT NULL::real").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("NULL::real = %v, want nil", *got)
	}
}

func TestRealRoundTripsAsParameter(t *testing.T) {
	pool := testenv.DB(t)
	in := pgnum.Real(12.3)
	var got pgnum.Real
	if err := pool.QueryRow(t.Context(), "SELECT $1::real", in).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != in {
		t.Fatalf("round trip = %v, want %v", float64(got), float64(in))
	}
}

func TestRealMarshalJSON(t *testing.T) {
	cases := map[string]struct {
		in   pgnum.Real
		want string
	}{
		"finite":  {pgnum.Real(12.3), "12.3"},
		"NaN":     {pgnum.Real(math.NaN()), "null"},
		"+Inf":    {pgnum.Real(math.Inf(1)), "null"},
		"-Inf":    {pgnum.Real(math.Inf(-1)), "null"},
		"integer": {pgnum.Real(5), "5"},
		"-0":      {pgnum.Real(math.Copysign(0, -1)), "0"},
	}
	for name, c := range cases {
		got, err := json.Marshal(struct {
			V pgnum.Real `json:"v"`
		}{c.in})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := `{"v":` + c.want + `}`; string(got) != want {
			t.Errorf("%s: json = %s, want %s", name, got, want)
		}
	}
}

func TestDateScansAsString(t *testing.T) {
	pool := testenv.DB(t)
	var got pgnum.Date
	if err := pool.QueryRow(t.Context(), "SELECT '2026-11-05'::date").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "2026-11-05" {
		t.Fatalf("date = %q, want 2026-11-05", got)
	}
}

func TestDateRoundTripsAsParameter(t *testing.T) {
	pool := testenv.DB(t)
	in := pgnum.Date("2026-11-05")
	var got pgnum.Date
	if err := pool.QueryRow(t.Context(), "SELECT $1::date", in).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != in {
		t.Fatalf("round trip = %q, want %q", got, in)
	}
}

func TestDateRejectsBadParameter(t *testing.T) {
	pool := testenv.DB(t)
	var got pgnum.Date
	if err := pool.QueryRow(t.Context(), "SELECT $1::date", pgnum.Date("5 Nov 2026")).Scan(&got); err == nil {
		t.Fatal("a malformed date string was accepted")
	}
}

func TestDateNullIntoPointerIsNil(t *testing.T) {
	pool := testenv.DB(t)
	var got *pgnum.Date
	if err := pool.QueryRow(t.Context(), "SELECT NULL::date").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("NULL::date = %q, want nil", string(*got))
	}
}

func TestStdlibUUIDRoundTrips(t *testing.T) {
	pool := testenv.DB(t)
	in := uuid.MustParse("0190a5f0-0000-7000-8000-000000000001")
	var got uuid.UUID
	if err := pool.QueryRow(t.Context(), "SELECT $1::uuid", in).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != in {
		t.Fatalf("uuid round trip = %s, want %s", got, in)
	}
}
