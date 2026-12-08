package overlay

// Service of the design overlays (M:site-map/overlay.service.ts): preview (DXF read, PostGIS transform, writes nothing),
// create (the preview data checked again), show, hide, delete, and the list. Writes run in one transaction like the
// old db().begin; the site_changed announce runs after the commit (old afterCommit: at most 1 s, errors only logged).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
)

// Region of Indonesia (same as the base maps) and the site box of site-meta.json.
// shortcut: the site box is the one of data/site/site-meta.json; the wbn profile file has the same bounds on old dev
// 09a6923. Read it per profile if they ever differ.
const (
	lonMin, lonMax = 94.0, 142.0
	latMin, latMax = -11.0, 6.0
	nameDefault    = "Desain"
	afterCommit    = time.Second
	txTimeout      = time.Minute
	transformErr   = "transform:" // PROJ's "transform: Point outside of projection domain" and its siblings
)

// SiteBounds is siteFiles.meta().bounds: [west, south, east, north] of the site.
var SiteBounds = [4]float64{116.82, -0.64, 116.877496, -0.597268}

// Outside is outside() of basemap.service.ts: the box does not touch the site box. Shared with the base maps (C4a).
func Outside(b [4]float64) bool {
	w, s, e, n := SiteBounds[0], SiteBounds[1], SiteBounds[2], SiteBounds[3]
	return b[2] < w || b[0] > e || b[3] < s || b[1] > n
}

// Audit actions of the overlay writes.
const (
	actionCreate = "overlay.create"
	actionShow   = "overlay.show"
	actionHide   = "overlay.hide"
	actionDelete = "overlay.delete"
)

// Service serves the overlay routes.
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
}

// NewService returns a Service on the pool and Redis.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb}
}

// summary is what summarize derives from the features.
type summary struct {
	LineCount, PointCount int
	ElevMin, ElevMax      *float64
	Bounds                [4]float64
}

// Preview is OverlayPreview. SuggestedEpsg is set only when OutsideSite.
type Preview struct {
	Name          string
	Epsg          int
	Sum           summary
	Layers        []string
	OutsideSite   bool
	SuggestedEpsg *int
	Features      []Feature
}

func outOfRegion(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodeOutOfRegion,
		i18n.Tr(ctx, "Koordinat di luar Indonesia. Cek zona UTM (mis. 52S) lalu pratinjau lagi."), nil)
}

// summarize checks the vertex count and the coordinate range, then counts. Used by preview and create (client data).
func summarize(ctx context.Context, features []Feature) (summary, error) {
	if len(features) == 0 {
		return summary{}, apperr.New(apperr.CodeDxfEmpty, i18n.Tr(ctx, "Tidak ada garis atau titik di file ini."), nil)
	}
	vertices := 0
	for _, f := range features {
		vertices += len(f.Geometry.Coords)
	}
	if vertices > road.DesignMaxVertices {
		return summary{}, apperr.New(apperr.CodeDxfTooMany,
			i18n.Tr(ctx, "File berisi lebih dari 100.000 titik. Sederhanakan atau pecah filenya dulu."), nil)
	}
	s := summary{Bounds: [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}}
	for _, f := range features {
		if f.Geometry.Type == geomPoint {
			s.PointCount++
		} else {
			s.LineCount++
		}
		if z := f.Elev; z != nil {
			if s.ElevMin == nil {
				lo, hi := *z, *z
				s.ElevMin, s.ElevMax = &lo, &hi
			} else {
				*s.ElevMin, *s.ElevMax = math.Min(*s.ElevMin, *z), math.Max(*s.ElevMax, *z) // Math.min/max, -0 below 0 too
			}
		}
		for _, c := range f.Geometry.Coords {
			lon, lat := c[0], c[1]
			if !(lon >= lonMin && lon <= lonMax && lat >= latMin && lat <= latMax) { // NaN is refused too
				return summary{}, outOfRegion(ctx)
			}
			s.Bounds[0], s.Bounds[1] = math.Min(s.Bounds[0], lon), math.Min(s.Bounds[1], lat)
			s.Bounds[2], s.Bounds[3] = math.Max(s.Bounds[2], lon), math.Max(s.Bounds[3], lat)
		}
	}
	return s, nil
}

