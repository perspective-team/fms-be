package httpx_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

type aliasOut struct {
	Body struct {
		At  jsjson.Time `json:"at"`
		Val jsjson.Num  `json:"val"`
	}
}

// Huma documents jsjson.Time as a date-time string and jsjson.Num as a number (not as empty objects).
func TestJSJSONTypesInOpenAPI(t *testing.T) {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	huma.Get(api, "/alias", func(context.Context, *empty) (*aliasOut, error) { return &aliasOut{}, nil })
	rec := do(t, mux, "GET", "/openapi.json", "", nil)
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Type   string `json:"type"`
					Format string `json:"format"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	props := doc.Components.Schemas["AliasOutBody"].Properties
	if at := props["at"]; at.Type != "string" || at.Format != "date-time" {
		t.Errorf("at = %+v, want string date-time", at)
	}
	if val := props["val"]; val.Type != "number" {
		t.Errorf("val = %+v, want number", val)
	}
}
