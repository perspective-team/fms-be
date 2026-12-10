package sitemap

// Base map tiles from MBTiles files (M:site-map/tiles.ts): one read-only SQLite handle per id, at most maxOpenTiles open,
// the least recently used one closed first. A file replaced under the same id (an id reused after `make reset`) is
// opened again, so the old file is never read.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	_ "modernc.org/sqlite" // MBTiles is SQLite; pure Go, no cgo (D-P5-10)

	"github.com/perspective-team/fms-be/internal/geo"
)

const (
	// maxOpenTiles is MAX_OPEN.
	maxOpenTiles = 8
	tileTimeout  = 5 * time.Second
	// maxConnsPerFile caps the SQLite connections of one file (database/sql has no limit by default).
	maxConnsPerFile = 4
)

// errDBClosed is database/sql's unexported error of a query on a closed *sql.DB.
const errDBClosed = "sql: database is closed"

type openTiles struct {
	db *sql.DB
	fi os.FileInfo
}

// Tiles reads tiles of the base maps in a folder. Safe for concurrent use.
type Tiles struct {
	store storage
	mu    sync.Mutex
	open  map[string]openTiles
	order []string // least recently used first
	// afterConn runs between conn and the query (tests only: closes the handle in that gap).
	afterConn func()
}

func newTiles(store storage) *Tiles { return &Tiles{store: store, open: map[string]openTiles{}} }

// conn is the handle of id's file, nil when the file is not there (its old handle is closed then).
func (t *Tiles) conn(id string) (*sql.DB, error) {
	fi, err := os.Stat(t.store.tilesFile(id))
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.closeLocked(id)
		return nil, nil //nolint:nilerr // statSync(..., {throwIfNoEntry: false}): no file is no tiles
	}
	if hit, ok := t.open[id]; ok && os.SameFile(hit.fi, fi) && hit.fi.ModTime().Equal(fi.ModTime()) {
		t.touchLocked(id)
		return hit.db, nil
	}
	t.closeLocked(id)
	db, err := openReadOnly(t.store.tilesFile(id))
	if err != nil {
		return nil, err
	}
	t.open[id] = openTiles{db: db, fi: fi}
	t.order = append(t.order, id)
	if len(t.order) > maxOpenTiles {
		t.closeLocked(t.order[0])
	}
	return db, nil
}

func openReadOnly(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("sitemap: path tile: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sitemap: buka tile: %w", err)
	}
	db.SetMaxOpenConns(maxConnsPerFile) // a map screen asks for dozens of tiles at once; at most 8 files open
	return db, nil
}

func (t *Tiles) touchLocked(id string) {
	t.order = slices.DeleteFunc(t.order, func(s string) bool { return s == id })
	t.order = append(t.order, id)
}

// closeLocked closes id's handle; a query running on it finishes first (sql.DB.Close waits).
func (t *Tiles) closeLocked(id string) {
	if hit, ok := t.open[id]; ok {
		_ = hit.db.Close()
		delete(t.open, id)
		t.order = slices.DeleteFunc(t.order, func(s string) bool { return s == id })
	}
}

// Close is closeTiles: drop id's handle (called when the base map is deleted).
func (t *Tiles) Close(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeLocked(id)
}

// Exists is tilesExist: the file is there (404 versus 204); a gone file closes its old handle.
func (t *Tiles) Exists(id string) bool {
	if t.store.hasTiles(id) {
		return true
	}
	t.Close(id)
	return false
}

// Read is readTile: the XYZ tile from the MBTiles file (TMS rows, flipped); nil when the file or the tile is not there.
// The handle is used after conn drops the lock, so an eviction or Close in between closes it under the query: that one
// "database is closed" is retried once on a fresh handle.
func (t *Tiles) Read(ctx context.Context, id string, z, x, y int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, tileTimeout)
	defer cancel()
	for try := 0; ; try++ {
		db, err := t.conn(id)
		if err != nil || db == nil {
			return nil, err
		}
		if t.afterConn != nil {
			t.afterConn()
		}
		var data []byte
		err = db.QueryRowContext(ctx, `SELECT tile_data FROM tiles WHERE zoom_level = ? AND tile_column = ? AND tile_row = ?`,
			z, x, geo.TMSRow(z, y)).Scan(&data)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil, nil
		case err != nil && try == 0 && err.Error() == errDBClosed:
			continue
		case err != nil:
			return nil, fmt.Errorf("sitemap: baca tile: %w", err)
		}
		return data, nil
	}
}
