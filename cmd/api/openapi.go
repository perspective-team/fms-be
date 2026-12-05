package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/sse"
)

// openAPI registers every route on a throwaway mux with no Postgres and no Redis (registration only builds handlers;
// nothing dials until a request comes) and returns the spec. A Huma panic (two Go types with one schema name) is the
// error.
func openAPI() (oapi *huma.OpenAPI, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("openapi: %v", r)
		}
	}()
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	hub := sse.NewHub(nil, slog.Default())
	defer hub.Close()
	registerRoutes(api, mux, deps{
		site: sitestate.NewProvider(nil, nil), store: auth.NewStore(nil, nil, config.Config{}), hub: hub,
		roads: road.NewGraphCache(nil),
	})
	return api.OpenAPI(), nil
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
