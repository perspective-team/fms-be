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
		"TELEMETRY_SAVE_INTERVAL_S", "WORKER_CONSUMER", "WORKER_LOCK_RETRY", "COOKIE_SECURE", "TRUST_PROXY",
		"DEMO_PANEL_ENABLED",
		"SITE_MAPS_DIR", "FMS_SITE", "FMS_BRAND",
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
		TrustProxy:             false,
		DemoPanelEnabled:       true, // A:server/env.ts:26 default('true')
		SiteMapsDir:            "data/local/site-maps",
	}
	if got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

// FMS_SITE adds the site subfolder to the maps folder (siteMapsDir of S:config.ts), FMS_BRAND is passed on.
func TestLoadSite(t *testing.T) {
	setRequired(t)
	t.Setenv("SITE_MAPS_DIR", "/data/site-maps")
	t.Setenv("FMS_SITE", " ")
	if got, err := Load(); err != nil || got.SiteMapsDir != "/data/site-maps" || got.Site != "" {
		t.Errorf("no site: %q %q, %v", got.SiteMapsDir, got.Site, err)
	}
	t.Setenv("FMS_SITE", " mbma ")
	t.Setenv("FMS_BRAND", "enigma")
	if got, err := Load(); err != nil || got.SiteMapsDir != "/data/site-maps/mbma" || got.Site != "mbma" || got.Brand != "enigma" {
		t.Errorf("mbma: %q %q %q, %v", got.SiteMapsDir, got.Site, got.Brand, err)
	}
}

// COOKIE_SECURE and TRUST_PROXY take only true or false, like the old z.enum(['true','false']) (A:server/env.ts:18-25).
func TestLoadBoolFlags(t *testing.T) {
	for key, get := range map[string]func(Config) bool{
		"COOKIE_SECURE":      func(c Config) bool { return c.CookieSecure },
		"TRUST_PROXY":        func(c Config) bool { return c.TrustProxy },
		"DEMO_PANEL_ENABLED": func(c Config) bool { return c.DemoPanelEnabled },
	} {
		t.Run(key, func(t *testing.T) {
			setRequired(t)
			t.Setenv(key, "true")
			if got, err := Load(); err != nil || !get(got) {
				t.Fatalf("%s=true: %+v, %v", key, get(got), err)
			}
			t.Setenv(key, "false")
			if got, err := Load(); err != nil || get(got) {
				t.Fatalf("%s=false: %+v, %v", key, get(got), err)
			}
			for _, bad := range []string{"1", "yes", "TRUE"} {
				t.Setenv(key, bad)
				if _, err := Load(); err == nil || !strings.Contains(err.Error(), key) {
					t.Errorf("%s=%s: error = %v, want an error naming %s", key, bad, err, key)
				}
			}
		})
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
