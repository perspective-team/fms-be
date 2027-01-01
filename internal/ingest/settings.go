package ingest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/platform/config"
)

const (
	modeEnforce = "enforce"
	modeLog     = "log"
	defaultPort = 3210
	maxPort     = 65535
)

var tokenRe = regexp.MustCompile(`^([A-Za-z0-9_-]{32,})?$`)

// Settings is the checked McEasy part of the configuration (ingestConfig, W:ingest/config.ts).
type Settings struct {
	Secret string
	// Enforce false (MCEASY_SIGNATURE_MODE=log): a wrong or missing signature is only logged.
	Enforce bool
	// Token is the secret last part of the webhook address, "" when the address has none.
	Token string
	Port  int
}

// NewSettings checks the MCEASY_* and INGEST_PORT settings. The errors name the setting, never its value.
func NewSettings(cfg config.Config) (Settings, error) {
	var bad []string
	s := Settings{
		Secret: jsstr.Trim(cfg.McEasyWebhookSecret), Token: jsstr.Trim(cfg.McEasyWebhookToken),
		Enforce: cfg.McEasySignatureMode != modeLog, Port: defaultPort,
	}
	switch cfg.McEasySignatureMode {
	case "", modeEnforce, modeLog:
	default:
		bad = append(bad, "MCEASY_SIGNATURE_MODE: isi enforce, log, atau kosongkan")
	}
	if !tokenRe.MatchString(s.Token) {
		bad = append(bad, "MCEASY_WEBHOOK_TOKEN: minimal 32 huruf atau angka, buat dengan openssl rand -hex 32")
	}
	if s.Enforce && s.Secret == "" {
		bad = append(bad, "MCEASY_WEBHOOK_SECRET: belum diisi (sama dengan webhook secret di McEasy)")
	}
	// without a signature and without a token, anyone who knows the address could send false positions
	if !s.Enforce && s.Token == "" {
		bad = append(bad, "MCEASY_WEBHOOK_TOKEN: wajib diisi selama MCEASY_SIGNATURE_MODE=log")
	}
	if cfg.IngestPort != "" {
		p, err := strconv.Atoi(cfg.IngestPort)
		if err != nil || p < 1 || p > maxPort {
			bad = append(bad, "INGEST_PORT: harus angka 1 sampai 65535")
		}
		s.Port = p
	}
	if len(bad) > 0 {
		return Settings{}, fmt.Errorf("setelan GPS McEasy di .env tidak sah: %s", strings.Join(bad, "; "))
	}
	return s, nil
}