// suggestZone is the other UTM zone that puts the sample point inside the site, nil when none does. A zone whose
// transform fails is skipped.
func (s *Service) suggestZone(ctx context.Context, sample *[2]float64, current int) *int {
	if sample == nil {
		return nil
	}
	for _, epsg := range Epsgs {
		if epsg == current {
			continue
		}
		// one query per zone like the old loop: a PROJ error in one zone must not hide the others
		ll, err := toWgs84Many(ctx, s.pool, [][2]float64{*sample}, epsg)
		if err != nil || len(ll) == 0 {
			continue
		}
		p := ll[0]
		if !Outside([4]float64{p[0], p[1], p[0], p[1]}) {
			return &epsg
		}
	}
	return nil
}

// designErr maps the reader's errors to the old AppErrors.
func designErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, road.ErrDxfInvalid):
		return apperr.New(apperr.CodeDxfInvalid,
			i18n.Tr(ctx, "File bukan DXF teks yang bisa dibaca. Simpan ulang dari CAD sebagai DXF ASCII."), nil)
	case errors.Is(err, road.ErrDesignEmpty):
		return apperr.New(apperr.CodeDxfEmpty, i18n.Tr(ctx, "Tidak ada garis atau titik di file ini."), nil)
	case errors.Is(err, road.ErrDesignTooMany):
		return apperr.New(apperr.CodeDxfTooMany,
			i18n.Tr(ctx, "File berisi lebih dari 100.000 titik. Sederhanakan atau pecah filenya dulu."), nil)
	}
	return err
}

// Preview reads the DXF and turns the coordinates to WGS84 through PostGIS. Writes nothing. A design outside Indonesia
// (often the wrong zone) answers OUT_OF_REGION with the zone that would fit as `suggestedEpsg`.
func (s *Service) Preview(ctx context.Context, text, fileName string, epsg int) (Preview, error) {
	d, err := road.ParseDxfDesign(text)
	if err != nil {
		return Preview{}, designErr(ctx, err)
	}
	var raw [][2]float64
	for _, l := range d.Lines {
		raw = append(raw, l.Coords...)
	}
	for _, p := range d.Points {
		raw = append(raw, [2]float64{p.X, p.Y})
	}
	var sample *[2]float64
	if len(raw) > 0 {
		sample = &raw[0]
	}
	p, err := s.build(ctx, d, raw, sample, fileName, epsg)
	var ae *apperr.Error
	if errors.As(err, &ae) && ae.Code == apperr.CodeOutOfRegion {
		return Preview{}, apperr.New(ae.Code, ae.Message, nil).With("suggestedEpsg", s.suggestZone(ctx, sample, epsg))
	}
	return p, err
}

func (s *Service) build(ctx context.Context, d road.DesignResult, raw [][2]float64, sample *[2]float64, fileName string, epsg int) (Preview, error) {
	ll, err := toWgs84Many(ctx, s.pool, raw, epsg)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Message, transformErr) {
			return Preview{}, outOfRegion(ctx)
		}
		return Preview{}, fmt.Errorf("overlay: to wgs84: %w", err)
	}
	features := make([]Feature, 0, len(d.Lines)+len(d.Points))
	at := 0
	for _, l := range d.Lines {
		coords := slices.Clone(ll[at : at+len(l.Coords)])
		at += len(l.Coords)
		if l.Closed && len(coords) > 0 { // a closed ring repeats its first vertex so the line closes on the map
			coords = append(coords, coords[0])
		}
		features = append(features, Feature{Elev: l.Elev, Geometry: Geometry{Type: geomLine, Coords: coords}})
	}
	for _, p := range d.Points {
		features = append(features, Feature{Elev: p.Elev, Geometry: Geometry{Type: geomPoint, Coords: [][2]float64{ll[at]}}})
		at++
	}
	sum, err := summarize(ctx, features)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Name: previewName(fileName), Epsg: epsg, Sum: sum, Layers: layers(d), Features: features}
	p.OutsideSite = Outside(sum.Bounds)
	if p.OutsideSite {
		p.SuggestedEpsg = s.suggestZone(ctx, sample, epsg)
	}
	return p, nil
}

