package config

import (
	"strings"
	"testing"
	"time"
)

const (
	testDatabaseURL = "postgres://fms:pw@localhost:5433/fms?sslmode=disable"
	testRedisURL    = "redis://localhost:6380"
)

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", testDatabaseURL)
	t.Setenv("REDIS_URL", testRedisURL)
}

func TestLoadDefaults(t *testing.T) {
	setRequired(t)
	// An empty value falls back to envDefault, so a dev shell cannot leak into this test.
	for _, k := range []string{
		"HTTP_ADDR", "SITE_TZ", "LOG_LEVEL", "SHUTDOWN_TIMEOUT", "TELEMETRY_RETENTION_DAYS",
		"TELEMETRY_SAVE_INTERVAL_S", "WORKER_CONSUMER", "WORKER_LOCK_RETRY", "COOKIE_SECURE",
	} {
		t.Setenv(k, "")
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := Config{
		HTTPAddr:        ":4000",
		DatabaseURL:     testDatabaseURL,
		RedisURL:        testRedisURL,
		SiteTZ:          "Asia/Makassar",
		LogLevel:        "info",
		ShutdownTimeout: 15 * time.Second,
		// worker, defaults of W:config.ts
		TelemetryRetentionDays: 3,
		TelemetrySaveIntervalS: 5,
		WorkerConsumer:         "worker-1",
		WorkerLockRetry:        5 * time.Second,
		CookieSecure:           false,
	}
	if got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

// COOKIE_SECURE takes only true or false, like the old z.enum(['true','false']) (A:server/env.ts:18).
func TestLoadCookieSecure(t *testing.T) {
	setRequired(t)
	t.Setenv("COOKIE_SECURE", "true")
	if got, err := Load(); err != nil || !got.CookieSecure {
		t.Fatalf("COOKIE_SECURE=true: %+v, %v", got.CookieSecure, err)
	}
	for _, bad := range []string{"1", "yes", "TRUE"} {
		t.Setenv("COOKIE_SECURE", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "COOKIE_SECURE") {
			t.Errorf("COOKIE_SECURE=%s: error = %v, want an error naming COOKIE_SECURE", bad, err)
		}
	}
}

func TestLoadMissingRequired(t *testing.T) {
	for _, key := range []string{"DATABASE_URL", "REDIS_URL"} {
		t.Run(key, func(t *testing.T) {
			setRequired(t)
			t.Setenv(key, "")

			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("Load() error = %v, want an error naming %s", err, key)
			}
		})
	}
}

func TestLoadInvalid(t *testing.T) {
	tests := []struct{ key, value string }{
		{"SITE_TZ", "Mars/Base"},
		{"LOG_LEVEL", "verbose"},
		{"SHUTDOWN_TIMEOUT", "0s"},
		{"SHUTDOWN_TIMEOUT", "-5s"},
		{"TELEMETRY_RETENTION_DAYS", "0"},
		{"TELEMETRY_RETENTION_DAYS", "91"},
		{"TELEMETRY_SAVE_INTERVAL_S", "0"},
		{"TELEMETRY_SAVE_INTERVAL_S", "61"},
		{"WORKER_LOCK_RETRY", "0s"},
	}
	for _, tc := range tests {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			setRequired(t)
			t.Setenv(tc.key, tc.value)

			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Load() error = %v, want an error naming %s", err, tc.key)
			}
		})
	}
}
