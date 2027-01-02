// Command fmsctl is the operations tool: `fmsctl migrate up|status`, `fmsctl site add|list`, `fmsctl seed` and `fmsctl health [ingest]`.
// DATABASE_URL is a superuser here; the api and the worker only take its host and database.
package main

import (
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/site"
	"github.com/perspective-team/fms-be/internal/siteconfig"
)

const (
	usage = "pemakaian: fmsctl migrate up|status, fmsctl site list, fmsctl site add bka|wbn|mbma [--no-seed] [opsi seed], " +
		"fmsctl seed --profile bka|wbn|mbma [--dir db/fixtures] [--now RFC3339] [--yes], atau fmsctl health [ingest]"
	databaseEnv    = "DATABASE_URL"
	siteEnv        = "FMS_SITE"
	redisEnv       = "REDIS_URL"
	redisTimeout   = 10 * time.Second
	commandTimeout = 30 * time.Minute // a restored database gets its telemetry rewritten as a hypertable
	healthTimeout  = 4 * time.Second  // each probe of the api takes at most 1.5 s
	healthURL      = "http://127.0.0.1:4000/api/health"
	ingestURL      = "http://127.0.0.1:3210/health" // the port inside the container of deploy/compose.yml
)

// localHosts are the database hosts seed accepts without --yes: this laptop and the compose service name.
var localHosts = []string{"127.0.0.1", "localhost", "::1", "db"}

var (
	errUsage  = errors.New(usage)
	errBadURL = errors.New(databaseEnv + " tidak valid. Periksa isinya di .env")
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

// run needs only DATABASE_URL and the FMS_DB_PASSWORD_* of the accounts (seed also reads the optional FMS_SITE, REDIS_URL,
// DEVELOPER_PASSWORD, SEED_GPS_UNITS and GPS_ONLY_SITES), so it works without the other server settings.
func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if slices.Equal(args, []string{"health"}) {
		return checkHealth(ctx, healthURL)
	}
	if slices.Equal(args, []string{"health", "ingest"}) {
		return checkHealth(ctx, ingestURL)
	}
	if len(args) > 0 && args[0] == "seed" {
		return runSeed(ctx, args[1:], getenv, out)
	}
	if len(args) > 1 && args[0] == "site" && args[1] == "add" {
		return runSiteAdd(ctx, args[2:], getenv, out)
	}
	cmd := strings.Join(args, " ")
	if !slices.Contains([]string{"migrate up", "migrate status", "site list"}, cmd) {
		return errUsage
	}
	dbURL, err := databaseURL(getenv, "migrate")
	if err != nil {
		return err
	}
	switch cmd {
	case "migrate up":
		if err := createDatabase(ctx, dbURL, out); err != nil {
			return err
		}
		if err := migrate.Up(ctx, dbURL, passwords(getenv)); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, "migrasi selesai")
		return nil
	case "migrate status":
		_, err = migrate.Status(ctx, dbURL, passwords(getenv), out)
		return err
	default:
		return listSites(ctx, dbURL, out)
	}
}

