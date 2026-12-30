package sitemap

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

func square(w, s, size float64) [][][][]float64 {
	return [][][][]float64{{{{w, s}, {w + size, s}, {w + size, s + size}, {w, s + size}, {w, s}}}}
}

// Ported from preview.test.ts: north is up, the content fits 1000 units and the base map sits on the same coordinates.
func TestBuildPreview(t *testing.T) {
	d := buildPreview([]float64{-1, -1, 3, 2},
		[][][]float64{{{0, 0}, {0.0001, 0}, {2, 1}}},
		[]previewArea{{"loading", square(0, 0, 0.1)}, {"restricted", square(50, 50, 1)}})
	if want := nums([]float64{-80, -80, 1160, 660}); !reflect.DeepEqual(d.ViewBox, want) {
		t.Errorf("viewBox = %v", d.ViewBox)
	}
	if d.Roads != "M0 500L1000 0" {
		t.Errorf("roads = %q", d.Roads)
	}
	if want := nums([]float64{-500, -500, 2000, 1500}); !reflect.DeepEqual(d.Image, want) {
		t.Errorf("image = %v", d.Image)
	}
	if want := []SitePreviewAreaDTO{{Kind: "loading", Shape: "M0 500L50 500L50 450L0 450L0 500Z", Dots: "M25 475h0"}}; !reflect.DeepEqual(d.Areas, want) {
		t.Errorf("areas = %+v", d.Areas)
	}
	// a unit is placed with the same formula as the roads
	west, north, kx, ky := float64(d.Project[0]), float64(d.Project[1]), float64(d.Project[2]), float64(d.Project[3])
	if x, y := (2-west)*kx, (north-0)*ky; x < 999.5 || x > 1000.5 || y < 499.5 || y > 500.5 {
		t.Errorf("project = %v: unit at %v %v", d.Project, x, y)
	}
}

// GET /api/site/preview: any login, cached 5 minutes, only active roads and areas; the built-in map image is left out
// when an uploaded base map is active.
func TestPreviewRoute(t *testing.T) {
	e := newEnv(t)
	get := req{method: http.MethodGet, path: "/api/site/preview"}
	e.expect(t, get, http.StatusUnauthorized, unauthorized)
	get.cookie = control(e.safety)
	e.expect(t, get, http.StatusOK, `{"data":{"viewBox":null,"image":null,"roads":"","areas":[],"project":[0,0,0,0]}}`)

	for _, q := range []string{
		`INSERT INTO road_node (id, kind, name, geom) VALUES ('A', 'junction', 'A', ST_SetSRID(ST_MakePoint(0, 0), 4326)), ('B', 'junction', 'B', ST_SetSRID(ST_MakePoint(2, 1), 4326))`,
		`INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m, is_active, geom) VALUES
		   ('S1', 'R', 'R', 'A', 'B', 'haul', 100, 40, 20, true, ST_GeomFromText('LINESTRING(0 0, 2 1)', 4326)),
		   ('S2', 'R', 'R', 'A', 'B', 'haul', 100, 40, 20, false, ST_GeomFromText('LINESTRING(0 0, 9 9)', 4326))`,
		`INSERT INTO geofence (id, name, type, is_active, geom) VALUES
		   ('GF-DP-01', 'Disposal', 'dumping', true, ST_Multi(ST_MakeEnvelope(1.9, 0.9, 2, 1, 4326))),
		   ('GF-LZ-01', 'Front', 'loading', false, ST_Multi(ST_MakeEnvelope(20, 20, 21, 21, 4326)))`,
	} {
		if _, err := e.pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	code, header, body := e.do(t, get)
	if code != http.StatusOK || header.Get("Cache-Control") != "private, max-age=300" {
		t.Fatalf("%d %v %s", code, header, body)
	}
	d := previewData(t, body)
	if d.Roads != "M0 500L1000 0" || len(d.Areas) != 1 || d.Areas[0].Kind != "dumping" || len(d.Image) != 4 {
		t.Errorf("preview = %+v", d)
	}
	insert(t, e.pool, "BM-9001", StatusReady, true)
	if _, _, body = e.do(t, get); previewData(t, body).Image != nil {
		t.Errorf("image with an uploaded map: %s", body)
	}
}

func previewData(t *testing.T, body []byte) SitePreviewDTO {
	t.Helper()
	var out struct{ Data SitePreviewDTO }
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	return out.Data
}
