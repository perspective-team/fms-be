package road

// The road sign service (M:roads/road-signs.service.ts and dxf-import.service.ts): create, change and delete a sign,
// the DXF preview and the DXF import. Writes run in one transaction under the road id lock; the worker, the simulator
// and the browsers are told after the commit and the road graph is dropped (the old announce).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	// SignSnapM is SIGN_SNAP_M: a sign sticks to the nearest active segment up to this far (m), like a STA point.
	SignSnapM = 30
	// signSiteRadiusMinM and signSiteSizeM are the smallest SITE_RADIUS_M and the site size when the map file has none.
	signSiteRadiusMinM = 2000
	signSiteSizeM      = 4000

	signTxTimeout     = 10 * time.Second
	signImportTimeout = 25 * time.Second // up to 500 rows, each with its own lookups under the lock

	signRound7Scale = 1e7
	signRound1Scale = 10

	signSourceDxf = "dxf"

	auditSignCreate = "road_sign_create"
	auditSignUpdate = "road_sign_update"
	auditSignDelete = "road_sign_delete"
	auditDxfImport  = "road_dxf_import"

	// Statuses of a preview row.
	DxfStatusOK      = "ok"
	DxfStatusFar     = "far"
	DxfStatusNoType  = "unmapped"
	DxfStatusNoLimit = "no_limit"
)

// SignService is the road sign half of the Site Editor.
type SignService struct {
	pool  *pgxpool.Pool
	rdb   redis.Cmdable
	graph *GraphCache
	now   func() time.Time // the batch name of an import is the wall clock (old Date.now())
	proj  geo.Projection
}

// NewSignService returns the service. graph is the one road graph cache of the process (it is dropped after every
// write, the old resetRoadGraph).
func NewSignService(pool *pgxpool.Pool, rdb redis.Cmdable, graph *GraphCache) *SignService {
	return &SignService{pool: pool, rdb: rdb, graph: graph, now: time.Now, proj: geo.NewProjection(geo.SiteOrigin)}
}

// signRule is what checkSign makes of a sign: the type, the limit (speed limit signs only) and the trimmed label.
type signRule struct {
	SignType      string
	SpeedLimitKmh *int
	Label         *string
}

func (r signRule) limit16() *int16 {
	if r.SpeedLimitKmh == nil || *r.SpeedLimitKmh < math.MinInt16 || *r.SpeedLimitKmh > math.MaxInt16 {
		return nil // checkSign keeps a limit between 5 and 80
	}
	v := int16(*r.SpeedLimitKmh)
	return &v
}

// checkSign is checkSign: a speed limit sign needs a limit of 5 to 80, a text sign needs its text, other types carry
// no limit. The label is trimmed and an empty one is none.
func checkSign(ctx context.Context, signType string, speed *int, label *string) (signRule, *apperr.Error) {
	if signType == signSpeedLimit && (speed == nil || *speed < signLimitMin || *speed > signLimitMax) {
		return signRule{}, apperr.New(apperr.CodeSignLimitRequired,
			i18n.Tr(ctx, "Rambu batas kecepatan butuh angka batas (5 sampai 80 km/jam)."), nil)
	}
	var trimmed *string
	if label != nil {
		if t := jsstr.Trim(*label); t != "" {
			trimmed = &t
		}
	}
	if signType == signText && trimmed == nil {
		return signRule{}, apperr.New(apperr.CodeSignTextRequired, i18n.Tr(ctx, "Rambu teks bebas butuh isi teks."), nil)
	}
	r := signRule{SignType: signType, Label: trimmed}
	if signType == signSpeedLimit {
		r.SpeedLimitKmh = speed
	}
	return r, nil
}

func signNoRoad(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodeSignNoRoad, i18n.Tr(ctx, "Rambu lebih dari 30 m dari jalan. Klik lebih dekat ke jalan."), nil)
}

