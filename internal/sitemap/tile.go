package sitemap

// GET /api/map/tiles/{id}/{z}/{x}/{y} (basemap.controller.ts tileController): outside the old proxy and handle(), with its
// own cookie check, so the tablet can load tiles too. Every refusal is an empty body: 401 without a session, 404 for a
// bad parameter or a missing file, 204 for a tile that is not in the file.

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/auth"
)

const (
	maxTileZoom = 20
	// sessionCacheTTL: a live session is trusted this long without a DB read (hundreds of tiles per screen, D-P5-10).
	sessionCacheTTL = 30 * time.Second
	// sessionCacheMax bounds the cache; past it the expired entries are dropped.
	sessionCacheMax = 4096
	tileCache       = "private, max-age=31536000, immutable"
)

var tileParamRe = regexp.MustCompile(`^\d{1,7}$`)

// TileHandler serves the tiles.
type TileHandler struct {
	tiles *Tiles
	store *auth.Store
	now   func() time.Time
	mu    sync.Mutex
	live  map[[sha256.Size]byte]time.Time // cookie hash -> trusted until
}

// NewTileHandler returns the tile route on the service's tiles and the session store.
func NewTileHandler(svc *Service, store *auth.Store) *TileHandler {
	return &TileHandler{tiles: svc.tiles, store: store, now: time.Now, live: map[[sha256.Size]byte]time.Time{}}
}

// TileInput is the four path parameters, read as text (checked like the old TILE_PARAMS).
type TileInput struct {
	ID string `path:"id" doc:"Base map id."`
	Z  string `path:"z"`
	X  string `path:"x"`
	Y  string `path:"y"`
}

// hasSession is hasSession: a live control room cookie, else a live tablet cookie. Cookie only, like the old route.
// Unlike the old cookie seal, a revoked or expired session is refused (D-P5-10: the old one kept loading for 13 h);
// the user's state and the operator_session do not matter, as before.
func (h *TileHandler) hasSession(ctx context.Context, r *http.Request) (bool, error) {
	for _, kind := range []auth.Kind{auth.KindControl, auth.KindTablet} {
		c, err := r.Cookie(kind.CookieName())
		if err != nil || c.Value == "" {
			continue
		}
		key := sha256.Sum256([]byte(string(kind) + ":" + c.Value))
		now := h.now()
		h.mu.Lock()
		until, hit := h.live[key]
		h.mu.Unlock()
		if hit && now.Before(until) {
			return true, nil
		}
		ok, err := h.store.Live(ctx, kind, c.Value)
		if err != nil {
			return false, err
		}
		if ok {
			h.remember(key, now)
			return true, nil
		}
	}
	return false, nil
}

func (h *TileHandler) remember(key [sha256.Size]byte, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.live) >= sessionCacheMax {
		for k, until := range h.live {
			if !now.Before(until) {
				delete(h.live, k)
			}
		}
	}
	h.live[key] = now.Add(sessionCacheTTL)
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
		r, w := humago.Unwrap(hctx)
		status, body := h.serve(ctx, r, in)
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

func (h *TileHandler) serve(ctx context.Context, r *http.Request, in *TileInput) (int, []byte) {
	ok, err := h.hasSession(ctx, r)
	if err != nil {
		slog.ErrorContext(ctx, "tile: cek sesi gagal", "err", err)
		return http.StatusInternalServerError, nil
	}
	if !ok {
		return http.StatusUnauthorized, nil
	}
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
