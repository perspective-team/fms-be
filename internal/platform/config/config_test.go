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
	t.Setenv("DATABASE_URL", "")
	t.Setenv("REDIS_URL", testRedisURL)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("Load() error = %v, want an error naming DATABASE_URL", err)
	}
}

func TestLoadBadTZ(t *testing.T) {
	setRequired(t)
	t.Setenv("SITE_TZ", "Mars/Base")

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "SITE_TZ") {
		t.Errorf("Load() error = %v, want an error naming SITE_TZ", err)
	}
}
