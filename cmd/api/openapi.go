package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/shiftplan"
	"github.com/perspective-team/fms-be/internal/site"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/sse"
)

// openAPI is the spec of every route.
func openAPI() (*huma.OpenAPI, error) {
	_, oapi, err := specMux()
	return oapi, err
}

// specMux registers every route, with and without a site, on one mux with no Postgres and no Redis: the spec at
// /openapi.json covers the whole API, while the running api has a route set per site. Registration only builds handlers;
// only the spec paths of this mux may be served (isSpecPath). A Huma panic (two Go types with one schema name) is the
// error.
func specMux() (mux *http.ServeMux, oapi *huma.OpenAPI, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("openapi: %v", r)
		}
	}()
	mux = http.NewServeMux()
	api := httpx.NewAPI(mux)
	hub := sse.NewHub(nil, "", slog.Default())
	defer hub.Close()
	core := auth.NewCore(nil, nil, site.NewList(nil), config.Config{})
	registerCoreRoutes(api, coreDeps{core: core})
	registerSiteRoutes(api, mux, deps{
		site: sitestate.NewProvider(nil, nil), store: auth.NewStore(core, "", nil, nil), hub: hub,
		roads: road.NewGraphCache(nil), ui: shiftplan.NewUIContext(core, ""),
	})
	// the hand-written spec parts (security, the two SSE streams, tablet errors), cmd/api/apidoc.go
	documentAPI(api.OpenAPI())
	return mux, api.OpenAPI(), nil
}

// isSpecPath reports whether Huma serves path itself: the spec and its schemas.
func isSpecPath(path string) bool {
	return strings.HasPrefix(path, "/openapi") || strings.HasPrefix(path, "/schemas/")
}

// writeOpenAPI prints the spec as indented JSON (docs/api/openapi.json, `make openapi`).
func writeOpenAPI(w io.Writer) error {
	oapi, err := openAPI()
	if err != nil {
		return err
	}
	// huma.OpenAPI.MarshalJSON escapes HTML itself, so its output is decoded once (UseNumber keeps number text) and
	// written again without escaping: "<token>" and "<=" stay readable.
	raw, err := json.Marshal(oapi)
	if err != nil {
		return fmt.Errorf("openapi: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("openapi: %w", err)
	}
	enc := json.NewEncoder(w) // Encode ends with the newline
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("openapi: %w", err)
	}
	return nil
}
