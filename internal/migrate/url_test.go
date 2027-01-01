package migrate

import (
	"io"
	"strings"
	"testing"
)

func TestOpenAddsConnectTimeoutOnlyWhenAbsent(t *testing.T) {
	cases := map[string]string{
		"postgres://u:p@h/db?sslmode=disable":                   "10",
		"postgres://u:p@h/db?sslmode=disable&connect_timeout=3": "3",
	}
	for in, want := range cases {
		m, err := open(in, siteDir, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.DatabaseURL.Query().Get("connect_timeout"); got != want {
			t.Errorf("%s: connect_timeout = %q, want %q", in, got, want)
		}
	}
}

func TestOpenErrorDoesNotLeakPassword(t *testing.T) {
	_, err := open("postgres://u:s3cret@h:badport/db", siteDir, io.Discard)
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "s3cret") || err.Error() != "DATABASE_URL is not a valid URL" {
		t.Errorf("error = %q", err)
	}
}
