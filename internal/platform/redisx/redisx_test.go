package redisx_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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

func TestRaceGivesUp(t *testing.T) {
	start := time.Now()
	_, err := redisx.Race(t.Context(), 50*time.Millisecond, func(ctx context.Context) (int, error) {
		time.Sleep(time.Second) // a stalled server that ignores ctx
		return 1, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
	v, err := redisx.Race(t.Context(), time.Second, func(context.Context) (int, error) { return 7, nil })
	if v != 7 || err != nil {
		t.Fatalf("v = %d err = %v", v, err)
	}
}
