package replay

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	tablesDir     = "tables"
	redisFile     = "redis.ndjson"
	EventsFile    = "events.ndjson"
	telemetryName = "telemetry"
	otherName     = "other_tables"
	dirPerm       = 0o750
	filePerm      = 0o640
	scanCount     = 1000
	// keyUnitStarted is the natural key of the tables of unit periods.
	keyUnitStarted = "unit_id, started_at"
)

// Compared is every table the worker writes, with its natural key (R7). The whole row text is the last
// sort key, so rows that tie on the key still come out in one order.
var Compared = []struct{ Table, Key string }{
	{"unit_state_log", keyUnitStarted},
	{"cycle", "unit_id, dump_end_at"},
	{"overspeed_event", keyUnitStarted},
	{"geofence_event", "unit_id, geofence_id, entered_at"},
	{"refuel_event", "unit_id, ts"},
	{"fuel_hourly", "unit_id, hour_start"},
	{"alert", "type, unit_id, created_at, id"},
	{"alert_activity", "alert_id, ts, id"},
	{"breakdown", "unit_id, reported_at"},
	{"operator_session", "unit_id, login_at"},
	{"dispatch_order", "id"},
	{"dispatch_suggestion", "created_at, id"},
	{"fleet_assignment", keyUnitStarted},
	{"shift_target", "shift_date, shift_code, material_code"},
	{"unit_state_daily", "day_start, unit_id, status, reason_code, operator_id"},
	{"trail_hourly", "hour_start, unit_id, fleet_id, x1, y1, x2, y2"},
	{"weather_log", "started_at"},
	{"audit_log", "id"}, // seeded empty (no DEVELOPER_PASSWORD), so every row is the worker's
}

// telemetryQuery is per unit: row count and SHA-256 of its rows sorted as text.
const telemetryQuery = `SELECT unit_id, count(*) AS rows,
  encode(sha256(convert_to(string_agg(r::text, E'\n' ORDER BY r::text COLLATE "C"), 'UTF8')), 'hex') AS sha256
  FROM telemetry r GROUP BY unit_id ORDER BY unit_id COLLATE "C"`

// KV is one Redis string key and value.
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Snapshot writes <out>/tables/<table>.tsv (column names, then COPY text rows), tables/telemetry.tsv and
// <out>/redis.ndjson. conn must use TimeZone UTC. It returns the row count per table.
func Snapshot(ctx context.Context, conn *pgx.Conn, rdb *redis.Client, out string) (map[string]int, error) {
	dir := filepath.Join(out, tablesDir)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, err
	}
	rows := map[string]int{}
	for _, t := range Compared {
		cols, err := columns(ctx, conn, t.Table)
		if err != nil {
			return nil, err
		}
		q := "SELECT " + strings.Join(cols, ", ") + " FROM " + t.Table + " r ORDER BY " + t.Key + `, r::text COLLATE "C"`
		if rows[t.Table], err = copyTo(ctx, conn, filepath.Join(dir, t.Table+".tsv"), cols, q); err != nil {
			return nil, err
		}
	}
	n, err := copyTo(ctx, conn, filepath.Join(dir, telemetryName+".tsv"), []string{"unit_id", "rows", "sha256"}, telemetryQuery)
	if err != nil {
		return nil, err
	}
	rows[telemetryName] = n
	if rows[otherName], err = otherTables(ctx, conn, filepath.Join(dir, otherName+".tsv")); err != nil {
		return nil, err
	}
	kvs, err := redisValues(ctx, rdb)
	if err != nil {
		return nil, err
	}
	return rows, writeNDJSON(filepath.Join(out, redisFile), kvs)
}

