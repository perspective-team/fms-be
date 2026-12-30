package sitemap

import "github.com/perspective-team/fms-be/internal/jsjson"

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
