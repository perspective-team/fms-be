package road

// The road sign service (M:roads/road-signs.service.ts and dxf-import.service.ts): create, change and delete a sign,
// the DXF preview and the DXF import. Writes run in one transaction under the road id lock; the worker, the simulator
// and the browsers are told after the commit and the road graph is dropped (the old announce).

import (
	"context"
	"errors"
	"log/slog"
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
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	// SignSnapM is SIGN_SNAP_M: a sign sticks to the nearest active segment up to this far (m), like a STA point.
	SignSnapM = 30
	// signSiteRadiusM is SITE_RADIUS_M: a row farther than this from the site centre is a wrong coordinate system.
	signSiteRadiusM = 2000

	signTxTimeout     = 10 * time.Second
	signImportTimeout = 25 * time.Second // up to 500 rows, each with its own lookups under the lock
	// signAfterCommit is afterCommit's default: the announce waits at most this long, then only logs.
	signAfterCommit = time.Second

	signRound7Scale = 1e7
	signRound1Scale = 10

	signSourceEditor = "editor"
	signSourceDxf    = "dxf"

	auditSignCreate = "road_sign_create"
	auditSignUpdate = "road_sign_update"
	auditSignDelete = "road_sign_delete"
	auditDxfImport  = "road_dxf_import"

	signOpsRoadChanged  = "road_changed"
	signUISiteChanged   = "site_changed"
	signSiteKindRoad    = "road"
	signSimRoadsChanged = "roads_changed"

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
			i18n.Tr(ctx, "Rambu batas speed butuh angka batas (5 sampai 80 km/jam)."), nil)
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
	return apperr.New(apperr.CodeSignNoRoad, i18n.Tr(ctx, "Rambu lebih dari 30 m dari road. Klik lebih dekat ke road."), nil)
}

// signSiteMessage is the data of the UI event site_changed of a road edit: only the kind.
type signSiteMessage struct {
	Kind string `json:"kind"`
}

// signSimCommand is `{cmd:'roads_changed'}` of simCommandSchema.
type signSimCommand struct {
	Cmd string `json:"cmd"`
}

// announce is announce(): the road graph is dropped at once; then the worker (evt:ops road_changed), every screen
// (ui:events site_changed) and the simulator (cmd:sim roads_changed) are told. That part waits at most one second
// and only logs a failure, because the data is saved (afterCommit).
func (s *SignService) announce(ctx context.Context, segmentIDs []string, actor string) {
	s.graph.Reset()
	if segmentIDs == nil {
		segmentIDs = []string{} // a list that is empty is `[]` on the wire
	}
	_, err := redisx.Race(ctx, signAfterCommit, func(ctx context.Context) (struct{}, error) {
		ev := realtime.OpsRoadChanged{
			OpsBase:    realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, s.rdb)), Actor: actor, Type: signOpsRoadChanged},
			SegmentIDs: segmentIDs,
		}
		if err := realtime.PublishOps(ctx, s.rdb, ev); err != nil {
			return struct{}{}, err
		}
		if err := realtime.Publish(ctx, s.rdb, realtime.Event{Type: signUISiteChanged, Data: signSiteMessage{Kind: signSiteKindRoad}}, ""); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, realtime.PublishSim(ctx, s.rdb, signSimCommand{Cmd: signSimRoadsChanged})
	})
	if err != nil {
		slog.WarnContext(ctx, "road saved, notification failed", "err", err)
	}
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
		if err := signLockIDs(ctx, tx); err != nil {
			return err
		}
		at, err := signNearest(ctx, tx, in.Lon, in.Lat, SignSnapM)
		if err != nil {
			return err
		}
		if at == nil {
			return signNoRoad(ctx)
		}
		out = SignCreated{SegmentID: at.SegmentID, OffsetM: at.OffsetM}
		same, err := signSame(ctx, tx, at.SegmentID, "sign", &rule.SignType, at.OffsetM)
		if err != nil {
			return err
		}
		if same != nil {
			out.ID = *same
			return nil
		}
		if out.ID, err = signNextID(ctx, tx, signIDPrefix); err != nil {
			return err
		}
		err = signInsert(ctx, tx, signRow{
			ID: out.ID, SegmentID: at.SegmentID, OffsetM: at.OffsetM, Rule: rule, Direction: in.Direction, Source: signSourceEditor,
			Props: map[string]any{}, Lon: at.Lon, Lat: at.Lat, Actor: actor,
		})
		if err != nil {
			return err
		}
		fresh = true
		return signAudit(ctx, tx, actor, auditSignCreate, at.SegmentID, map[string]any{"id": out.ID, signKeySignType: rule.SignType})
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
		return signAudit(ctx, tx, actor, auditSignUpdate, cur.SegmentID, map[string]any{"id": id, "fields": p.Keys})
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
		return signAudit(ctx, tx, actor, auditSignDelete, cur.SegmentID, map[string]any{"id": id})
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

