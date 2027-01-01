package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/site"
	"github.com/perspective-team/fms-be/internal/sse"
)

// ownCheckRE is OWN_CHECK (A:proxy.ts): routes of a site without a control room login. The tablet has its own session and
// the map files take two kinds of cookies; both are checked by the route.
var ownCheckRE = regexp.MustCompile(`^/api/(?:tablet|map/(?:tiles|site|layout))(?:/|$)`)

// siteHeader was how the old proxy named the site to the routes. A client can only try to forge it, so it is dropped.
const siteHeader = "X-FMS-Site"

// front is the entry of every request (the API half of A:proxy.ts): it reads the site from the address, checks that the
// account may open it, and passes the request without the site to the routes of that site. The routes check the access
// once more.
type front struct {
	core  *auth.Core
	sites *siteSets
	// global is the route set without a site, spec serves /openapi.json for all routes.
	global, spec http.Handler
	legacySite   string // LEGACY_TABLET_SITE
}

func (f *front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	escaped := r.URL.EscapedPath()
	if isSpecPath(escaped) {
		f.spec.ServeHTTP(w, r)
		return
	}
	id, rest := site.SplitPath(escaped)
	// the routes match on the decoded path (`/%61pi` is `/api`), so the decision is made on it too
	route, err := url.PathUnescape(rest)
	if err != nil || path.Clean(route) != strings.TrimSuffix(route, "/") && route != "/" {
		f.global.ServeHTTP(w, r) // `..` or `//`: not cleaned up, a second look could pick another site; no route has them
		return
	}
	in := r.Clone(r.Context())
	in.Header.Del(siteHeader)
	in.URL.Path, in.URL.RawPath = route, rest
	f.route(w, in, id, route)
}

// route picks the routes for a request that has the site id (empty: none) taken off its address.
func (f *front) route(w http.ResponseWriter, r *http.Request, id, route string) {
	switch isAPI := route == "/api" || strings.HasPrefix(route, "/api/"); {
	case !isAPI, id == "" && (site.IsGlobalPath(route) || route == uiContextPath):
		f.global.ServeHTTP(w, r)
	case id == "" && ownCheckRE.MatchString(route):
		f.serveSite(w, r, f.legacySite)
	case id == "" || site.IsGlobalPath(route):
		f.refuse(w, r, auth.SiteNotFound(r.Context()))
	case ownCheckRE.MatchString(route) || route == uiContextPath:
		f.serveSite(w, r, id)
	default:
		s, _, err := f.core.Authorize(r.Context(), auth.RequestToken(r, auth.KindControl), id, r.Method)
		if err != nil {
			f.refuse(w, r, auth.AsError(r.Context(), err))
			return
		}
		f.serveSite(w, r.WithContext(auth.WithSession(r.Context(), s)), id)
	}
}

func (f *front) serveSite(w http.ResponseWriter, r *http.Request, id string) {
	h, err := f.sites.handler(r.Context(), id)
	switch {
	case err != nil:
		f.refuse(w, r, auth.AsError(r.Context(), err))
	case h == nil:
		f.refuse(w, r, auth.SiteNotFound(r.Context()))
	default:
		h.ServeHTTP(w, r)
	}
}

func (f *front) refuse(w http.ResponseWriter, r *http.Request, e *apperr.Error) {
	sse.WriteError(w, r, e)
}

// handler returns the routes of an active site, nil when there is no such site.
func (s *siteSets) handler(ctx context.Context, id string) (http.Handler, error) {
	row, ok, err := s.list.Active(ctx, id)
	if err != nil || !ok {
		return nil, err
	}
	set, err := s.get(ctx, row)
	if err != nil {
		slog.ErrorContext(ctx, "site tidak bisa dibuka", "site", id, "err", err, "request_id", httpx.RequestIDFrom(ctx))
		return nil, err
	}
	return set.handler, nil
}
