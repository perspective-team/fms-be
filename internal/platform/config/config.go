// Package config loads per-server settings from environment variables.
package config

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // embedded zone database, so SITE_TZ works on minimal images

	"github.com/caarlos0/env/v11"
)

var logLevels = []string{"debug", "info", "warn", "error"}

// Config holds the per-server settings. Business rules live in site_setting, not here.
type Config struct {
	HTTPAddr        string        `env:"HTTP_ADDR" envDefault:":4000"`
	DatabaseURL     string        `env:"DATABASE_URL,required,notEmpty"`
	RedisURL        string        `env:"REDIS_URL,required,notEmpty"`
	SiteTZ          string        `env:"SITE_TZ" envDefault:"Asia/Makassar"`
	LogLevel        string        `env:"LOG_LEVEL" envDefault:"info"`
	ShutdownTimeout time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"15s"`

	// Worker settings (W:config.ts): telemetry kept this many days (1 to 90), one trail point per unit every N
	// seconds (1 to 60), the stream consumer name, and how often a standby worker tries the advisory lock again.
	TelemetryRetentionDays int           `env:"TELEMETRY_RETENTION_DAYS" envDefault:"3"`
	TelemetrySaveIntervalS int           `env:"TELEMETRY_SAVE_INTERVAL_S" envDefault:"5"`
	WorkerConsumer         string        `env:"WORKER_CONSUMER" envDefault:"worker-1"`
	WorkerLockRetry        time.Duration `env:"WORKER_LOCK_RETRY" envDefault:"5s"`

	// CookieSecure adds Secure to the session cookies (COOKIE_SECURE, only "true" or "false", default false, like
	// A:server/env.ts:18). Read by Load, not by the env tags, because strconv.ParseBool would also take "1" and "TRUE".
	CookieSecure bool `env:"-"`
	// TrustProxy makes the login rate limit read the client IP from the right-most X-Forwarded-For entry
	// (TRUST_PROXY, same rules as COOKIE_SECURE, A:server/env.ts:22). Off: every client counts as "direct".
	TrustProxy bool `env:"-"`
	// DemoPanelEnabled serves the /api/demo routes (DEMO_PANEL_ENABLED, only "true" or "false", default true like
	// A:server/env.ts:26); false answers them 404 before the session check.
	DemoPanelEnabled bool `env:"-"`

	// SiteMapsDir is the folder of the uploaded base maps (`uploads/`, `tiles/`), shared with the mapconv container
	// (SITE_MAPS_DIR; empty is data/local/site-maps under the working directory, which is the repo root for make dev,
	// like `process.env.SITE_MAPS_DIR || resolveRepoPath('data/local/site-maps')` of S:config.ts).
	// Every site uses its own subfolder: the base map ids (BM-0001) start again in each.
	SiteMapsDir string `env:"SITE_MAPS_DIR" envDefault:"data/local/site-maps"`

	// Site is the site the worker works for (FMS_SITE); the api serves every active site and does not read it.
	Site string `env:"FMS_SITE"`
	// RedisDB is the Redis number of that site (FMS_REDIS_DB). The worker checks it against core.site before its first
	// Redis call.
	RedisDB int `env:"FMS_REDIS_DB" envDefault:"0"`
	// Brand is the folder of internal/brand/data with the product name and logos, for every site (FMS_BRAND; empty or
	// unknown: btp).
	Brand string `env:"FMS_BRAND"`
	// LegacyTabletSite is the site of the tablet and map addresses without a site (LEGACY_TABLET_SITE): Android apps whose
	// server address does not name one. Empty: those addresses are 404.
	LegacyTabletSite string `env:"LEGACY_TABLET_SITE"`

	// GPS webhook of McEasy (cmd/ingest only). Kept as written here and checked by ingest.NewSettings, so a mistake in
	// them never stops the api or a worker.
	McEasyWebhookSecret string `env:"MCEASY_WEBHOOK_SECRET"`
	McEasySignatureMode string `env:"MCEASY_SIGNATURE_MODE"`
	McEasyWebhookToken  string `env:"MCEASY_WEBHOOK_TOKEN"`
	IngestPort          string `env:"INGEST_PORT"`
}

const (
	maxRetentionDays = 90
	maxSaveIntervalS = 60
)

// Load reads and validates the settings from the process environment.
func Load() (Config, error) {
	cfg, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	if _, err := time.LoadLocation(cfg.SiteTZ); err != nil {
		return Config{}, fmt.Errorf("config: SITE_TZ %q is not a valid time zone: %w", cfg.SiteTZ, err)
	}
	if !slices.Contains(logLevels, cfg.LogLevel) {
		return Config{}, fmt.Errorf("config: LOG_LEVEL %q must be one of %v", cfg.LogLevel, logLevels)
	}
	if cfg.ShutdownTimeout <= 0 {
		return Config{}, fmt.Errorf("config: SHUTDOWN_TIMEOUT %v must be greater than zero", cfg.ShutdownTimeout)
	}
	if cfg.TelemetryRetentionDays < 1 || cfg.TelemetryRetentionDays > maxRetentionDays {
		return Config{}, fmt.Errorf("config: TELEMETRY_RETENTION_DAYS %d must be 1 to %d", cfg.TelemetryRetentionDays, maxRetentionDays)
	}
	if cfg.TelemetrySaveIntervalS < 1 || cfg.TelemetrySaveIntervalS > maxSaveIntervalS {
		return Config{}, fmt.Errorf("config: TELEMETRY_SAVE_INTERVAL_S %d must be 1 to %d", cfg.TelemetrySaveIntervalS, maxSaveIntervalS)
	}
	if cfg.WorkerLockRetry <= 0 {
		return Config{}, fmt.Errorf("config: WORKER_LOCK_RETRY %v must be greater than zero", cfg.WorkerLockRetry)
	}
	if cfg.CookieSecure, err = boolEnv("COOKIE_SECURE", false); err != nil {
		return Config{}, err
	}
	if cfg.TrustProxy, err = boolEnv("TRUST_PROXY", false); err != nil {
		return Config{}, err
	}
	if cfg.DemoPanelEnabled, err = boolEnv("DEMO_PANEL_ENABLED", true); err != nil {
		return Config{}, err
	}
	cfg.Site, cfg.LegacyTabletSite = strings.TrimSpace(cfg.Site), strings.TrimSpace(cfg.LegacyTabletSite)
	return cfg, nil
}

// boolEnv is the old z.enum(['true','false']).default(def): only those two words, empty is def.
func boolEnv(key string, def bool) (bool, error) {
	switch v := os.Getenv(key); v {
	case "":
		return def, nil
	case "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("config: %s %q must be true or false", key, v)
	}
}
