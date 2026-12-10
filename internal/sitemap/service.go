// Package sitemap is the base map of the Site Editor and of every map screen (M:site-map/basemap.*, tiles.ts,
// site-map.storage.ts): a GeoPDF or GeoTIFF is uploaded in 8 MiB parts, queued on mapconv:jobs for the mapconv service
// (the old container, D-P5-10), and once converted its MBTiles tiles are served to the control room and the tablet.
package sitemap

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// Limits of the upload (basemap.schema.ts).
const (
	// MaxBasemapBytes is MAX_BASEMAP_BYTES (1 GiB).
	MaxBasemapBytes = 1 << 30
	// PartSize is PART_SIZE (8 MiB, under the old Next proxy body limit).
	PartSize = 8 << 20
	// freeFactor: the source file, the tiles and the parts need about three times the file.
	freeFactor = 3
	// sniffBytes: sniffMapFile needs the first bytes; a shorter part 1 cannot be a map.
	sniffBytes = 8
	// afterCommitTimeout is afterCommit's `ms`: the rows are saved, Redis may hold the request for 1 s at most.
	afterCommitTimeout = time.Second
	txTimeout          = 10 * time.Second
	// completeTxTimeout covers joining up to 1 GiB of parts inside the transaction (the row lock keeps a second
	// complete of the same id waiting); with 10 s a slow disk left the upload stuck uploading behind a 500.
	completeTxTimeout = 10 * time.Minute
)

// Statuses (S:site-map.ts BasemapStatus) and the audit actions.
const (
	StatusUploading  = "uploading"
	StatusQueued     = "queued"
	StatusProcessing = "processing"
	StatusReady      = "ready"
	StatusFailed     = "failed"

	codeMissingFile = "MISSING_FILE"

	auditUpload     = "basemap.upload"
	auditActivate   = "basemap.activate"
	auditDeactivate = "basemap.deactivate"
	auditDelete     = "basemap.delete"
)

// siteBounds is site-meta.json bounds of the bka profile; the wbn file has the same box at old dev 09a6923.
// shortcut: one fixed box for both profiles (old read the active profile's file), when a profile gets its own box
// read it from the embedded site data.
var siteBounds = [4]float64{116.82, -0.64, 116.877496, -0.597268}

var (
	pdfNameRe  = regexp.MustCompile(`(?i)\.pdf$`)
	tiffNameRe = regexp.MustCompile(`(?i)\.tiff?$`)
)

// Overlay is one visible design overlay of GET /api/site/map (OverlayFeatureCollection, S:site-map.ts).
type Overlay struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Data json.RawMessage `json:"data"`
}

// Overlays gives the visible design overlays (old overlayRepo.visible()); C4b's overlay service fills it.
type Overlays interface {
	Visible(ctx context.Context) ([]Overlay, error)
}

// NoOverlays is an Overlays without any overlay.
type NoOverlays struct{}

// Visible returns none.
func (NoOverlays) Visible(context.Context) ([]Overlay, error) { return []Overlay{}, nil }

// Service is the base map logic. Safe for concurrent use; one per process (it holds the open tile files).
type Service struct {
	pool     *pgxpool.Pool
	rdb      redis.Cmdable
	store    storage
	tiles    *Tiles
	overlays Overlays
}

// NewService returns the service on the base map folder dir (SITE_MAPS_DIR).
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, dir string, overlays Overlays) *Service {
	st := storage{dir: dir}
	return &Service{pool: pool, rdb: rdb, store: st, tiles: newTiles(st), overlays: overlays}
}

// Tiles is the tile reader of the service's folder.
func (s *Service) Tiles() *Tiles { return s.tiles }

