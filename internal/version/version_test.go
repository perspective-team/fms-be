package version_test

import (
	"testing"

	"github.com/perspective-team/fms-be/internal/version"
)

func TestString(t *testing.T) {
	t.Cleanup(func() { version.Commit = "" })

	version.Commit = ""
	if got := version.String(); got != "dev" {
		t.Errorf("empty commit: got %q, want %q", got, "dev")
	}

	version.Commit = "abc1234"
	if got := version.String(); got != "abc1234" {
		t.Errorf("set commit: got %q, want %q", got, "abc1234")
	}
}
