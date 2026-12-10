package sitemap

// The base map folder (M:site-map/site-map.storage.ts): upload parts, the merged source file and the tiles. Every path
// is built from the server's id (BM-0001), never from the user's file name; the same layout as mapconv's sourcePath.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"syscall"

	"github.com/perspective-team/fms-be/internal/geo"
)

const (
	dirPerm  = 0o755
	filePerm = 0o644
)

var partNameRe = regexp.MustCompile(`^part-(\d+)$`)

// storage is the base map folder (SITE_MAPS_DIR).
type storage struct{ dir string }

func (s storage) uploads() string { return filepath.Join(s.dir, "uploads") }

// sourceFile is uploads/<id>.pdf or uploads/<id>.tif.
func (s storage) sourceFile(id, kind string) string {
	ext := "tif"
	if kind == geo.MapFilePDF {
		ext = "pdf"
	}
	return filepath.Join(s.uploads(), id+"."+ext)
}

func (s storage) partsDir(id string) string { return filepath.Join(s.uploads(), id) }

func (s storage) partFile(id string, n int) string {
	return filepath.Join(s.partsDir(id), "part-"+strconv.Itoa(n))
}

// tilesFile is tiles/<id>.mbtiles.
func (s storage) tilesFile(id string) string { return filepath.Join(s.dir, "tiles", id+".mbtiles") }

// hasTiles is existsSync(tilesFile(id)).
func (s storage) hasTiles(id string) bool {
	_, err := os.Stat(s.tilesFile(id))
	return err == nil
}

// freeBytes is the free space of the folder's volume for an unprivileged user; the folder is made first.
func (s storage) freeBytes() (uint64, error) {
	if err := os.MkdirAll(s.dir, dirPerm); err != nil {
		return 0, fmt.Errorf("sitemap: buat folder peta: %w", err)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.dir, &st); err != nil {
		return 0, fmt.Errorf("sitemap: statfs: %w", err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil //nolint:unconvert,gosec // field types differ between darwin and linux
}

// writePart writes (or overwrites) part n.
func (s storage) writePart(id string, n int, body []byte) error {
	if err := os.MkdirAll(s.partsDir(id), dirPerm); err != nil {
		return fmt.Errorf("sitemap: buat folder potongan: %w", err)
	}
	if err := os.WriteFile(s.partFile(id, n), body, filePerm); err != nil {
		return fmt.Errorf("sitemap: tulis potongan: %w", err)
	}
	return nil
}

// receivedParts is the numbers of the parts on disk, ascending; a missing folder is none.
func (s storage) receivedParts(id string) []int {
	entries, _ := os.ReadDir(s.partsDir(id)) //nolint:errcheck // readdir().catch(() => []): any error is no parts
	got := []int{}
	for _, e := range entries {
		if m := partNameRe.FindStringSubmatch(e.Name()); m != nil {
			n, err := strconv.Atoi(m[1])
			if err == nil {
				got = append(got, n)
			}
		}
	}
	slices.Sort(got)
	return got
}

// mergeParts joins parts 1..total, in order and streamed, into the source file and returns its size.
func (s storage) mergeParts(id string, total int, kind string) (int64, error) {
	out, err := os.Create(s.sourceFile(id, kind))
	if err != nil {
		return 0, fmt.Errorf("sitemap: buat file sumber: %w", err)
	}
	for n := 1; n <= total; n++ {
		if err := appendFile(out, s.partFile(id, n)); err != nil {
			_ = out.Close()
			return 0, err
		}
	}
	if err := out.Close(); err != nil {
		return 0, fmt.Errorf("sitemap: tutup file sumber: %w", err)
	}
	st, err := os.Stat(s.sourceFile(id, kind))
	if err != nil {
		return 0, fmt.Errorf("sitemap: stat file sumber: %w", err)
	}
	return st.Size(), nil
}

func appendFile(out *os.File, path string) error {
	in, err := os.Open(path) //nolint:gosec // path is built from the server's id and a part number
	if err != nil {
		return fmt.Errorf("sitemap: buka potongan: %w", err)
	}
	defer func() { _ = in.Close() }()
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("sitemap: gabung potongan: %w", err)
	}
	return nil
}

// isNoSpace is the old `err.code === 'ENOSPC'`.
func isNoSpace(err error) bool { return errors.Is(err, syscall.ENOSPC) }

func (s storage) removeParts(id string) error {
	if err := os.RemoveAll(s.partsDir(id)); err != nil {
		return fmt.Errorf("sitemap: hapus potongan: %w", err)
	}
	return nil
}

// removeAll deletes every file of id: parts, both source kinds, tiles (rm force: a missing file is fine).
func (s storage) removeAll(id string) error {
	errs := []error{s.removeParts(id)}
	for _, p := range []string{s.sourceFile(id, geo.MapFilePDF), s.sourceFile(id, geo.MapFileTIFF), s.tilesFile(id)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("sitemap: hapus %s: %w", filepath.Base(p), err))
		}
	}
	return errors.Join(errs...)
}