// announce is announce(): the same one as the editor's (announceRoads).
func (s *SignService) announce(ctx context.Context, segmentIDs []string, actor string) {
	announceRoads(ctx, s.rdb, s.graph, segmentIDs, actor)
}

// signWriteOf is the row insertSign writes for a checked sign; props is the `props` object of the row.
func signWriteOf(id string, at *nearest, rule signRule, direction, source string, props map[string]any, actor string) (signWrite, error) {
	raw, err := json.Marshal(props)
	if err != nil {
		return signWrite{}, fmt.Errorf("road: sign props: %w", err)
	}
	return signWrite{
		ID: id, SegmentID: at.SegmentID, SignType: rule.SignType, Direction: direction, Source: source, Actor: actor,
		OffsetM: at.OffsetM, SpeedLimitKmh: rule.limit16(), Label: rule.Label, Props: raw, LonLat: geo.LonLat{at.Lon, at.Lat},
	}, nil
}

// tx runs fn in one transaction bounded by d (the old db().begin).
func (s *SignService) tx(ctx context.Context, d time.Duration, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// SignCreated is what createSign answers: the sign (an existing one when the same point was clicked twice), its
// segment and where on it.
type SignCreated struct {
	ID, SegmentID string
	OffsetM       float64
}

// Create is createSign: the rule is checked first, then the point sticks to the nearest active segment within 30 m
// (400 SIGN_NO_ROAD otherwise). A sign of the same type within 1 m on the same segment is reused and nothing is
// announced.
func (s *SignService) Create(ctx context.Context, in signCreate, actor string) (SignCreated, error) {
	rule, apiErr := checkSign(ctx, in.SignType, in.SpeedLimitKmh, in.Label)
	if apiErr != nil {
		return SignCreated{}, apiErr
	}
	var out SignCreated
	fresh := false
	err := s.tx(ctx, signTxTimeout, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockIDs(ctx, tx); err != nil {
			return err
		}
		at, err := nearestSegment(ctx, tx, in.Lon, in.Lat, SignSnapM)
		if err != nil {
			return err
		}
		if at == nil {
			return signNoRoad(ctx)
		}
		out = SignCreated{SegmentID: at.SegmentID, OffsetM: at.OffsetM}
		same, err := samePointAt(ctx, tx, samePointKey{SegmentID: at.SegmentID, Kind: DxfKindSign, SignType: &rule.SignType, OffsetM: at.OffsetM})
		if err != nil {
			return err
		}
		if same != nil {
			out.ID = same.ID
			return nil
		}
		if out.ID, err = nextSignID(ctx, tx); err != nil {
			return err
		}
		w, err := signWriteOf(out.ID, at, rule, in.Direction, sourceEditor, map[string]any{}, actor)
		if err != nil {
			return err
		}
		if err = insertSign(ctx, tx, w); err != nil {
			return err
		}
		fresh = true
		return audit(ctx, tx, actor, auditSignCreate, at.SegmentID, map[string]any{"id": out.ID, signKeySignType: rule.SignType})
	})
	if err != nil {
		return SignCreated{}, err
	}
	if fresh {
		s.announce(ctx, []string{out.SegmentID}, actor)
	}
	return out, nil
}

func signNotFound(ctx context.Context) *apperr.Error {
	return apperr.NotFound(ctx, i18n.Tr(ctx, "Rambu"))
}

func signInt(v *int16) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

