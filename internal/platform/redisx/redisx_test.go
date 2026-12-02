package redisx_test

import (
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/platform/redisx"
)

func TestOpenErrorDoesNotLeakPassword(t *testing.T) {
	for _, u := range []string{"redis://:s3cret@h:badport/0", "http://:s3cret@h:6379/0"} {
		_, err := redisx.Open(t.Context(), u)
		if err == nil {
			t.Fatalf("%s: want an error", u)
		}
		if strings.Contains(err.Error(), "s3cret") || err.Error() != "REDIS_URL is not a valid URL" {
			t.Errorf("%s: error = %q", u, err)
		}
	}
}