// otherTables is the safety net: row count and SHA-256 of the sorted rows of every other table in schema public
// (River tables, schema_migrations and the api-only auth_session excluded), one line per table. It returns the number
// of tables. auth_session is skipped so the committed golden, made before that table existed, still matches.
func otherTables(ctx context.Context, conn *pgx.Conn, path string) (int, error) {
	skip := []string{telemetryName, "auth_session"}
	for _, t := range Compared {
		skip = append(skip, t.Table)
	}
	r, err := conn.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public'
		AND tablename <> 'schema_migrations' AND tablename NOT LIKE 'river\_%' AND NOT tablename = ANY($1)
		ORDER BY tablename COLLATE "C"`, skip)
	if err != nil {
		return 0, err
	}
	tables, err := pgx.CollectRows(r, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	var b strings.Builder
	b.WriteString("table\trows\tsha256\n")
	for _, t := range tables {
		var n int64
		var sum string
		q := `SELECT count(*), encode(sha256(convert_to(coalesce(string_agg(r::text, E'\n' ORDER BY r::text COLLATE "C"), ''),
			'UTF8')), 'hex') FROM ` + pgx.Identifier{t}.Sanitize() + " r"
		if err := conn.QueryRow(ctx, q).Scan(&n, &sum); err != nil {
			return 0, fmt.Errorf("hash %s: %w", t, err)
		}
		fmt.Fprintf(&b, "%s\t%d\t%s\n", t, n, sum)
	}
	return len(tables), os.WriteFile(path, []byte(b.String()), filePerm)
}

func columns(ctx context.Context, conn *pgx.Conn, table string) ([]string, error) {
	r, err := conn.Query(ctx, `SELECT column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = $1 ORDER BY ordinal_position`, table)
	if err != nil {
		return nil, err
	}
	cols, err := pgx.CollectRows(r, pgx.RowTo[string])
	if err == nil && len(cols) == 0 {
		err = errors.New("tabel " + table + " tidak ada")
	}
	for i, c := range cols {
		cols[i] = pgx.Identifier{c}.Sanitize()
	}
	return cols, err
}

// copyTo writes the header line and COPY text output of q; it returns the number of rows.
func copyTo(ctx context.Context, conn *pgx.Conn, path string, cols []string, q string) (int, error) {
	var buf bytes.Buffer
	header := strings.ReplaceAll(strings.Join(cols, "\t"), `"`, "")
	buf.WriteString(header + "\n")
	tag, err := conn.PgConn().CopyTo(ctx, &buf, "COPY ("+q+") TO STDOUT")
	if err != nil {
		return 0, fmt.Errorf("COPY %s: %w", filepath.Base(path), err)
	}
	return int(tag.RowsAffected()), os.WriteFile(path, buf.Bytes(), filePerm)
}

// redisValues reads live:* plus the worker's other keys, sorted by key.
func redisValues(ctx context.Context, rdb *redis.Client) ([]KV, error) {
	iter := rdb.Scan(ctx, 0, realtime.KeyLivePattern, scanCount).Iterator()
	keys := slices.Collect(iter.Vals(ctx))
	if err := iter.Err(); err != nil {
		return nil, err
	}
	keys = append(keys, realtime.KeyWorkerState, realtime.KeyShiftSchedule, realtime.KeySiteProfileJob)
	slices.Sort(keys)
	keys = slices.Compact(keys)
	var out []KV
	for _, k := range keys {
		v, err := rdb.Get(ctx, k).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("GET %s: %w", k, err)
		}
		out = append(out, KV{k, v})
	}
	return out, nil
}

func writeNDJSON[T any](path string, items []T) error {
	f, err := os.Create(path) //nolint:gosec // output folder given by the developer
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, it := range items {
		if err := enc.Encode(it); err != nil {
			_ = f.Close()
			return err
		}
	}
	return errors.Join(w.Flush(), f.Close())
}

type gzFile struct {
	*gzip.Reader
	f *os.File
}

func (g gzFile) Close() error { return errors.Join(g.Reader.Close(), g.f.Close()) }

// openSnap opens a snapshot file, or <path>.gz when path is missing (the committed golden is gzipped per file).
func openSnap(path string) (io.ReadCloser, error) {
	f, err := os.Open(path) //nolint:gosec // snapshot folder given by the developer
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, gzErr := os.Open(path + ".gz") //nolint:gosec // snapshot folder given by the developer
	if gzErr != nil {
		return nil, err // the error names the plain file
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%s.gz: %w", path, err)
	}
	return gzFile{gz, f}, nil
}

func readSnap(path string) ([]byte, error) {
	f, err := openSnap(path)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(f)
	return b, errors.Join(err, f.Close())
}

// readNDJSON reads a file written by writeNDJSON (or its .gz).
func readNDJSON[T any](path string) ([]T, error) {
	f, err := openSnap(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []T
	dec := json.NewDecoder(bufio.NewReader(f))
	for dec.More() {
		var v T
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, v)
	}
	return out, nil
}