// Update is updateSign: the patch is laid over the stored sign and the rule is checked on the result (404 for an
// unknown id).
func (s *SignService) Update(ctx context.Context, id string, p signPatch, actor string) error {
	var segmentID string
	err := s.tx(ctx, signTxTimeout, func(ctx context.Context, tx pgx.Tx) error {
		cur, found, err := signForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if !found {
			return signNotFound(ctx)
		}
		signType := cur.SignType
		if p.SignType != nil {
			signType = *p.SignType
		}
		speed, label := signInt(cur.SpeedLimitKmh), cur.Label
		if p.SpeedSet {
			speed = p.SpeedLimitKmh
		}
		if p.LabelSet {
			label = p.Label
		}
		rule, apiErr := checkSign(ctx, signType, speed, label)
		if apiErr != nil {
			return apiErr
		}
		if err := signUpdate(ctx, tx, id, rule, p.Direction, p.IsActive); err != nil {
			return err
		}
		segmentID = cur.SegmentID
		return audit(ctx, tx, actor, auditSignUpdate, cur.SegmentID, map[string]any{"id": id, "fields": p.Keys})
	})
	if err != nil {
		return err
	}
	s.announce(ctx, []string{segmentID}, actor)
	return nil
}

// Remove is removeSign: a sign has no history, it is deleted for good (an old overspeed keeps its zone_ref as text).
func (s *SignService) Remove(ctx context.Context, id, actor string) error {
	var segmentID string
	err := s.tx(ctx, signTxTimeout, func(ctx context.Context, tx pgx.Tx) error {
		cur, found, err := signForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if !found {
			return signNotFound(ctx)
		}
		if err := signDelete(ctx, tx, id); err != nil {
			return err
		}
		segmentID = cur.SegmentID
		return audit(ctx, tx, actor, auditSignDelete, cur.SegmentID, map[string]any{"id": id})
	})
	if err != nil {
		return err
	}
	s.announce(ctx, []string{segmentID}, actor)
	return nil
}

// ---------------------------------------------------------------- DXF

// DxfPreviewRow is a PreviewRow: one INSERT or POINT of the file with the guess made for it.
type DxfPreviewRow struct {
	N             int
	Kind          string
	Block         *string
	SignType      *string
	SpeedLimitKmh *int
	Label         *string
	Text          *string
	Lon, Lat      float64
	SegmentID     *string
	Road          *string
	DistM         *float64
	Status        string
}

// DxfBlock is one CAD block name of the file, the type chosen for it and how many rows use it.
type DxfBlock struct {
	Block    string
	SignType *string
	Count    int
}

// DxfPreview is a Preview: the rows, the blocks, the number of skipped entities and whether the whole file lies
// outside the site (a wrong coordinate system).
type DxfPreview struct {
	Rows    []DxfPreviewRow
	Blocks  []DxfBlock
	Skipped int
	Outside bool
}

// parseDxfError maps the reader's errors onto the old codes and texts.
func parseDxfError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, ErrDxfInvalid):
		return apperr.New(apperr.CodeDxfInvalid,
			i18n.Tr(ctx, "File bukan DXF teks yang bisa dibaca. Simpan ulang dari CAD sebagai DXF ASCII."), nil)
	case errors.Is(err, ErrDxfEmpty):
		return apperr.New(apperr.CodeDxfEmpty, i18n.Tr(ctx, "Tidak ada blok rambu (INSERT) atau titik (POINT) di file ini."), nil)
	case errors.Is(err, ErrDxfTooMany):
		return apperr.New(apperr.CodeDxfTooMany, i18n.Tr(ctx, "File berisi lebih dari 500 rambu/titik. Pecah filenya dulu."), nil)
	}
	return err
}

func signRound7(v float64) float64 { return jsmath.Round(v*signRound7Scale) / signRound7Scale }
func signRound1(v float64) float64 { return jsmath.Round(v*signRound1Scale) / signRound1Scale }

func signFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// signSiteRadius is siteRadiusM: half the diagonal of the active site map, at least 2 km. A file whose rows all lie
// farther than this from the site centre has a wrong coordinate system.
func signSiteRadius(m siteconfig.SiteMeta) float64 {
	const half = 2
	size := [2]float64{signSiteSizeM, signSiteSizeM}
	if m.SizeM != nil {
		size = *m.SizeM
	}
	return max(signSiteRadiusMinM, jsmath.Hypot(size[0], size[1])/half)
}

