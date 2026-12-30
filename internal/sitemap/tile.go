package sitemap

// GET /api/map/tiles/{id}/{z}/{x}/{y} (basemap.controller.ts tileController): outside the old handle(), behind the map
// session check, so the tablet can load tiles too. Without a session: the JSON 404 of an unknown site. The rest is an
// empty body: 404 for a bad parameter or a missing file, 204 for a tile that is not in the file.

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
)

const (
	maxTileZoom = 20
	tileCache   = "private, max-age=31536000, immutable"
)

var tileParamRe = regexp.MustCompile(`^\d{1,7}$`)

// TileHandler serves the tiles.
type TileHandler struct {
	tiles *Tiles
}

// NewTileHandler returns the tile route on the service's tiles.
func NewTileHandler(svc *Service) *TileHandler {
	return &TileHandler{tiles: svc.tiles}
}

// TileInput is the four path parameters, read as text (checked like the old TILE_PARAMS).
type TileInput struct {
	ID string `path:"id" doc:"Base map id."`
	Z  string `path:"z"`
	X  string `path:"x"`
	Y  string `path:"y"`
}

// tileNum is the parameter as a number, -1 when it is not 1 to 7 digits (NaN fails every comparison in the old code).
func tileNum(s string) int {
	if !tileParamRe.MatchString(s) {
		return -1
	}
	n, _ := strconv.Atoi(s) //nolint:errcheck // 1 to 7 digits always parse
	return n
}

// Tile is the tile route.
func (h *TileHandler) Tile(ctx context.Context, in *TileInput) (*huma.StreamResponse, error) {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		_, w := humago.Unwrap(hctx)
		status, body := h.serve(ctx, in)
		if body == nil {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "image/webp")
		w.Header().Set("Cache-Control", tileCache)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}}, nil
}

func (h *TileHandler) serve(ctx context.Context, in *TileInput) (int, []byte) {
	z, x, y := tileNum(in.Z), tileNum(in.X), tileNum(in.Y)
	if !parseID(in.ID) || z < 0 || x < 0 || y < 0 || z > maxTileZoom || x >= 1<<z || y >= 1<<z {
		return http.StatusNotFound, nil
	}
	if !h.tiles.Exists(in.ID) {
		return http.StatusNotFound, nil
	}
	tile, err := h.tiles.Read(ctx, in.ID, z, x, y)
	if err != nil {
		slog.ErrorContext(ctx, "tile: baca gagal", "id", in.ID, "err", err)
		return http.StatusInternalServerError, nil
	}
	if tile == nil {
		return http.StatusNoContent, nil
	}
	return http.StatusOK, tile
}