// PreviewDxf is previewDxf: it writes nothing. The coordinates go to WGS84 in one query, the rows stick to the nearest
// active segment within 2000 m (one query for all rows; the old code asked once per row), and the status says what
// the user still has to fix.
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
		near, err := signNearestBatch(ctx, tx, pts, signSiteRadiusM)
		if err != nil {
			return err
		}
		out = s.previewRows(res, pts, near, memory)
		return nil
	})
	if err != nil {
		return DxfPreview{}, err
	}
	out.Skipped = res.Skipped
	return out, nil
}

// previewRows builds the rows, the block list and the outside flag from the lookups.
func (s *SignService) previewRows(res DxfResult, pts []signLonLat, near []*signAt, memory map[string]string) DxfPreview {
	out := DxfPreview{Rows: make([]DxfPreviewRow, 0, len(res.Candidates)), Blocks: []DxfBlock{}}
	inside := false
	for i, c := range res.Candidates {
		if p := pts[i]; p.OK && geo.Dist(s.proj.ToXY(p.Lon, p.Lat), geo.XY{}) <= signSiteRadiusM {
			inside = true
		}
		out.Rows = append(out.Rows, previewRow(i+1, c, pts[i], near[i], memory))
	}
	out.Blocks = previewBlocks(out.Rows)
	out.Outside = !inside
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
func previewRow(n int, c DxfCandidate, p signLonLat, near *signAt, memory map[string]string) DxfPreviewRow {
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
func previewStatus(near *signAt, kind string, signType *string, speed *int) string {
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
		if err := signLockIDs(ctx, tx); err != nil {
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
		return signAudit(ctx, tx, actor, auditDxfImport, first, map[string]any{"batch": batch, "count": len(ids), "ids": ids})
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
	at, err := signNearest(ctx, tx, it.Lon, it.Lat, SignSnapM)
	if err != nil {
		return "", "", err
	}
	if at == nil {
		return "", "", dxfRowInvalid(ctx, i, i18n.Tr(ctx, "lebih dari 30 m dari road"))
	}
	props := map[string]any{"batch": batch, "block": it.Block}
	if it.Kind == DxfKindSign {
		return s.importSign(ctx, tx, i, it, at, props, actor)
	}
	return s.importSta(ctx, tx, it, at, props, actor)
}

// importSign saves a sign row: the type and the rule are checked again, a sign of that type within 1 m is reused.
func (s *SignService) importSign(ctx context.Context, tx DBTX, i int, it importItem, at *signAt, props map[string]any, actor string) (id, segment string, err error) {
	if it.SignType == nil {
		return "", "", dxfRowInvalid(ctx, i, i18n.Tr(ctx, "jenis rambu belum dipilih"))
	}
	rule, apiErr := checkSign(ctx, *it.SignType, it.SpeedLimitKmh, it.Label)
	if apiErr != nil {
		return "", "", dxfRowInvalid(ctx, i, apiErr.Message)
	}
	if same, err := signSame(ctx, tx, at.SegmentID, DxfKindSign, &rule.SignType, at.OffsetM); err != nil || same != nil {
		return signDeref(same), "", err // an existing sign is used, not made twice
	}
	if id, err = signNextID(ctx, tx, signIDPrefix); err != nil {
		return "", "", err
	}
	err = signInsert(ctx, tx, signRow{
		ID: id, SegmentID: at.SegmentID, OffsetM: at.OffsetM, Rule: rule, Direction: signDirBoth, Source: signSourceDxf,
		Props: props, Lon: at.Lon, Lat: at.Lat, Actor: actor,
	})
	return id, at.SegmentID, err
}

// importSta saves a STA row: the label is the given one, else the chainage of the point on its road (STA 0+450).
func (s *SignService) importSta(ctx context.Context, tx DBTX, it importItem, at *signAt, props map[string]any, actor string) (id, segment string, err error) {
	if same, err := signSame(ctx, tx, at.SegmentID, DxfKindSta, nil, at.OffsetM); err != nil || same != nil {
		return signDeref(same), "", err
	}
	label := signDeref(it.Label)
	if label == "" { // `it.label || formatSta(m ?? at.offsetM)`
		chain, err := signChainSegments(ctx, tx, at.RoadCode)
		if err != nil {
			return "", "", err
		}
		m, ok := geo.ChainOffsetAt(chain, at.SegmentID, at.OffsetM, s.proj)
		if !ok {
			m = at.OffsetM
		}
		label = format.Sta(m)
	}
	if id, err = signNextID(ctx, tx, signStaIDPrefix); err != nil {
		return "", "", err
	}
	err = signInsertSta(ctx, tx, signStaRow{
		ID: id, SegmentID: at.SegmentID, OffsetM: at.OffsetM, Label: label, Props: props, Lon: at.Lon, Lat: at.Lat, Actor: actor,
	})
	return id, at.SegmentID, err
}

func signDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
