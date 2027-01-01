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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/database"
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
)

// ErrAnalyze means Load committed the data but the ANALYZE afterwards failed; the database is NOT unchanged.
var ErrAnalyze = errors.New("ANALYZE sesudah seed gagal")

// neverInFixture is emptied by every load all the same.
var neverInFixture = []string{telemetryTable, authSessionTable}

var (
	tableRe  = regexp.MustCompile(`^public\.[a-z_][a-z0-9_]*$`)
	copyRe   = regexp.MustCompile(`^COPY (public\.[a-z_][a-z0-9_]*) \(("?[a-z_][a-z0-9_]*"?(?:, "?[a-z_][a-z0-9_]*"?)*)\) FROM stdin;$`)
	setvalRe = regexp.MustCompile(`^SELECT pg_catalog\.setval\('public\.[a-z_][a-z0-9_]*', \d+, (?:true|false)\);$`)
	// pg_dump session settings and psql meta-commands: skipped, a non-local SET would leak into the pool.
	skipPrefixes = []string{"--", "SET ", "SELECT pg_catalog.set_config(", `\restrict `, `\unrestrict `}
	forbidden    = []string{
		"public.spatial_ref_sys", "public.schema_migrations", telemetryTable, authSessionTable,
		// views on schema core: accounts and roles are never replaced by a seed
		"public.app_user", "public.role", "public.role_access",
	}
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
// stream). A fixture says `public.<table>`; the rows go to the first schema of the search path, the schema of the site.
// pool must be a superuser, only to switch session_replication_role; the load itself runs as the site account, so nothing
// that account put in its schema ever runs with superuser rights. Unless the header says shift=none, dates move forward by ShiftDays(anchor, now) (controller ruling:
// both bka and wbn fixtures say shift=days). One transaction: any error leaves the database as it was.
func Load(ctx context.Context, pool *pgxpool.Pool, r io.Reader, now time.Time) (Header, error) {
	return LoadWith(ctx, pool, r, now, Options{})
}

// Options changes what a load puts in the site.
type Options struct {
	// GPSUnits are added to the units of the fixture (SEED_GPS_UNITS).
	GPSUnits []GPSUnit
	// GPSOnly leaves the demo units and everything they did out (GPS_ONLY_SITES), see gpsOnlyRows.
	GPSOnly bool
}

// LoadWith is Load with options. Header.Rows then holds the rows that really went in, without the GPS units.
func LoadWith(ctx context.Context, pool *pgxpool.Pool, r io.Reader, now time.Time, o Options) (Header, error) {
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
	// replica: FK and user triggers off, so the circular FKs (route/fleet) load in dump order.
	setup := []string{
		"SET LOCAL TimeZone = 'UTC'",
		"SET LOCAL session_replication_role = replica",
		"SELECT pg_catalog.set_config('role', '" + database.SiteAccount("") + "' || pg_catalog.current_schema(), true)",
		"TRUNCATE " + truncated(h.Tables) + " RESTART IDENTITY",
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
	if err := fillTables(ctx, tx, blocks, setvals, h, o.GPSOnly); err != nil {
		return h, err
	}
	if err := addGPS(ctx, tx, o); err != nil {
		return h, err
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

// fillTables moves the rows from the temp tables to the real ones and sets the sequences. For a GPS-only site a table
// that stays empty keeps its sequence at the start, and h.Rows gets the number of rows that went in.
func fillTables(ctx context.Context, tx pgx.Tx, blocks []block, setvals []string, h Header, gpsOnly bool) error {
	skipped := map[string]bool{}
	for _, b := range blocks {
		where := ""
		if gpsOnly {
			cond, ok := gpsOnlyRows[local(b.table)]
			if !ok {
				skipped[local(b.table)+"_id_seq"] = true
				h.Rows[b.table] = 0
				continue
			}
			where = " WHERE " + strings.ReplaceAll(cond, "{temp}", b.temp)
		}
		q := "INSERT INTO " + local(b.table) + " (" + b.cols + ") OVERRIDING SYSTEM VALUE SELECT " + b.cols + " FROM " + b.temp + where
		tag, err := tx.Exec(ctx, q)
		if err != nil {
			return fmt.Errorf("isi %s: %w", b.table, err)
		}
		h.Rows[b.table] = tag.RowsAffected()
	}
	for _, s := range setvals {
		if skipped[setvalSequence(s)] {
			continue
		}
		if _, err := tx.Exec(ctx, s); err != nil {
			return fmt.Errorf("setval: %w", err)
		}
	}
	return nil
}

// setvalSequence is the sequence name of a setval line of copyBlocks: the text between the first quotes.
func setvalSequence(line string) string {
	_, rest, _ := strings.Cut(line, "'")
	name, _, _ := strings.Cut(rest, "'")
	return name
}

// truncated lists every table a load empties: those of the fixture plus the ones no fixture holds but that name its rows.
func truncated(tables []string) string {
	all := make([]string, 0, len(tables)+len(neverInFixture))
	for _, t := range slices.Concat(tables, neverInFixture) {
		if n := local(t); !slices.Contains(all, n) {
			all = append(all, n)
		}
	}
	return strings.Join(all, ", ")
}

// local is the table name without the `public.` of the fixture format.
func local(table string) string { return strings.TrimPrefix(table, "public.") }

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
			setvals = append(setvals, strings.Replace(line, "'public.", "'", 1))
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
	if _, err := tx.Exec(ctx, "CREATE TEMP TABLE "+b.temp+" (LIKE "+local(b.table)+") ON COMMIT DROP"); err != nil {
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
		names[i] = local(b.table)
	}
	rows, err := tx.Query(ctx, `SELECT table_name, column_name, data_type FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = ANY($1)
		AND data_type IN ('timestamp with time zone', 'timestamp without time zone', 'date')
		AND (table_name, column_name) <> ('haul_plan', 'month') -- a calendar month, always its first day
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

// ClearRedis empties the live state after a seed so the simulator and the worker start from the seeded data, then
// bumps the shift schedule version so the web reloads its cache (old live-state.ts, same keys and the same KEYS live:*
// scan). rdb is the Redis number of the site. The caller only warns on an error, like the old seed.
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
	return rdb.Incr(ctx, realtime.KeyShiftScheduleVersion).Err()
}
