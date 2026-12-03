package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBadClockFlag(t *testing.T) {
	for _, args := range [][]string{{"--clock", "fast"}, {"--clock"}, {"extra"}} {
		if _, err := newClock(args, func(string) string { return "" }); err == nil {
			t.Errorf("newClock(%v) = nil error", args)
		}
	}
	if _, err := newClock(nil, func(string) string { return "" }); err != nil {
		t.Errorf("default wall clock: %v", err)
	}
}

// helperEnv makes the test binary run execute() instead of the tests (a child process has no fd 3 and 4).
const helperEnv = "FMS_WORKER_MAIN_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		os.Args = append([]string{"worker"}, strings.Fields(os.Getenv(helperEnv+"_ARGS"))...)
		os.Exit(execute())
	}
	os.Exit(m.Run())
}

func TestManualClockNeedsFds(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // the test binary itself
	cmd.Env = append(os.Environ(), helperEnv+"=1", helperEnv+"_ARGS=--clock manual", "REPLAY_WALL_START_MS=1000")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("worker started without fd 3/4: %s", out)
	}
	if !strings.Contains(string(out), "fd 3") || !strings.Contains(string(out), "cmd/replay") {
		t.Errorf("message does not say what is missing: %s", out)
	}
}

func TestManualClockNeedsWallStart(t *testing.T) {
	if _, err := newClock([]string{"--clock", "manual"}, func(string) string { return "x" }); err == nil ||
		!strings.Contains(err.Error(), "REPLAY_WALL_START_MS") {
		t.Errorf("err = %v, want a REPLAY_WALL_START_MS error", err)
	}
}