// previewName is `fileName.replace(/\.dxf$/i, ”).trim().slice(0, 80) || 'Desain'`.
func previewName(fileName string) string {
	const ext = ".dxf"
	if len(fileName) >= len(ext) && strings.EqualFold(fileName[len(fileName)-len(ext):], ext) {
		fileName = fileName[:len(fileName)-len(ext)]
	}
	if n := jsstr.Slice(jsstr.Trim(fileName), nameMax); n != "" {
		return n
	}
	return nameDefault
}

// layers is `[...new Set(layers)].sort()`: distinct, in UTF-16 code unit order like the JS default sort.
func layers(d road.DesignResult) []string {
	var out []string
	add := func(l string) {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	for _, l := range d.Lines {
		add(l.Layer)
	}
	for _, p := range d.Points {
		add(p.Layer)
	}
	slices.SortStableFunc(out, func(a, b string) int { return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b))) })
	return out
}

// tx runs fn in one transaction (the old db().begin).
func (s *Service) tx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, fn)
}

// storedFeature is a feature as createOverlaySchema keeps it (the jsonb column; Postgres orders the keys).
type storedFeature struct {
	Type       string         `json:"type"`
	Properties map[string]any `json:"properties"`
	Geometry   storedGeometry `json:"geometry"`
}

type storedGeometry struct {
	Type        string `json:"type"`
	Coordinates any    `json:"coordinates"`
}

func featuresJSON(features []Feature) ([]byte, error) {
	out := make([]storedFeature, len(features))
	for i, f := range features {
		var coords any = f.Geometry.Coords
		if f.Geometry.Type == geomPoint {
			coords = f.Geometry.Coords[0]
		}
		var elev any
		if f.Elev != nil {
			elev = *f.Elev
		}
		out[i] = storedFeature{Type: typeFeat, Properties: map[string]any{"elev": elev}, Geometry: storedGeometry{f.Geometry.Type, coords}}
	}
	return json.Marshal(struct {
		Type     string          `json:"type"`
		Features []storedFeature `json:"features"`
	}{typeFC, out})
}

func auditJSON(v any) []byte {
	b, _ := json.Marshal(v) // strings and ints only
	return b
}

// Create saves a preview; the client's data is checked again.
func (s *Service) Create(ctx context.Context, in CreateInput, actor string) (Row, error) {
	sum, err := summarize(ctx, in.Features)
	if err != nil {
		return Row{}, err
	}
	data, err := featuresJSON(in.Features)
	if err != nil {
		return Row{}, err
	}
	var row Row
	err = s.tx(ctx, func(tx pgx.Tx) error {
		r, err := insert(ctx, tx, insertRow{Name: in.Name, SourceName: in.FileName, Epsg: in.Epsg, Data: data, Sum: sum, Actor: actor})
		if err != nil {
			return err
		}
		row = r
		return audit(ctx, tx, actor, actionCreate, r.ID, auditJSON(struct {
			Name       string `json:"name"`
			SourceName string `json:"sourceName"`
			LineCount  int    `json:"lineCount"`
			PointCount int    `json:"pointCount"`
		}{r.Name, r.SourceName, r.LineCount, r.PointCount}))
	})
	if err != nil {
		return Row{}, err
	}
	s.announce(ctx, row.ID)
	return row, nil
}