// PreviewDxf is previewDxf: it writes nothing. The coordinates go to WGS84 in one query, the rows stick to the nearest
// active segment within the site radius (one query for all rows; the old code asked once per row), and the status says
// what the user still has to fix.
func (s *SignService) PreviewDxf(ctx context.Context, text string, epsg int) (DxfPreview, error) {
	res, err := ParseDxf(text)
	if err != nil {
		return DxfPreview{}, parseDxfError(ctx, err)
	}
	var out DxfPreview
	err = s.tx(ctx, signTxTimeout, func(ctx context.Context, tx pgx.Tx) error {
		xs, ys := make([]float64, len(res.Candidates)), make([]float64, len(res.Candidates))
		for i, c := range res.Candidates {
			xs[i], ys[i] = c.X, c.Y
		}
		ll, err := signToWGS84(ctx, tx, xs, ys, epsg)
		if err != nil {
			return err
		}
		memory, err := signBlockMappings(ctx, tx)
		if err != nil {
			return err
		}
		pts := make([]signLonLat, len(res.Candidates))
		for i := range pts {
			pts[i] = signLonLat{Lon: math.NaN(), Lat: math.NaN()}
			if i < len(ll) {
				pts[i] = ll[i]
			}
			pts[i].OK = signFinite(pts[i].Lon) && signFinite(pts[i].Lat)
		}
		meta := sitestate.SiteMeta(ctx)
		radius := signSiteRadius(meta)
		near, err := signNearestBatch(ctx, tx, pts, radius)
		if err != nil {
			return err
		}
		proj := geo.NewProjection(meta.Center)
		inside := slices.ContainsFunc(pts, func(p signLonLat) bool {
			return p.OK && geo.Dist(proj.ToXY(p.Lon, p.Lat), geo.XY{}) <= radius
		})
		out = previewRows(res, pts, near, memory)
		out.Outside = !inside
		return nil
	})
	if err != nil {
		return DxfPreview{}, err
	}
	out.Skipped = res.Skipped
	return out, nil
}

// previewRows builds the rows and the block list from the lookups.
func previewRows(res DxfResult, pts []signLonLat, near []*nearest, memory map[string]string) DxfPreview {
	out := DxfPreview{Rows: make([]DxfPreviewRow, 0, len(res.Candidates)), Blocks: []DxfBlock{}}
	for i, c := range res.Candidates {
		out.Rows = append(out.Rows, previewRow(i+1, c, pts[i], near[i], memory))
	}
	out.Blocks = previewBlocks(out.Rows)
	return out
}

// blockSignType is the type of a sign row: the one an earlier import gave the block, else the guess from its name.
func blockSignType(c DxfCandidate, memory map[string]string) *string {
	if c.Kind != DxfKindSign || c.Block == nil || *c.Block == "" {
		return nil
	}
	if t, ok := memory[*c.Block]; ok {
		return &t
	}
	if t, ok := GuessSignType(*c.Block); ok {
		return &t
	}
	return nil
}

// previewRow is one row of the preview: n is its number from 1.
func previewRow(n int, c DxfCandidate, p signLonLat, near *nearest, memory map[string]string) DxfPreviewRow {
	signType := blockSignType(c, memory)
	isSpeed := signType != nil && *signType == signSpeedLimit
	var speed *int
	if isSpeed && c.Text != nil {
		if v, ok := geo.LimitFromText(*c.Text); ok {
			speed = &v
		}
	}
	row := DxfPreviewRow{N: n, Kind: c.Kind, Block: c.Block, SignType: signType, SpeedLimitKmh: speed, Text: c.Text}
	if !isSpeed {
		row.Label = c.Text
	}
	if p.OK {
		row.Lon, row.Lat = signRound7(p.Lon), signRound7(p.Lat)
	}
	if near != nil {
		seg, road, dist := near.SegmentID, near.RoadCode, signRound1(near.DistM)
		row.SegmentID, row.Road, row.DistM = &seg, &road, &dist
	}
	row.Status = previewStatus(near, c.Kind, signType, speed)
	return row
}