// ErrorMessage is errorMessage: the text and advice of a failed conversion code, nil for none.
// shortcut: an unknown code gives null where the old switch gave undefined (key left out); mapconv writes only these.
func ErrorMessage(ctx context.Context, code *string) *string {
	if code == nil {
		return nil
	}
	msg, ok := map[string]string{
		"NO_GEOREF":        "PDF/TIFF ini tidak punya koordinat. Export ulang dari software drone/GIS sebagai GeoPDF atau GeoTIFF.",
		"AREA_TOO_LARGE":   "Area peta lebih dari 50 km persegi. Potong peta ke area site saja.",
		"OUT_OF_REGION":    "Koordinat peta di luar Indonesia. Cek sistem koordinat saat export.",
		"UNREADABLE":       "File tidak bisa dibaca. Simpan ulang lalu upload lagi.",
		"TIMEOUT":          "Proses terlalu lama (lebih dari 15 menit). Perkecil resolusi peta lalu upload lagi.",
		"INTERRUPTED":      "Proses terhenti karena server restart. Upload ulang file ini.",
		codeMissingFile:    "File peta hilang dari server. Upload ulang file ini.",
		"DISK_FULL":        "Ruang penyimpanan server tidak cukup. Hapus peta lama atau hubungi admin.",
		"UPLOAD_ABANDONED": "Upload tidak selesai dalam 24 jam. Upload ulang file ini.",
	}[*code]
	if !ok {
		return nil
	}
	t := i18n.Tr(ctx, msg)
	return &t
}

func diskFull(ctx context.Context) *apperr.Error {
	code := "DISK_FULL"
	return apperr.New(apperr.CodeDiskFull, *ErrorMessage(ctx, &code), nil)
}

func fileType(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodeFileType, i18n.Tr(ctx, "File harus PDF atau GeoTIFF. Pilih file peta yang benar lalu upload lagi."), nil)
}

func uploadClosed(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodeUploadClosed, i18n.Tr(ctx, "Upload peta ini sudah selesai. Muat ulang halaman."), nil)
}

func partTooBig(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodePartTooBig, i18n.Tr(ctx, "Potongan file lebih dari 8 MB."), nil)
}

func notFound(ctx context.Context) *apperr.Error {
	return apperr.NotFound(ctx, i18n.Tr(ctx, "Peta dasar"))
}

func (s *Service) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return s.txFor(ctx, txTimeout, fn)
}

func (s *Service) txFor(ctx context.Context, d time.Duration, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// afterCommit is afterCommit: run fn after the commit, wait 1 s at most and only log a failure (the data is saved). It
// runs on a context the client cannot cancel (a GET list writes too).
func afterCommit(ctx context.Context, what string, fn func(ctx context.Context) error) {
	_, err := redisx.Race(context.WithoutCancel(ctx), afterCommitTimeout, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, fn(ctx)
	})
	if err != nil {
		slog.WarnContext(ctx, what+" gagal, data sudah tersimpan", "err", err)
	}
}

// announce is announce(): site_changed with kind and id (id "" leaves it out) on ui:events, after the commit.
func (s *Service) announce(ctx context.Context, kind, id string) {
	data := realtime.SiteChanged{Kind: kind}
	if id != "" {
		data.ID = &id
	}
	afterCommit(ctx, "kabar peta dasar", func(ctx context.Context) error {
		return realtime.Publish(ctx, s.rdb, realtime.Event{Type: realtime.EventSiteChanged, Data: data}, "")
	})
}

// CreateInput is createBasemapSchema after parsing.
type CreateInput struct {
	Name, FileName string
	Bytes          int64
	Kind           string // "" when not sent
}

// Upload is the answer of createUpload.
type Upload struct {
	ID         string
	PartsTotal int
}

func kindFromName(name string) string {
	switch {
	case pdfNameRe.MatchString(name):
		return geo.MapFilePDF
	case tiffNameRe.MatchString(name):
		return geo.MapFileTIFF
	}
	return ""
}

// CreateUpload is createUpload: checks size, kind and free space, then the row (before any file is written: mapconv
// deletes files that have no row).
func (s *Service) CreateUpload(ctx context.Context, in CreateInput, actor string) (Upload, error) {
	if in.Bytes > MaxBasemapBytes {
		return Upload{}, apperr.New(apperr.CodeFileTooBig, i18n.Tr(ctx, "File lebih dari 1 GB. Perkecil resolusi peta lalu upload lagi."), nil)
	}
	kind := in.Kind
	if kind == "" {
		kind = kindFromName(in.FileName)
	}
	if kind == "" {
		return Upload{}, fileType(ctx)
	}
	free, err := s.store.freeBytes()
	if err != nil {
		return Upload{}, err
	}
	if free < uint64(freeFactor*in.Bytes) { //nolint:gosec // bytes is positive (schema) and at most 1 GiB here
		return Upload{}, diskFull(ctx)
	}
	parts := int(math.Ceil(float64(in.Bytes) / PartSize))
	id, err := insertUpload(ctx, s.pool, uploadWrite{
		name: in.Name, sourceName: in.FileName, sourceKind: kind, bytes: in.Bytes, partsTotal: int32(parts), actor: actor, //nolint:gosec // at most 128
	})
	if err != nil {
		return Upload{}, err
	}
	return Upload{ID: id, PartsTotal: parts}, nil
}

