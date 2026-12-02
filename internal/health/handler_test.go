package health_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/health"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

const closedRedisURL = "redis://127.0.0.1:1/0"

func get(t *testing.T, h *health.Handler) (*httptest.ResponseRecorder, time.Duration) {
	t.Helper()
	mux := http.NewServeMux()
	health.RegisterRoutes(httpx.NewAPI(mux), h)
	rec := httptest.NewRecorder()
	start := time.Now()
	httpx.Wrap(mux).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/health", nil))
	return rec, time.Since(start)
}

func redisProbe(c *redis.Client) health.Probe {
	return func(ctx context.Context) error { return c.Ping(ctx).Err() }
}

func up(context.Context) error   { return nil }
func down(context.Context) error { return errors.New("down") }

func TestHealthy(t *testing.T) {
	pool, rdb := testenv.DB(t), testenv.Redis(t)
	rec, _ := get(t, health.NewHandler(pool.Ping, redisProbe(rdb)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	re := regexp.MustCompile(`^\{"data":\{"status":"ok","db":"ok","redis":"ok","ts":"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z"\}\}$`)
	if !re.MatchString(strings.TrimSpace(rec.Body.String())) {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestRedisDown(t *testing.T) {
	pool := testenv.DB(t)
	rdb, err := redisx.Open(t.Context(), closedRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Close() })

	rec, took := get(t, health.NewHandler(pool.Ping, redisProbe(rdb)))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	re := regexp.MustCompile(`^\{"data":\{"status":"degraded","db":"ok","redis":"down","ts":"[^"]+"\}\}$`)
	if !re.MatchString(strings.TrimSpace(rec.Body.String())) {
		t.Errorf("body = %s", rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if took > 2*time.Second {
		t.Errorf("took %s, want under 2s", took)
	}
}

func TestDBDown(t *testing.T) {
	rec, _ := get(t, health.NewHandler(down, up))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	re := regexp.MustCompile(`^\{"data":\{"status":"degraded","db":"down","redis":"ok","ts":"[^"]+"\}\}$`)
	if !re.MatchString(strings.TrimSpace(rec.Body.String())) {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestHangingProbeTimesOut(t *testing.T) {
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	rec, took := get(t, health.NewHandler(hang, hang))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if took < time.Second || took > 2*time.Second {
		t.Errorf("took %s, want about 1.5s (parallel probes, 1.5s limit each)", took)
	}
}

func TestProbeFailureIsLoggedAtWarnWithTheError(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	get(t, health.NewHandler(func(context.Context) error { return errors.New("connection refused") }, up))
	for _, want := range []string{"level=WARN", "health probe failed", "probe=db", "connection refused"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log lacks %q: %s", want, buf.String())
		}
	}
}
