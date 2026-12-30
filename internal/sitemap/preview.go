package sitemap

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// SitePreviewAreaDTO is every work area of one kind as SVG paths.
type SitePreviewAreaDTO struct {
	Kind  string `json:"kind" enum:"loading,dumping"`
	Shape string `json:"shape" doc:"SVG path of the outlines."`
	Dots  string `json:"dots" doc:"SVG path with a zero-length line in the middle of each area."`
}

// SitePreviewDTO is the old SitePreview: the map of a site card as SVG paths.
type SitePreviewDTO struct {
	ViewBox []jsjson.Num         `json:"viewBox" nullable:"true" minItems:"4" maxItems:"4" doc:"x, y, width, height; null for a site without roads and areas."`
	Image   []jsjson.Num         `json:"image" nullable:"true" minItems:"4" maxItems:"4" doc:"x, y, width, height of the built-in base map image; null with an uploaded map."`
	Roads   string               `json:"roads" doc:"SVG path."`
	Areas   []SitePreviewAreaDTO `json:"areas"`
	Project []jsjson.Num         `json:"project" minItems:"4" maxItems:"4" doc:"west, north, kx, ky: x = (lon - west) * kx, y = (north - lat) * ky."`
}

// SitePreviewOutput is GET /api/site/preview.
type SitePreviewOutput struct {
	CacheControl string `header:"Cache-Control" doc:"private, max-age=300"`
	Body         struct {
		Data SitePreviewDTO `json:"data"`
	}
}

const (
	// previewSize is the longest side of the content in SVG units. Points are rounded to 1 unit, so the paths are small.
	previewSize = 1000
	previewPad  = 80
	halfTurnDeg = 180
	half        = 0.5
)

// previewKinds are the areas of the picture, in drawing order.
var previewKinds = []string{"loading", "dumping"}

// previewArea is one geofence: its type and its MultiPolygon.
type previewArea struct {
	kind   string
	coords [][][][]float64
}

// projection places lon and lat on the picture: flat, which is enough for a small image of one site.
type projection struct{ west, north, shrink, scale float64 }

func (p projection) x(lng float64) int { return int(jsmath.Round((lng - p.west) * p.shrink * p.scale)) }
func (p projection) y(lat float64) int { return int(jsmath.Round((p.north - lat) * p.scale)) }

// line is the SVG path of the points; a point that lands on the one before it after rounding is left out.
func (p projection) line(points [][]float64) string {
	xy := make([]string, len(points))
	for i, c := range points {
		xy[i] = strconv.Itoa(p.x(c[0])) + " " + strconv.Itoa(p.y(c[1]))
	}
	return "M" + strings.Join(slices.Compact(xy), "L")
}

// middle is a zero-length line in the middle of the ring: an area of 70 m is invisible on a site of 40 km, so its middle
// is drawn at a fixed screen size.
func (p projection) middle(ring [][]float64) string {
	x0, x1, y0, y1 := math.MaxInt, math.MinInt, math.MaxInt, math.MinInt
	for _, c := range ring {
		x, y := p.x(c[0]), p.y(c[1])
		x0, x1, y0, y1 = min(x0, x), max(x1, x), min(y0, y), max(y1, y)
	}
	mid := func(a, b int) string { return strconv.Itoa(int(jsmath.Round(float64(a+b) * half))) }
	return "M" + mid(x0, x1) + " " + mid(y0, y1) + "h0"
}

// area is every ring of one kind as paths.
func (p projection) area(kind string, areas []previewArea) SitePreviewAreaDTO {
	var shape, dots strings.Builder
	for _, a := range areas {
		if a.kind != kind {
			continue
		}
		for _, polygon := range a.coords {
			if len(polygon) > 0 && len(polygon[0]) > 0 {
				shape.WriteString(p.line(polygon[0]) + "Z")
				dots.WriteString(p.middle(polygon[0]))
			}
		}
	}
	return SitePreviewAreaDTO{Kind: kind, Shape: shape.String(), Dots: dots.String()}
}

// previewPoints is every point the picture has to fit: the roads and the shown areas.
func previewPoints(roads [][][]float64, areas []previewArea) [][]float64 {
	all := slices.Concat(roads...)
	for _, a := range areas {
		if slices.Contains(previewKinds, a.kind) {
			for _, polygon := range a.coords {
				all = append(all, slices.Concat(polygon...)...)
			}
		}
	}
	return all
}

// buildPreview is buildPreview (preview.ts): roads and work areas as SVG paths, north up; image is the box of the built-in
// base map (west, south, east, north), nil without one.
func buildPreview(image []float64, roads [][][]float64, areas []previewArea) SitePreviewDTO {
	out := SitePreviewDTO{Areas: []SitePreviewAreaDTO{}, Project: nums([]float64{0, 0, 0, 0})}
	all := previewPoints(roads, areas)
	if len(all) == 0 {
		return out
	}
	w, s, e, n := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, c := range all {
		w, e, s, n = min(w, c[0]), max(e, c[0]), min(s, c[1]), max(n, c[1])
	}
	shrink := math.Cos((s + n) / 2 * math.Pi / halfTurnDeg)
	span := max((e-w)*shrink, n-s)
	if span == 0 {
		span = 1
	}
	p := projection{west: w, north: n, shrink: shrink, scale: previewSize / span}
	box := func(v ...int) []jsjson.Num {
		b := make([]jsjson.Num, len(v))
		for i, x := range v {
			b[i] = jsjson.Num(x)
		}
		return b
	}
	out.ViewBox = box(-previewPad, -previewPad, p.x(e)+2*previewPad, p.y(s)+2*previewPad)
	if image != nil {
		x, y := p.x(image[0]), p.y(image[3])
		out.Image = box(x, y, p.x(image[2])-x, p.y(image[1])-y)
	}
	for _, r := range roads {
		out.Roads += p.line(r)
	}
	for _, kind := range previewKinds {
		if a := p.area(kind, areas); a.Shape != "" {
			out.Areas = append(out.Areas, a)
		}
	}
	out.Project = nums([]float64{w, n, p.shrink * p.scale, p.scale})
	return out
}

// Preview is the picture of the site card: the active roads and work areas.
func (s *Service) Preview(ctx context.Context) (SitePreviewDTO, error) {
	roads, areas, err := previewShapes(ctx, s.pool)
	if err != nil {
		return SitePreviewDTO{}, err
	}
	uploaded, err := active(ctx, s.pool)
	if err != nil {
		return SitePreviewDTO{}, err
	}
	var image []float64
	if uploaded == nil { // shortcut: an uploaded map is tiles, the card then shows only roads and areas; use a tile when asked
		b := siteconfig.Meta(sitestate.From(ctx).Profile).Bounds
		image = b[:]
	}
	return buildPreview(image, roads, areas), nil
}

// Preview is GET /api/site/preview.
func (h *Handler) Preview(ctx context.Context, _ *struct{}) (*SitePreviewOutput, error) {
	d, err := h.svc.Preview(ctx)
	if err != nil {
		return nil, err
	}
	out := &SitePreviewOutput{CacheControl: "private, max-age=300"}
	out.Body.Data = d
	return out, nil
}