// checkHealth is the Docker healthcheck of the api and of ingest: the image has no shell and no curl.
func checkHealth(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return fmt.Errorf("health: %w", err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("health: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("health: %s menjawab %d", url, res.StatusCode)
	}
	return nil
}

func passwords(getenv func(string) string) migrate.Passwords {
	return func(account string) (string, error) { return database.Password(getenv, account) }
}

// createDatabase creates the database of DATABASE_URL when the server does not have it yet.
func createDatabase(ctx context.Context, dbURL string, out io.Writer) error {
	cfg, err := pgx.ParseConfig(dbURL)
	if err != nil {
		return errBadURL
	}
	name := cfg.Database
	cfg.Database = "postgres"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("sambung ke Postgres (sudah make infra?): %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return fmt.Errorf("cek database %s: %w", name, err)
	}
	if exists {
		return nil
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return fmt.Errorf("buat database %s: %w", name, err)
	}
	_, _ = fmt.Fprintf(out, "Database %s dibuat\n", name)
	return nil
}

func listSites(ctx context.Context, dbURL string, out io.Writer) error {
	pool, err := database.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	sites, err := site.All(ctx, pool)
	if err != nil {
		return err
	}
	for _, s := range sites {
		state := "aktif"
		if !s.IsActive {
			state = "nonaktif"
		}
		_, _ = fmt.Fprintf(out, "%s\tredis %d\t%s\t%s\n", s.ID, s.RedisDB, state, s.Name)
	}
	return nil
}

// runSiteAdd is `site-db.sh add`: create, migrate and register the site, then seed it when it is empty. Safe to repeat.
func runSiteAdd(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	id, rest := args[0], args[1:]
	withSeed := !slices.Contains(rest, "--no-seed")
	rest = slices.DeleteFunc(slices.Clone(rest), func(a string) bool { return a == "--no-seed" })
	cfg, err := siteconfig.Load(id)
	if err != nil {
		return fmt.Errorf("site %q belum punya profil. Pilihan: bka, wbn, mbma", id)
	}
	seedArgs := append([]string{"--profile", id, "--if-empty"}, rest...)
	if withSeed {
		if _, err := parseSeed(seedArgs); err != nil {
			return err
		}
	}
	dbURL, err := databaseURL(getenv, "site-add SITE="+id)
	if err != nil {
		return err
	}
	if err := createDatabase(ctx, dbURL, out); err != nil {
		return err
	}
	if err := migrate.Up(ctx, dbURL, passwords(getenv)); err != nil {
		return err
	}
	if err := migrate.AddSite(ctx, dbURL, id, cfg.Site.Name, passwords(getenv)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Site %s (%s) siap\n", id, cfg.Site.Name)
	if !withSeed {
		return nil
	}
	// FMS_SITE names the site of the running worker, not the one being added
	return runSeed(ctx, seedArgs, func(k string) string {
		if k == siteEnv {
			return id
		}
		return getenv(k)
	}, out)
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
	if o.profile == "" {
		return fmt.Errorf("site belum dipilih. Contoh: make seed SITE=bka")
	}
	return seedSite(ctx, o, dbURL, getenv, out)
}

func seedSite(ctx context.Context, o seedOptions, dbURL string, getenv func(string) string, out io.Writer) error {
	start := time.Now()
	core, err := openCore(ctx, dbURL, getenv)
	if err != nil {
		return err
	}
	defer core.Close()
	row, err := registered(ctx, core, o.profile)
	if err != nil {
		return err
	}
	// superuser with the schema of the site first: the load switches triggers and foreign keys off
	siteURL, err := database.SchemaURL(dbURL, o.profile)
	if err != nil {
		return err
	}
	pool, err := database.Open(ctx, siteURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if o.ifEmpty {
		has, err := hasData(ctx, dbURL, o.profile)
		if err != nil {
			return fmt.Errorf("cek isi database: %w", err)
		}
		if has {
			_, _ = fmt.Fprintf(out, "Site %s sudah berisi data, seed dilewati. Isi ulang: make seed SITE=%s (data lama hilang).\n", o.profile, o.profile)
			return nil
		}
	}
	// a mistake in .env must show before anything is erased
	gps := seed.Options{GPSOnly: seed.GPSOnly(getenv(seed.GPSOnlyEnv), o.profile)}
	if gps.GPSUnits, err = seed.ParseGPSUnits(getenv(seed.GPSUnitsEnv), o.profile); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Site: %s\n", o.profile)
	if gps.GPSOnly {
		_, _ = fmt.Fprintf(out, "Site khusus GPS: %d unit dari %s, tanpa unit demo dan histori\n", len(gps.GPSUnits), seed.GPSUnitsEnv)
	}
	// outside the transaction of the load: rows of the site name these accounts
	created, skipped, err := seed.Accounts(ctx, core, o.profile, getenv)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Akun baru: %d\n", created)
	for _, s := range skipped {
		_, _ = fmt.Fprintf(out, "Akun %s dilewati: %s. Isi lalu make seed lagi.\n", s.Username, s.Reason)
	}
	h, err := loadFile(ctx, pool, filepath.Join(o.dir, o.profile+".sql.gz"), o.profile, o.now, gps, out)
	if err != nil {
		return err
	}
	counts := make([]string, len(h.Tables))
	for i, t := range h.Tables {
		counts[i] = fmt.Sprintf("%s=%d", strings.TrimPrefix(t, "public."), h.Rows[t])
	}
	if len(gps.GPSUnits) > 0 {
		counts = append(counts, fmt.Sprintf("gps_unit=%d", len(gps.GPSUnits)))
	}
	_, _ = fmt.Fprintf(out, "Data dimuat: %s\n", strings.Join(counts, " "))
	clearRedis(ctx, getenv(redisEnv), row.RedisDB, out)
	_, _ = fmt.Fprintf(out, "Seed selesai dalam %.1f dtk\n", time.Since(start).Seconds())
	return nil
}

// hasData looks as the site account: a superuser must not read objects that account could have replaced.
func hasData(ctx context.Context, dbURL, siteID string) (bool, error) {
	u, err := database.AsRole(dbURL, database.SiteAccount(siteID), siteID)
	if err != nil {
		return false, err
	}
	pool, err := database.Open(ctx, u)
	if err != nil {
		return false, err
	}
	defer pool.Close()
	return seed.HasData(ctx, pool)
}

func openCore(ctx context.Context, dbURL string, getenv func(string) string) (*pgxpool.Pool, error) {
	pw, err := passwords(getenv)(database.CoreAccount)
	if err != nil {
		return nil, err
	}
	u, err := database.CoreURL(dbURL, pw)
	if err != nil {
		return nil, err
	}
	return database.Open(ctx, u)
}

func registered(ctx context.Context, core *pgxpool.Pool, id string) (site.Row, error) {
	all, err := site.All(ctx, core)
	if err != nil {
		return site.Row{}, fmt.Errorf("%w. Sudah make migrate?", err)
	}
	for _, s := range all {
		if s.ID == id {
			return s, nil
		}
	}
	return site.Row{}, fmt.Errorf("site %s belum terdaftar. Jalankan: make site-add SITE=%s", id, id)
}

// clearRedis empties the live state in the Redis number of the site after a load, like the old seed: skipped without
// REDIS_URL, and a Redis problem only warns (the data is already loaded).
func clearRedis(ctx context.Context, url string, number int, out io.Writer) {
	if url == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	rdb, err := redisx.OpenDB(ctx, url, number)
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

// checkSeedTarget stops a seed that would erase a database on another machine, because DATABASE_URL may point at a server.
// It checks the config pgx will really dial (a ?host= parameter overrides the host in the URL, and a list
// of hosts adds fallbacks), without connecting.
func checkSeedTarget(dbURL string, yes bool) error {
	cfg, err := pgconn.ParseConfig(dbURL)
	if err != nil {
		// the pgx error can repeat the connection string, password included, so the cause is dropped on purpose
		return errBadURL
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
func loadFile(ctx context.Context, pool *pgxpool.Pool, path, profile string, now time.Time, opts seed.Options, out io.Writer) (seed.Header, error) {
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
	h, err := seed.LoadWith(ctx, pool, gz, now, opts)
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
