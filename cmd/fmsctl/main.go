// Command fmsctl is the operations tool: `fmsctl migrate up|status` and `fmsctl seed`.
package main

import (
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/seed"
)

const (
	usage          = "pemakaian: fmsctl migrate up|status, atau fmsctl seed [--profile bka|wbn|mbma] [--dir db/fixtures] [--now RFC3339] [--yes]"
	databaseEnv    = "DATABASE_URL"
	siteEnv        = "FMS_SITE"
	developerEnv   = "DEVELOPER_PASSWORD"
	redisEnv       = "REDIS_URL"
	redisTimeout   = 10 * time.Second
	defaultProfile = "bka"
	commandTimeout = 5 * time.Minute
)

// localHosts are the database hosts seed accepts without --yes: this laptop and the compose service name.
var localHosts = []string{"127.0.0.1", "localhost", "::1", "db"}

var (
	errUsage  = errors.New(usage)
	profileRe = regexp.MustCompile(`^[a-z0-9-]+$`)
)

func main() {
	os.Exit(execute())
}

func execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fmsctl:", err)
		return 1
	}
	return 0
}

// run reads only DATABASE_URL (and DEVELOPER_PASSWORD and the optional FMS_SITE and REDIS_URL for seed), so it works without REDIS_URL and the other server settings.
func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) > 0 && args[0] == "seed" {
		return runSeed(ctx, args[1:], getenv, out)
	}
	if len(args) != 2 || args[0] != "migrate" {
		return errUsage
	}
	if args[1] != "up" && args[1] != "status" {
		return errUsage
	}
	dbURL, err := databaseURL(getenv, "migrate")
	if err != nil {
		return err
	}
	if args[1] == "up" {
		if err := migrate.Up(ctx, dbURL); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, "migrasi selesai")
		return nil
	}
	_, err = migrate.Status(ctx, dbURL, out)
	return err
}

func databaseURL(getenv func(string) string, target string) (string, error) {
	dbURL := getenv(databaseEnv)
	if dbURL == "" {
		return "", fmt.Errorf("%s belum diisi. Isi di .env (salin dari .env.example) lalu jalankan make %s", databaseEnv, target)
	}
	return dbURL, nil
}

type seedOptions struct {
	profile, dir string
	ifEmpty, yes bool
	now          time.Time
}

// parseSeed checks every argument before anything touches the database.
func parseSeed(args []string) (seedOptions, error) {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o seedOptions
	fs.StringVar(&o.profile, "profile", "", "profil site")
	fs.StringVar(&o.dir, "dir", "db/fixtures", "folder fixture")
	fs.BoolVar(&o.ifEmpty, "if-empty", false, "lewati kalau database sudah berisi data")
	fs.BoolVar(&o.yes, "yes", false, "izinkan seed ke database di luar laptop ini (data lama dihapus)")
	nowArg := fs.String("now", "", "waktu acuan RFC3339")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return o, errUsage
	}
	o.now = time.Now()
	if *nowArg != "" {
		t, err := time.Parse(time.RFC3339, *nowArg)
		if err != nil {
			return o, fmt.Errorf("--now %q tidak valid, pakai format RFC3339 seperti 2026-12-03T06:00:00Z", *nowArg)
		}
		o.now = t
	}
	if o.profile != "" {
		return o, checkFixture(o.dir, o.profile)
	}
	return o, nil
}

// useSite keeps the seed on the site of FMS_SITE: it refuses another profile and is the default one.
func (o *seedOptions) useSite(site string) error {
	if site == "" {
		return nil
	}
	if err := seed.CheckSite(o.profile, site); err != nil {
		return err
	}
	o.profile = site
	return checkFixture(o.dir, site)
}