// PutPart is putPart: store part n (a resend overwrites it); part 1 must start like a PDF or TIFF of the row's kind.
func (s *Service) PutPart(ctx context.Context, id string, n int, body []byte) ([]int, error) {
	row, err := find(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, notFound(ctx)
	}
	if row.Status != StatusUploading {
		return nil, uploadClosed(ctx)
	}
	if n < 1 || n > int(row.PartsTotal) {
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Nomor potongan file tidak valid."))
	}
	if len(body) > PartSize {
		return nil, partTooBig(ctx)
	}
	if n == 1 && (len(body) < sniffBytes || geo.SniffMapFile(body[:sniffBytes]) != row.SourceKind) {
		return nil, fileType(ctx)
	}
	if err := s.store.writePart(id, n, body); err != nil {
		return nil, err
	}
	return s.store.receivedParts(id), nil
}

// CompleteUpload is completeUpload: join the parts, check the size, queue the conversion. The XADD runs after the
// commit (before it mapconv could see the row still uploading and skip the job); a lost XADD is fine, mapconv also sweeps
// queued rows from the DB.
func (s *Service) CompleteUpload(ctx context.Context, id, actor string) error {
	// WithoutCancel drops httpx.detachWrites' 30 s cap, which would otherwise override completeTxTimeout.
	err := s.txFor(context.WithoutCancel(ctx), completeTxTimeout, func(ctx context.Context, tx pgx.Tx) error {
		row, err := findForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if row == nil {
			return notFound(ctx)
		}
		if row.Status != StatusUploading {
			return uploadClosed(ctx)
		}
		got := s.store.receivedParts(id)
		missing := []int{}
		for n := 1; n <= int(row.PartsTotal); n++ {
			if !slices.Contains(got, n) {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			list := make([]string, len(missing))
			for i, n := range missing {
				list[i] = strconv.Itoa(n)
			}
			return apperr.New(apperr.CodePartsMissing,
				i18n.Tr(ctx, "Potongan file belum lengkap: {0}. Kirim ulang potongan itu.", strings.Join(list, ", ")), nil).
				With("missing", missing)
		}
		size, err := s.store.mergeParts(id, int(row.PartsTotal), row.SourceKind)
		if err != nil {
			if isNoSpace(err) {
				return diskFull(ctx)
			}
			return err
		}
		if size != row.SourceBytes {
			return apperr.New(apperr.CodeSizeMismatch, i18n.Tr(ctx, "Ukuran file yang diterima tidak cocok. Upload ulang file ini."), nil)
		}
		if err := markQueued(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditUpload, id, struct {
			Name       string `json:"name"`
			SourceName string `json:"sourceName"`
			Bytes      int64  `json:"bytes"`
		}{row.Name, row.SourceName, size})
	})
	if err != nil {
		return err
	}
	afterCommit(ctx, "antre konversi peta", func(ctx context.Context) error {
		payload, err := jsjson.Marshal(realtime.MapconvJob{BasemapID: id})
		if err != nil {
			return err
		}
		return s.rdb.XAdd(ctx, &redis.XAddArgs{
			Stream: realtime.StreamMapconvJobs, MaxLen: realtime.StreamMaxLenMapconvJobs, Approx: true,
			Values: []any{realtime.StreamDataField, payload},
		}).Err()
	})
	if err := s.store.removeParts(id); err != nil {
		return err
	}
	s.announce(ctx, realtime.SiteKindBasemapStatus, id)
	return nil
}

type auditName struct {
	Name string `json:"name"`
}

// Activate is activate: use this map (the one active before goes off).
func (s *Service) Activate(ctx context.Context, id, actor string) error {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := findForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if row == nil {
			return notFound(ctx)
		}
		if row.Status != StatusReady {
			return apperr.New(apperr.CodeBasemapNotReady, i18n.Tr(ctx, "Peta belum siap dipakai. Tunggu sampai statusnya Siap."), nil)
		}
		if err := setActive(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditActivate, id, auditName{row.Name})
	})
	if err != nil {
		return err
	}
	s.announce(ctx, realtime.SiteKindBasemap, id)
	return nil
}

