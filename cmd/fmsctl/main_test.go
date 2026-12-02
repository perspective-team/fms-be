package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

func TestRunRejectsBadArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"migrate"}, {"migrate", "down"}, {"seed", "up"}, {"migrate", "up", "x"}} {
		if err := run(t.Context(), args, noEnv, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Errorf("run(%v) = %v, want usage error", args, err)
		}
	}
}

func TestRunNeedsDatabaseURL(t *testing.T) {
	err := run(t.Context(), []string{"migrate", "up"}, noEnv, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), databaseEnv) {
		t.Fatalf("err = %v, want mention of %s", err, databaseEnv)
	}
}
