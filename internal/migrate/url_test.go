package migrate

import (
	"io"
	"testing"
)

func TestOpenAddsConnectTimeoutOnlyWhenAbsent(t *testing.T) {
	cases := map[string]string{
		"postgres://u:p@h/db?sslmode=disable":                   "10",
		"postgres://u:p@h/db?sslmode=disable&connect_timeout=3": "3",
	}
	for in, want := range cases {
		m, err := open(in, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.DatabaseURL.Query().Get("connect_timeout"); got != want {
			t.Errorf("%s: connect_timeout = %q, want %q", in, got, want)
		}
	}
}
