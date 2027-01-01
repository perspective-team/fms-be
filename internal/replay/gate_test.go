package replay

import (
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

// TestOtherTablesSkipsAuthSession: the api-only auth_session is not in other_tables, so the golden (made before the
// table existed) still matches a run on the current schema.
func TestOtherTablesSkipsAuthSession(t *testing.T) {
	pool := migratetest.Migrated(t)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	path := filepath.Join(t.TempDir(), "other.tsv")
	if _, err := otherTables(t.Context(), conn.Conn(), path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\nunit\t") || strings.Contains(string(b), "auth_session") {
		t.Fatalf("other_tables:\n%s", b)
	}
}

// TestWorkerCrashed: only a worker that wrote the crash line on fd 4 before it exited counts as crashed.
func TestWorkerCrashed(t *testing.T) {
	for script, want := range map[string]bool{"echo crash >&4; exit 1": true, "exit 1": false} {
		w, err := StartWorker(exec.CommandContext(t.Context(), "sh", "-c", script), 0)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-w.done:
		case <-time.After(10 * time.Second):
			t.Fatal("worker did not exit")
		}
		if w.Alive() == nil {
			t.Fatalf("%q: Alive = nil after exit", script)
		}
		if got := w.Crashed(); got != want {
			t.Errorf("%q: Crashed = %v, want %v", script, got, want)
		}
	}
}

func gzipFile(t *testing.T, path string, body string) {
	t.Helper()
	f, err := os.Create(path) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// writeSnap writes a snapshot folder with one row per table, one event and one Redis key; gz gzips every file
// (<name>.gz, the committed golden layout).
func writeSnap(t *testing.T, gz bool) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, tablesDir), 0o750); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		EventsFile: `{"channel":"evt:ui","payload":"{\"type\":\"cycle\"}"}` + "\n",
		redisFile:  `{"key":"worker:state","value":"{}"}` + "\n",
	}
	for _, c := range Compared {
		files[filepath.Join(tablesDir, c.Table+".tsv")] = "id\n1\n"
	}
	for _, n := range []string{telemetryName, otherName} {
		files[filepath.Join(tablesDir, n+".tsv")] = "x\n1\n"
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if gz {
			gzipFile(t, p+".gz", body)
			continue
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestDiffGzippedGolden: DiffDirs reads <file>.gz when <file> is missing, so a gzipped golden diffs clean against a
// plain run of the same content, and a missing file is still an error.
func TestDiffGzippedGolden(t *testing.T) {
	golden, run := writeSnap(t, true), writeSnap(t, false)
	d := NewDiffer(&AllowList{})
	sum, err := DiffDirs(golden, run, d)
	if err != nil {
		t.Fatal(err)
	}
	if d.Total != 0 || sum.RedisKeys.Old != 1 || len(sum.Events) != 1 || sum.Events[0].Old != 1 {
		t.Errorf("diffs %d %v, summary %+v", d.Total, d.Diffs, sum)
	}
	if err := os.Remove(filepath.Join(golden, EventsFile+".gz")); err != nil {
		t.Fatal(err)
	}
	if _, err := DiffDirs(golden, run, NewDiffer(&AllowList{})); err == nil {
		t.Error("DiffDirs without events file: nil error")
	}
}
