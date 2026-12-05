// Package seed loads a profile fixture (db/fixtures/<profile>.sql.gz, format v1 from tools/seeddump)
// into the database in one transaction, moving its dates forward by whole days to the current time.
package seed

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/realtime"
)

// Header is the `-- key=value` block at the top of a fixture.
type Header struct {
	Version, Profile, Shift, Source string
	Anchor                          time.Time
	Tables                          []string
	Rows                            map[string]int64
}

const (
	formatVersion = "v1"
	day           = 24 * time.Hour
	// Header `shift` values: days moves every date by whole days to now, none loads the dates as dumped.
	shiftDays = "days"
	shiftNone = "none"
	// telemetry is never in a fixture but references unit, so it is emptied with the others, like the old truncateAll.
	telemetryTable = "public.telemetry"
	// auth_session (fms-be only) is never in a fixture: a reseed logs everyone out, so no token outlives the rows it
	// names (operator_session ids restart at 1).
	authSessionTable = "public.auth_session"
	// Same as the old seed (bcryptjs cost 10) and its password rules (data/master/users.json, seed/user.ts).
	developerBcryptCost = 10
	developerEnv        = "DEVELOPER_PASSWORD"
	developerMinLength  = 12
	developerMaxBytes   = 72
)

// ErrAnalyze means Load committed the data but the ANALYZE afterwards failed; the database is NOT unchanged.
var ErrAnalyze = errors.New("ANALYZE sesudah seed gagal")

var (
	tableRe  = regexp.MustCompile(`^public\.[a-z_][a-z0-9_]*$`)
	copyRe   = regexp.MustCompile(`^COPY (public\.[a-z_][a-z0-9_]*) \(("?[a-z_][a-z0-9_]*"?(?:, "?[a-z_][a-z0-9_]*"?)*)\) FROM stdin;$`)
	setvalRe = regexp.MustCompile(`^SELECT pg_catalog\.setval\('public\.[a-z_][a-z0-9_]*', \d+, (?:true|false)\);$`)
	// pg_dump session settings and psql meta-commands: skipped, a non-local SET would leak into the pool.
	skipPrefixes = []string{"--", "SET ", "SELECT pg_catalog.set_config(", `\restrict `, `\unrestrict `}
	forbidden    = []string{"public.spatial_ref_sys", "public.schema_migrations", telemetryTable, authSessionTable}
)

// ShiftDays is the whole number of days from anchor to now, 0 when now is before anchor.
func ShiftDays(anchor, now time.Time) int {
	d := now.Sub(anchor)
	if d < 0 {
		return 0
	}
	return int(d / day)
}

// ReadHeader parses only the header of a fixture stream, so a caller can check it before Load.
func ReadHeader(r io.Reader) (Header, error) { return readHeader(bufio.NewReader(r)) }

func readHeader(br *bufio.Reader) (Header, error) {
	kv := map[string]string{}
	for {
		line, err := br.ReadString('\n')
		line = strings.TrimSuffix(line, "\n")
		if line == "--" {
			break
		}
		k, v, ok := strings.Cut(strings.TrimPrefix(line, "-- "), "=")
		if !ok || !strings.HasPrefix(line, "-- ") {
			return Header{}, fmt.Errorf("header fixture rusak di baris %q", line)
		}
		kv[k] = v
		if err != nil {
			return Header{}, fmt.Errorf("header fixture tidak lengkap: %w", err)
		}
	}
	h := Header{Version: kv["fms-fixture"], Profile: kv["profile"], Shift: kv["shift"], Source: kv["source"], Rows: map[string]int64{}}
	if h.Version != formatVersion {
		return h, fmt.Errorf("format fixture %q tidak didukung, harus %s", h.Version, formatVersion)
	}
	anchor, err := time.Parse(time.RFC3339, kv["anchor"])
	if err != nil {
		return h, fmt.Errorf("anchor fixture tidak valid: %w", err)
	}
	h.Anchor = anchor
	if h.Shift != shiftDays && h.Shift != shiftNone {
		return h, fmt.Errorf("shift fixture %q tidak dikenal", h.Shift)
	}
	return h, parseTables(&h, kv["tables"], kv["rows"])
}