// Deactivate is deactivate: back to the built-in map.
func (s *Service) Deactivate(ctx context.Context, id, actor string) error {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := findForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if row == nil {
			return notFound(ctx)
		}
		if err := clearActive(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditDeactivate, id, auditName{row.Name})
	})
	if err != nil {
		return err
	}
	s.announce(ctx, realtime.SiteKindBasemap, id)
	return nil
}

// Remove is remove: not the active map, not one mapconv is writing; then the row, the open tiles and the files.
func (s *Service) Remove(ctx context.Context, id, actor string) error {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := findForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if row == nil {
			return notFound(ctx)
		}
		if row.IsActive {
			return apperr.New(apperr.CodeBasemapActive, i18n.Tr(ctx, "Peta yang sedang dipakai tidak bisa dihapus. Kembali ke peta bawaan dulu."), nil)
		}
		if row.Status == StatusProcessing { // deleting now leaves an orphan tile file after the conversion
			return apperr.New(apperr.CodeBasemapProcessing, i18n.Tr(ctx, "Peta sedang diproses. Tunggu sampai selesai lalu hapus."), nil)
		}
		if err := remove(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditDelete, id, auditName{row.Name})
	})
	if err != nil {
		return err
	}
	s.tiles.Close(id)
	if err := s.store.removeAll(id); err != nil {
		return err
	}
	s.announce(ctx, realtime.SiteKindBasemap, id)
	return nil
}

// Outside is outside(): the box does not touch the site box (the Site Editor warns "outside the site area").
func Outside(b []float64) bool {
	if len(b) != len(siteBounds) {
		return false
	}
	w, so, e, n := siteBounds[0], siteBounds[1], siteBounds[2], siteBounds[3]
	return b[2] < w || b[0] > e || b[3] < so || b[1] > n
}

// Basemap is one entry of the list (BasemapRow): the row without the byte count and parts, with the message and the
// site check.
type Basemap struct {
	basemapRow
	ErrorMessage *string
	OutsideSite  bool
}

// List is list(): every version, newest first. A ready row whose tile file is gone becomes failed + MISSING_FILE (and
// off): a read that writes and publishes, old behaviour (D-P5-10).
func (s *Service) List(ctx context.Context) ([]Basemap, error) {
	rows, err := list(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	gone := []string{}
	for _, r := range rows {
		if r.Status == StatusReady && !s.store.hasTiles(r.ID) {
			gone = append(gone, r.ID)
		}
	}
	if len(gone) > 0 {
		if err := markMissing(context.WithoutCancel(ctx), s.pool, gone); err != nil {
			return nil, err
		}
		code := codeMissingFile
		for i := range rows {
			if slices.Contains(gone, rows[i].ID) {
				rows[i].Status, rows[i].ErrorCode, rows[i].IsActive = StatusFailed, &code, false
			}
		}
		s.announce(ctx, realtime.SiteKindBasemap, "")
	}
	out := make([]Basemap, len(rows))
	for i, r := range rows {
		out[i] = Basemap{basemapRow: r, ErrorMessage: ErrorMessage(ctx, r.ErrorCode), OutsideSite: Outside(r.Bounds)}
	}
	return out, nil
}

// ActiveBasemap is ActiveBasemap; Version is processed_at in epoch ms (0 when null), put in the tile URL.
type ActiveBasemap struct {
	ID               string
	Version          int64
	Bounds           []float64
	MinZoom, MaxZoom int16
}

// SiteMap is siteMap(): the active base map (nil when none or its tile file is gone) and the visible overlays.
func (s *Service) SiteMap(ctx context.Context) (*ActiveBasemap, []Overlay, error) {
	row, err := active(ctx, s.pool)
	if err != nil {
		return nil, nil, err
	}
	var bm *ActiveBasemap
	if row != nil && row.Bounds != nil && row.MinZoom != nil && row.MaxZoom != nil && s.store.hasTiles(row.ID) {
		bm = &ActiveBasemap{ID: row.ID, Bounds: row.Bounds, MinZoom: *row.MinZoom, MaxZoom: *row.MaxZoom}
		if row.ProcessedAt != nil {
			bm.Version = row.ProcessedAt.UnixMilli()
		}
	}
	ov, err := s.overlays.Visible(ctx)
	if err != nil {
		return nil, nil, err
	}
	return bm, ov, nil
}