func runSeed(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	o, err := parseSeed(args)
	if err != nil {
		return err
	}
	if err := o.useSite(strings.TrimSpace(getenv(siteEnv))); err != nil {
		return err
	}
	dbURL, err := databaseURL(getenv, "seed")
	if err != nil {
		return err
	}
	if err := checkSeedTarget(dbURL, o.yes); err != nil {
		return err
	}
	start := time.Now()
	pool, err := database.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if o.ifEmpty {
		has, err := seed.HasData(ctx, pool)
		if err != nil {
			return fmt.Errorf("cek isi database: %w", err)
		}
		if has {
			_, _ = fmt.Fprintln(out, "Database sudah berisi data, seed dilewati. Isi ulang: make seed (data lama hilang) atau make reset.")
			return nil
		}
	}
	if o.profile == "" {
		if o.profile, err = storedProfile(ctx, pool); err != nil {
			return err
		}
		if err := checkFixture(o.dir, o.profile); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(out, "Profil site: %s\n", o.profile)
	h, err := loadFile(ctx, pool, filepath.Join(o.dir, o.profile+".sql.gz"), o.profile, o.now, out)
	if err != nil {
		return err
	}
	counts := make([]string, len(h.Tables))
	for i, t := range h.Tables {
		counts[i] = fmt.Sprintf("%s=%d", strings.TrimPrefix(t, "public."), h.Rows[t])
	}
	_, _ = fmt.Fprintf(out, "Data dimuat: %s\n", strings.Join(counts, " "))
	clearRedis(ctx, getenv(redisEnv), out)
	if err := seedDeveloper(ctx, pool, getenv(developerEnv), out); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Seed selesai dalam %.1f dtk\n", time.Since(start).Seconds())
	return nil
}

// clearRedis empties the live state in Redis after a load, like the old seed: skipped without REDIS_URL, and a Redis
// problem only warns (the data is already loaded).
func clearRedis(ctx context.Context, url string, out io.Writer) {
	if url == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	rdb, err := redisx.Open(ctx, url)
	if err == nil {
		defer func() { _ = rdb.Close() }()
		err = seed.ClearRedis(ctx, rdb)
	}
	if err != nil {
		_, _ = fmt.Fprintf(out, "Redis tidak bisa dibersihkan (lewati): %v\n", err)
		return
	}
	_, _ = fmt.Fprintln(out, "State live di Redis dibersihkan. Restart `make dev` kalau sedang jalan.")
}

// storedProfile is like the old seed: no profile and no FMS_SITE given = the one stored in the database, else bka.
func storedProfile(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	p, err := seed.Profile(ctx, pool)
	if err != nil {
		return "", fmt.Errorf("baca profil site: %w", err)
	}
	if p == "" {
		return defaultProfile, nil
	}
	return p, nil
}

// seedDeveloper adds the developer account like the old seed: only with a usable DEVELOPER_PASSWORD.
func seedDeveloper(ctx context.Context, pool *pgxpool.Pool, pw string, out io.Writer) error {
	if problem := seed.DeveloperPasswordProblem(pw); problem != "" {
		_, _ = fmt.Fprintf(out, "Akun developer dilewati: %s. Isi lalu make seed lagi, atau pakai make user-add.\n", problem)
		return nil
	}
	if err := seed.UpsertDeveloper(ctx, pool, pw); err != nil {
		return fmt.Errorf("data sudah dimuat, akun developer gagal: %w. Jalankan make seed lagi atau make user-add", err)
	}
	_, _ = fmt.Fprintln(out, "Akun developer dibuat")
	return nil
}

// checkSeedTarget stops a seed that would erase a database on another machine, because DATABASE_URL may point at a server.
// It checks the config pgx will really dial (a ?host= parameter overrides the host in the URL, and a list
// of hosts adds fallbacks), without connecting.
func checkSeedTarget(dbURL string, yes bool) error {
	cfg, err := pgconn.ParseConfig(dbURL)
	if err != nil {
		// the pgx error can repeat the connection string, password included, so the cause is dropped on purpose
		return fmt.Errorf("%s tidak valid. Periksa isinya di .env", databaseEnv)
	}
	hosts := []string{cfg.Host}
	for _, f := range cfg.Fallbacks {
		hosts = append(hosts, f.Host)
	}
	_, hasHostaddr := cfg.RuntimeParams["hostaddr"] // pgx does not use it, but libpq would dial it
	if yes || (!hasHostaddr && !slices.ContainsFunc(hosts, func(h string) bool { return !slices.Contains(localHosts, h) })) {
		return nil
	}
	return fmt.Errorf("%s menunjuk ke %q, bukan komputer ini. Seed menghapus semua data di database itu dan menggantinya dengan fixture. Kalau memang itu yang diinginkan, ulangi dengan --yes", databaseEnv, strings.Join(slices.Compact(hosts), ","))
}

func checkFixture(dir, profile string) error {
	if !profileRe.MatchString(profile) {
		return fmt.Errorf("profil %q tidak valid. Pakai huruf kecil, angka, atau strip (format ^[a-z0-9-]+$), contoh bka, wbn, atau mbma", profile)
	}
	path := filepath.Join(dir, profile+".sql.gz")
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("fixture tidak ada: %s", path)
	}
	return nil
}

// openFixture opens a gzipped fixture; the caller closes the returned file.
func openFixture(path string) (*os.File, *gzip.Reader, error) {
	f, err := os.Open(path) //nolint:gosec // path is dir + a profile checked against ^[a-z0-9-]+$
	if err != nil {
		return nil, nil, err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("buka %s: %w", path, err)
	}
	return f, gz, nil
}

// loadFile loads the fixture after its header profile is confirmed to be the requested one.
func loadFile(ctx context.Context, pool *pgxpool.Pool, path, profile string, now time.Time, out io.Writer) (seed.Header, error) {
	f, gz, err := openFixture(path)
	if err != nil {
		return seed.Header{}, err
	}
	hdr, err := seed.ReadHeader(gz)
	_ = f.Close()
	if err != nil {
		return seed.Header{}, fmt.Errorf("fixture %s: %w", path, err)
	}
	if hdr.Profile != profile {
		return seed.Header{}, fmt.Errorf("fixture %s berisi profil %q, padahal diminta %q. Tidak ada yang diubah", path, hdr.Profile, profile)
	}
	f, gz, err = openFixture(path)
	if err != nil {
		return seed.Header{}, err
	}
	defer func() { _ = f.Close() }()
	h, err := seed.Load(ctx, pool, gz, now)
	if errors.Is(err, seed.ErrAnalyze) {
		// data is already committed: only the planner statistics are missing
		_, _ = fmt.Fprintf(out, "Peringatan: data sudah dimuat, tapi %v. Jalankan ANALYZE nanti.\n", err)
		return h, nil
	}
	if err != nil {
		return h, fmt.Errorf("seed gagal, database tidak berubah: %w", err)
	}
	return h, nil
}