// previewStatus: far = more than 30 m from an active road, unmapped = a block without a type, no_limit = a speed limit
// without a number.
func previewStatus(near *nearest, kind string, signType *string, speed *int) string {
	switch {
	case near == nil || near.DistM > SignSnapM:
		return DxfStatusFar
	case kind == DxfKindSta:
		return DxfStatusOK
	case signType == nil:
		return DxfStatusNoType
	case *signType == signSpeedLimit && speed == nil:
		return DxfStatusNoLimit
	}
	return DxfStatusOK
}

// previewBlocks lists each CAD block of the sign rows once (the type of its first row), sorted by name like
// localeCompare.
func previewBlocks(rows []DxfPreviewRow) []DxfBlock {
	blocks := []DxfBlock{}
	index := map[string]int{}
	for _, r := range rows {
		if r.Kind != DxfKindSign || r.Block == nil || *r.Block == "" {
			continue
		}
		i, ok := index[*r.Block]
		if !ok {
			i = len(blocks)
			index[*r.Block] = i
			blocks = append(blocks, DxfBlock{Block: *r.Block, SignType: r.SignType})
		}
		blocks[i].Count++
	}
	// shortcut: golang.org/x/text/collate with the English tailoring stands for JS localeCompare (ICU root); it
	// agrees on ASCII block names, other scripts are not checked against V8.
	c := collate.New(language.English)
	slices.SortStableFunc(blocks, func(a, b DxfBlock) int { return c.CompareString(a.Block, b.Block) })
	return blocks
}

// siteZone is the site time zone of the request (old siteTimeZone()), Asia/Makassar without a site state.
func signSiteZone(ctx context.Context) *time.Location {
	if loc := sitestate.From(ctx).Calendar.Loc; loc != nil {
		return loc
	}
	if loc, err := time.LoadLocation("Asia/Makassar"); err == nil {
		return loc
	}
	return time.UTC
}

// DxfImported is what importDxf answers: the batch name and the ids of the signs and STA points (an existing one when
// the same point was already imported).
type DxfImported struct {
	Batch string
	IDs   []string
}

const signBatchLayout = "20060102150405" // yyyyMMddHHmmss

// ImportDxf is importDxf: every row is checked again and stuck to the road (30 m); one wrong row rejects all
// (400 DXF_ROW_INVALID, nothing is saved). A row that is already there (same type, same place within 1 m) is not
// made twice.
func (s *SignService) ImportDxf(ctx context.Context, items []importItem, actor string) (DxfImported, error) {
	batch := "DXF-" + s.now().In(signSiteZone(ctx)).Format(signBatchLayout)
	ids := []string{}
	var segments []string
	err := s.tx(ctx, signImportTimeout, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockIDs(ctx, tx); err != nil {
			return err
		}
		seen := map[string]bool{}
		// shortcut: each row looks up the road and the same point and takes the next id, one after the other under
		// the lock (a row sees the ones before it); at most 500 rows. Upgrade by batching the lookups if it is slow.
		for i, it := range items {
			id, segment, err := s.importRow(ctx, tx, i, it, batch, actor)
			if err != nil {
				return err
			}
			ids = append(ids, id)
			if segment != "" && !seen[segment] {
				seen[segment] = true
				segments = append(segments, segment)
			}
		}
		first := ""
		if len(segments) > 0 {
			first = segments[0]
		}
		return audit(ctx, tx, actor, auditDxfImport, first, map[string]any{"batch": batch, "count": len(ids), "ids": ids})
	})
	if err != nil {
		return DxfImported{}, err
	}
	s.announce(ctx, segments, actor)
	return DxfImported{Batch: batch, IDs: ids}, nil
}

