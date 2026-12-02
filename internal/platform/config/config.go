// Package config loads per-server settings from environment variables.
package config

import (
	"fmt"
	"slices"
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
}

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
	return cfg, nil
}