func parseTables(h *Header, tables, rows string) error {
	h.Tables = strings.Split(tables, ",")
	for _, t := range h.Tables {
		if !tableRe.MatchString(t) || slices.Contains(forbidden, t) || strings.HasPrefix(t, "public.river_") {
			return fmt.Errorf("tabel %q tidak boleh ada di fixture", t)
		}
	}
	for _, p := range strings.Split(rows, ",") {
		t, n, _ := strings.Cut(p, ":")
		c, err := strconv.ParseInt(n, 10, 64)
		if err != nil || !slices.Contains(h.Tables, t) {
			return fmt.Errorf("rows fixture rusak di %q", p)
		}
		h.Rows[t] = c
	}
	if len(h.Rows) != len(h.Tables) {
		return errors.New("rows fixture tidak mencakup semua tabel atau ada tabel dobel")
	}
	return nil
}

type block struct{ table, cols, temp string }

// Load replaces the data of every table in the fixture header with the fixture rows (r is the gunzipped
// stream). Unless the header says shift=none, dates move forward by ShiftDays(anchor, now) (controller ruling:
// both bka and wbn fixtures say shift=days). One transaction: any error leaves the database as it was.
func Load(ctx context.Context, pool *pgxpool.Pool, r io.Reader, now time.Time) (Header, error) {
	br := bufio.NewReader(r)
	h, err := readHeader(br)
	if err != nil {
		return h, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return h, fmt.Errorf("mulai transaksi seed: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// replica: FK and user triggers off, so the circular FKs (role/app_user, route/fleet) load in dump order.
	setup := []string{
		"SET LOCAL TimeZone = 'UTC'",
		"SET LOCAL session_replication_role = replica",
		"TRUNCATE " + strings.Join(append(slices.Clone(h.Tables), telemetryTable, authSessionTable), ", ") + " RESTART IDENTITY",
	}
	for _, s := range setup {
		if _, err := tx.Exec(ctx, s); err != nil {
			return h, fmt.Errorf("siapkan seed (%s): %w", s, err)
		}
	}
	blocks, setvals, err := copyBlocks(ctx, tx, br, h)
	if err != nil {
		return h, err
	}
	days := ShiftDays(h.Anchor, now)
	if h.Shift == shiftNone {
		days = 0
	}
	if err := shiftDates(ctx, tx, blocks, days); err != nil {
		return h, err
	}
	for _, b := range blocks {
		q := "INSERT INTO " + b.table + " (" + b.cols + ") OVERRIDING SYSTEM VALUE SELECT " + b.cols + " FROM " + b.temp
		if _, err := tx.Exec(ctx, q); err != nil {
			return h, fmt.Errorf("isi %s: %w", b.table, err)
		}
	}
	for _, s := range setvals {
		if _, err := tx.Exec(ctx, s); err != nil {
			return h, fmt.Errorf("setval: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return h, fmt.Errorf("commit seed: %w", err)
	}
	// planner statistics for the new data, like the old seed
	if _, err := pool.Exec(ctx, "ANALYZE"); err != nil {
		return h, fmt.Errorf("%w: %w", ErrAnalyze, err)
	}
	return h, nil
}

// copyBlocks streams every COPY block into its own temp table and returns the blocks and setval lines.
func copyBlocks(ctx context.Context, tx pgx.Tx, br *bufio.Reader, h Header) ([]block, []string, error) {
	var blocks []block
	var setvals []string
	seen := map[string]bool{}
	for {
		line, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, nil, fmt.Errorf("baca fixture: %w", err)
		}
		line = strings.TrimSuffix(line, "\n")
		m := copyRe.FindStringSubmatch(line)
		switch {
		case line == "" || slices.ContainsFunc(skipPrefixes, func(p string) bool { return strings.HasPrefix(line, p) }):
		case setvalRe.MatchString(line):
			setvals = append(setvals, line)
		case m != nil:
			if !slices.Contains(h.Tables, m[1]) || seen[m[1]] {
				return nil, nil, fmt.Errorf("COPY %s tidak ada di header atau dobel", m[1])
			}
			seen[m[1]] = true
			b := block{table: m[1], cols: m[2], temp: "seed_" + strconv.Itoa(len(blocks))}
			if err := copyBlock(ctx, tx, br, b, h.Rows[b.table]); err != nil {
				return nil, nil, err
			}
			blocks = append(blocks, b)
		default:
			return nil, nil, fmt.Errorf("baris fixture tidak dikenal: %.80q", line)
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if len(seen) != len(h.Tables) {
		return nil, nil, fmt.Errorf("fixture berisi %d blok COPY, header menyebut %d tabel", len(seen), len(h.Tables))
	}
	return blocks, setvals, nil
}

func copyBlock(ctx context.Context, tx pgx.Tx, br *bufio.Reader, b block, want int64) error {
	// shortcut: one block is buffered whole (largest ~20 MB); stream through io.Pipe if fixtures grow a lot.
	var buf bytes.Buffer
	for {
		line, err := br.ReadString('\n')
		if line == "\\.\n" || line == "\\." {
			break
		}
		if err != nil {
			return fmt.Errorf("blok COPY %s tidak ditutup: %w", b.table, err)
		}
		buf.WriteString(line)
	}
	if _, err := tx.Exec(ctx, "CREATE TEMP TABLE "+b.temp+" (LIKE "+b.table+") ON COMMIT DROP"); err != nil {
		return fmt.Errorf("temp %s: %w", b.table, err)
	}
	tag, err := tx.Conn().PgConn().CopyFrom(ctx, &buf, "COPY "+b.temp+" ("+b.cols+") FROM STDIN")
	if err != nil {
		return fmt.Errorf("COPY %s: %w", b.table, err)
	}
	if tag.RowsAffected() != want {
		return fmt.Errorf("%s: %d baris, header %d", b.table, tag.RowsAffected(), want)
	}
	return nil
}

// shiftDates moves every timestamp and date column by whole days. Rows move in the temp tables,
// so unique keys in the real tables never collide halfway.
func shiftDates(ctx context.Context, tx pgx.Tx, blocks []block, days int) error {
	if days == 0 {
		return nil
	}
	names := make([]string, len(blocks))
	for i, b := range blocks {
		names[i] = strings.TrimPrefix(b.table, "public.")
	}
	rows, err := tx.Query(ctx, `SELECT table_name, column_name, data_type FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = ANY($1)
		AND data_type IN ('timestamp with time zone', 'timestamp without time zone', 'date')
		ORDER BY table_name, ordinal_position`, names)
	if err != nil {
		return fmt.Errorf("kolom tanggal: %w", err)
	}
	sets := map[string][]string{}
	var table, col, typ string
	_, err = pgx.ForEachRow(rows, []any{&table, &col, &typ}, func() error {
		c := pgx.Identifier{col}.Sanitize()
		if typ == "date" {
			sets[table] = append(sets[table], c+" = "+c+" + $1::int")
		} else {
			sets[table] = append(sets[table], c+" = "+c+" + make_interval(days => $1::int)")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("kolom tanggal: %w", err)
	}
	for i, b := range blocks {
		if s := sets[names[i]]; len(s) > 0 {
			if _, err := tx.Exec(ctx, "UPDATE "+b.temp+" SET "+strings.Join(s, ", "), days); err != nil {
				return fmt.Errorf("geser tanggal %s: %w", b.table, err)
			}
		}
	}
	return nil
}

// DeveloperPasswordProblem is why the old seed would skip the developer account, "" when the password is usable.
func DeveloperPasswordProblem(pw string) string {
	switch {
	case pw == "":
		return developerEnv + " kosong di .env"
	case len(utf16.Encode([]rune(pw))) < developerMinLength: // JS string length, as the old check
		return developerEnv + " minimal " + strconv.Itoa(developerMinLength) + " karakter"
	case len(pw) > developerMaxBytes:
		return developerEnv + " maksimal " + strconv.Itoa(developerMaxBytes) + " byte"
	}
	return ""
}

// UpsertDeveloper creates or updates the developer account with a bcrypt hash of pw, like the old seed.
func UpsertDeveloper(ctx context.Context, pool *pgxpool.Pool, pw string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), developerBcryptCost)
	if err != nil {
		return fmt.Errorf("hash password developer: %w", err)
	}
	return upsertDeveloper(ctx, pool, string(hash))
}

// ClearRedis empties the live state after a seed so the simulator and the worker start from the seeded data, then
// bumps the access and shift schedule versions so the web reloads its caches (old run.ts clearLiveState, same keys
// and the same KEYS live:* scan). The caller only warns on an error, like the old seed.
func ClearRedis(ctx context.Context, rdb redis.Cmdable) error {
	live, err := rdb.Keys(ctx, realtime.KeyLivePattern).Result()
	if err != nil {
		return err
	}
	keys := append([]string{
		realtime.StreamTelemetryRaw, realtime.StreamOps, realtime.KeySimState, realtime.KeySimClock,
		realtime.KeyWorkerState, realtime.KeyShiftSchedule,
	}, live...)
	if err := rdb.Del(ctx, keys...).Err(); err != nil {
		return err
	}
	if err := rdb.Incr(ctx, realtime.KeyAccessVersion).Err(); err != nil {
		return err
	}
	return rdb.Incr(ctx, realtime.KeyShiftScheduleVersion).Err()
}