// dxfRowInvalid is the 400 DXF_ROW_INVALID of row i (0-based) with the reason why.
func dxfRowInvalid(ctx context.Context, i int, why string) *apperr.Error {
	return apperr.New(apperr.CodeDxfRowInvalid,
		i18n.Tr(ctx, "Baris {0} tidak valid: {1}. Pratinjau ulang lalu simpan.", i+1, why), nil)
}

// importRow saves one row and returns the id and the segment it is on; the segment is "" for a row that already
// existed (the old code did not announce those).
func (s *SignService) importRow(ctx context.Context, tx DBTX, i int, it importItem, batch, actor string) (id, segment string, err error) {
	at, err := nearestSegment(ctx, tx, it.Lon, it.Lat, SignSnapM)
	if err != nil {
		return "", "", err
	}
	if at == nil {
		return "", "", dxfRowInvalid(ctx, i, i18n.Tr(ctx, "lebih dari 30 m dari jalan"))
	}
	props := map[string]any{"batch": batch, "block": it.Block}
	if it.Kind == DxfKindSign {
		return s.importSign(ctx, tx, i, it, at, props, actor)
	}
	return s.importSta(ctx, tx, it, at, props, actor)
}

// importSign saves a sign row: the type and the rule are checked again, a sign of that type within 1 m is reused.
func (s *SignService) importSign(ctx context.Context, tx DBTX, i int, it importItem, at *nearest, props map[string]any, actor string) (id, segment string, err error) {
	if it.SignType == nil {
		return "", "", dxfRowInvalid(ctx, i, i18n.Tr(ctx, "jenis rambu belum dipilih"))
	}
	rule, apiErr := checkSign(ctx, *it.SignType, it.SpeedLimitKmh, it.Label)
	if apiErr != nil {
		return "", "", dxfRowInvalid(ctx, i, apiErr.Message)
	}
	same, err := samePointAt(ctx, tx, samePointKey{SegmentID: at.SegmentID, Kind: DxfKindSign, SignType: &rule.SignType, OffsetM: at.OffsetM})
	if err != nil {
		return "", "", err
	}
	if same != nil { // an existing sign is used, not made twice
		return same.ID, "", nil
	}
	if id, err = nextSignID(ctx, tx); err != nil {
		return "", "", err
	}
	w, err := signWriteOf(id, at, rule, signDirBoth, signSourceDxf, props, actor)
	if err != nil {
		return "", "", err
	}
	err = insertSign(ctx, tx, w)
	return id, at.SegmentID, err
}

// importSta saves a STA row: the label is the given one, else the chainage of the point on its road (STA 0+450).
func (s *SignService) importSta(ctx context.Context, tx DBTX, it importItem, at *nearest, props map[string]any, actor string) (id, segment string, err error) {
	same, err := samePointAt(ctx, tx, samePointKey{SegmentID: at.SegmentID, Kind: DxfKindSta, OffsetM: at.OffsetM})
	if err != nil {
		return "", "", err
	}
	if same != nil {
		return same.ID, "", nil
	}
	label := signDeref(it.Label)
	if label == "" { // `it.label || formatSta(m ?? at.offsetM)`
		chain, err := roadChainSegments(ctx, tx, at.RoadCode)
		if err != nil {
			return "", "", err
		}
		m, ok := geo.ChainOffsetAt(chain, at.SegmentID, at.OffsetM, s.proj)
		if !ok {
			m = at.OffsetM
		}
		label = format.Sta(m)
	}
	if id, err = nextStaID(ctx, tx); err != nil {
		return "", "", err
	}
	raw, err := json.Marshal(props)
	if err != nil {
		return "", "", fmt.Errorf("road: sta props: %w", err)
	}
	err = insertSta(ctx, tx, staWrite{
		ID: id, SegmentID: at.SegmentID, OffsetM: at.OffsetM, Label: label, Source: signSourceDxf, Props: raw, Lon: at.Lon, Lat: at.Lat, Actor: actor,
	})
	return id, at.SegmentID, err
}

func signDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