// change locks the row (404 when it is gone), runs write and audits action with the name.
func (s *Service) change(ctx context.Context, id, action, actor string, write func(tx pgx.Tx) error) error {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		row, err := findForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.NotFound(ctx, i18n.Tr(ctx, "Overlay desain"))
		}
		if err := write(tx); err != nil {
			return err
		}
		return audit(ctx, tx, actor, action, id, auditJSON(struct {
			Name string `json:"name"`
		}{row.Name}))
	})
	if err != nil {
		return err
	}
	s.announce(ctx, id)
	return nil
}

// SetVisible shows or hides an overlay.
func (s *Service) SetVisible(ctx context.Context, id string, isVisible bool, actor string) error {
	action := actionHide
	if isVisible {
		action = actionShow
	}
	return s.change(ctx, id, action, actor, func(tx pgx.Tx) error { return setVisible(ctx, tx, id, isVisible) })
}

// Remove deletes an overlay for good.
func (s *Service) Remove(ctx context.Context, id, actor string) error {
	return s.change(ctx, id, actionDelete, actor, func(tx pgx.Tx) error { return remove(ctx, tx, id) })
}

// List is every overlay, newest first, without features.
func (s *Service) List(ctx context.Context) ([]Row, error) { return list(ctx, s.pool) }

// Visible is an overlay shown on the maps: id, name and the features as stored.
type Visible struct {
	ID, Name string
	Features []Feature
}

// storedRead is the jsonb of the features column read back.
type storedRead struct {
	Features []struct {
		Properties struct {
			Elev *float64 `json:"elev"`
		} `json:"properties"`
		Geometry struct {
			Type        string          `json:"type"`
			Coordinates json.RawMessage `json:"coordinates"`
		} `json:"geometry"`
	} `json:"features"`
}

// Visible is visible() of overlay.repository.ts: the shown overlays in upload order, for GET /api/site/map (C4a's
// siteMap: `{ basemap, overlays: await overlayRepo.visible() }`). Turn each with MapDTO.
func (s *Service) Visible(ctx context.Context) ([]Visible, error) {
	rows, err := visible(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := make([]Visible, len(rows))
	for i, r := range rows {
		var d storedRead
		if err := json.Unmarshal(r.Data, &d); err != nil {
			return nil, fmt.Errorf("overlay: features of %s: %w", r.ID, err)
		}
		v := Visible{ID: r.ID, Name: r.Name, Features: make([]Feature, len(d.Features))}
		for j, f := range d.Features {
			g := Geometry{Type: f.Geometry.Type}
			if g.Type == geomPoint {
				var c [2]float64
				err = json.Unmarshal(f.Geometry.Coordinates, &c)
				g.Coords = [][2]float64{c}
			} else {
				err = json.Unmarshal(f.Geometry.Coordinates, &g.Coords)
			}
			if err != nil {
				return nil, fmt.Errorf("overlay: coordinates of %s: %w", r.ID, err)
			}
			v.Features[j] = Feature{Elev: f.Properties.Elev, Geometry: g}
		}
		out[i] = v
	}
	return out, nil
}

// announce is the old afterCommit publish of `site_changed {kind: overlay, id}`: on a context that the client cannot
// cancel, at most 1 s, an error only logged (the data is saved).
func (s *Service) announce(ctx context.Context, id string) {
	ctx = context.WithoutCancel(ctx)
	_, err := redisx.Race(ctx, afterCommit, func(ctx context.Context) (struct{}, error) {
		ev := realtime.Event{Type: realtime.EventSiteChanged, Data: realtime.SiteChanged{Kind: realtime.SiteKindOverlay, ID: &id}}
		return struct{}{}, realtime.Publish(ctx, s.rdb, ev, "")
	})
	if err != nil {
		slog.WarnContext(ctx, "kabar overlay desain gagal, data sudah tersimpan", "err", err)
	}
}
