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
	for _, k := range []string{"HTTP_ADDR", "SITE_TZ", "LOG_LEVEL", "SHUTDOWN_TIMEOUT"} {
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
	}
	if got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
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
