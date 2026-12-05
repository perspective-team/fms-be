package replay

import (
	"errors"
	"fmt"
	"net"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
)

const (
	SideOld = "old"
	SideNew = "new"
	// MaxChunk keeps every batch under the old worker's live threshold (total < BATCH/2 = 1000).
	MaxChunk = 999
)

var (
	localHosts = []string{"127.0.0.1", "localhost", "::1"}
	// dev Redis of fms-be (6390) and the old demo stack (6380, 5433) are never replay targets
	forbiddenPorts = []string{"6390", "6380", "5433"}
	// replay Redis per side: env override (compose) and default port
	replayPorts = map[string][2]string{
		SideOld: {"REPLAY_OLD_REDIS_PORT", "6391"},
		SideNew: {"REPLAY_NEW_REDIS_PORT", "6392"},
	}
)

// DefaultRedisURL is the side's replay Redis on this machine (port from REPLAY_OLD/NEW_REDIS_PORT, else 6391/6392).
func DefaultRedisURL(side string, getenv func(string) string) string {
	port := replayPorts[side]
	p := getenv(port[0])
	if p == "" {
		p = port[1]
	}
	return "redis://127.0.0.1:" + p + "/0"
}

// CheckRun refuses a run that could hit anything but the local scratch database and this side's replay Redis:
// the harness runs DROP DATABASE ... WITH (FORCE) and FLUSHALL.
func CheckRun(side, pgURL, redisURL string, chunk int, getenv func(string) string) error {
	port, ok := replayPorts[side]
	if !ok {
		return fmt.Errorf("side %q tidak dikenal, pakai old atau new", side)
	}
	if chunk < 1 || chunk > MaxChunk {
		return fmt.Errorf("--chunk %d di luar 1..%d (worker lama keluar dari mode live di 1000 entri per batch)", chunk, MaxChunk)
	}
	want := getenv(port[0])
	if want == "" {
		want = port[1]
	}
	ropt, err := redis.ParseURL(redisURL)
	if err != nil {
		return fmt.Errorf("--redis tidak valid: %w", err)
	}
	host, rport, err := net.SplitHostPort(ropt.Addr)
	if err != nil {
		return err
	}
	if err := checkHost("--redis", host, rport); err != nil {
		return err
	}
	if rport != want {
		return fmt.Errorf("--redis port %s bukan Redis replay side %s (%s)", rport, side, want)
	}
	cfg, err := pgconn.ParseConfig(pgURL)
	if err != nil {
		return errors.New("--pg tidak valid") // the pgx error can repeat the password
	}
	if _, ok := cfg.RuntimeParams["hostaddr"]; ok {
		return errors.New("--pg dengan hostaddr ditolak")
	}
	if err := checkHost("--pg", cfg.Host, fmt.Sprint(cfg.Port)); err != nil {
		return err
	}
	for _, f := range cfg.Fallbacks {
		if err := checkHost("--pg", f.Host, fmt.Sprint(f.Port)); err != nil {
			return err
		}
	}
	return nil
}

func checkHost(flag, host, port string) error {
	if !slices.Contains(localHosts, host) {
		return fmt.Errorf("%s menunjuk ke %q, bukan komputer ini", flag, host)
	}
	if slices.Contains(forbiddenPorts, port) {
		return fmt.Errorf("%s port %s ditolak (Redis dev fms-be atau stack demo lama)", flag, port)
	}
	return nil
}

// CheckLocalAddr refuses a host that is not this computer and the ports of the dev Redis and the old demo stack.
// The parity harness uses it for the databases and Redis servers it runs cases against.
func CheckLocalAddr(flag, host, port string) error { return checkHost(flag, host, port) }
