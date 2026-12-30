package road

import (
	"compress/gzip"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	seedload "github.com/perspective-team/fms-be/internal/seed" // handler_test.go has a func seed
	"github.com/perspective-team/fms-be/internal/seed/seedtest"
)

const bkaFixture = "../../db/fixtures/bka.sql.gz"

// seedGraph is the road graph of the seed of handler_test.go plus an isolated node N9. Roads: E1 N1-N2 (1111.9 m, two
// way), E2 N2-N3 (inactive, so no route uses it), E3 N1-N3 (300.5 m, two way).
func seedGraph(t *testing.T) *geo.RoadGraph {
	t.Helper()
	pool := migratetest.Migrated(t)
	seed(t, pool)
	if _, err := pool.Exec(t.Context(), `INSERT INTO road_node (id, kind, name, geom)
	  VALUES ('N9', 'junction', 'N9', ST_SetSRID(ST_MakePoint(116.9, -0.7), 4326))`); err != nil {
		t.Fatal(err)
	}
	g, err := buildGraph(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// routeBetween returns null (here false) for the same node, a node the graph does not have, and nodes that are not
// connected (M:routes/road-graph.ts:64).
func TestRouteBetweenSameNode(t *testing.T) {
	g := seedGraph(t)
	for _, c := range [][2]string{{"N1", "N1"}, {"N1", "NOPE"}, {"NOPE", "N1"}, {"NOPE", "NOPE"}, {"N1", "N9"}, {"N9", "N1"}} {
		if r, ok := RouteBetween(g, c[0], c[1]); ok {
			t.Errorf("RouteBetween(%s, %s) = %+v, want none", c[0], c[1], r)
		}
	}
}

// The length is the sum of the stored length_m of the edges (not the geometry), rounded to 0.1; coordinates are the
// path points rounded to 7 decimals. N2 to N3 goes round the inactive E2: E1 backwards, then E3.
func TestRouteBetweenSeed(t *testing.T) {
	g := seedGraph(t)
	r, ok := RouteBetween(g, "N2", "N3")
	if !ok {
		t.Fatal("no route N2 to N3")
	}
	wantEdges := []geo.EdgeRef{{Edge: "E1", Dir: geo.DirReverse}, {Edge: "E3", Dir: geo.DirForward}}
	if !slices.Equal(r.Edges, wantEdges) {
		t.Errorf("Edges = %v, want %v", r.Edges, wantEdges)
	}
	if want := []string{"N2", "N1", "N3"}; !slices.Equal(r.NodeIDs, want) {
		t.Errorf("NodeIDs = %v, want %v", r.NodeIDs, want)
	}
	if r.LengthM != 1412.4 { // 1111.9 + 300.5, a float sum that is not exactly 1412.4 before rounding
		t.Errorf("LengthM = %v, want 1412.4", r.LengthM)
	}
	// E3 in the seed ends at 116.8512345678, -0.6187654321 (not at N3): the path follows the geometry
	want := [][2]float64{{116.85, -0.61}, {116.85, -0.62}, {116.8512346, -0.6187654}}
	if !slices.Equal(r.Coordinates, want) {
		t.Errorf("Coordinates = %v, want %v", r.Coordinates, want)
	}
}

func loadBka(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	open := func() *gzip.Reader {
		f, err := os.Open(bkaFixture)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		return gz
	}
	head, err := seedload.ReadHeader(open())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seedload.Load(t.Context(), migratetest.SiteAdmin(t, pool), open(), head.Anchor); err != nil {
		t.Fatalf("load bka: %v", err)
	}
	seedtest.Accounts(t, pool)
}

// Every seeded bka route, asked again as the shortest route between its two end nodes: the length is a multiple of
// 0.1 and equals the exact SQL sum of the stored length_m of the edges returned, the nodes chain up, and the
// coordinates have at most 7 decimals.
func TestRouteBetweenLength(t *testing.T) {
	pool := migratetest.Migrated(t)
	loadBka(t, pool)
	g, err := buildGraph(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(t.Context(), `SELECT id, from_node, to_node FROM route WHERE from_node IS NOT NULL AND to_node IS NOT NULL ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	type pair struct{ id, from, to string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.from, &p.to); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, p)
	}
	rows.Close()
	if len(pairs) == 0 {
		t.Fatal("the bka fixture has no routes")
	}
	found := 0
	for _, p := range pairs {
		r, ok := RouteBetween(g, p.from, p.to)
		if !ok {
			continue
		}
		found++
		checkBkaRoute(t, pool, p.id, p.from, p.to, r)
	}
	if found == 0 {
		t.Fatal("no bka route found its way")
	}
}

func checkBkaRoute(t *testing.T, pool *pgxpool.Pool, id, from, to string, r Between) {
	t.Helper()
	ids := make([]string, len(r.Edges))
	for i, e := range r.Edges {
		ids[i] = e.Edge
	}
	var sum float64
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(sum(s.length_m), 0)::float8 FROM unnest($1::text[]) AS e(id)
	  JOIN road_segment s ON s.id = e.id`, ids).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	if math.Abs(r.LengthM-sum) > 1e-6 || r.LengthM != math.Round(r.LengthM*10)/10 {
		t.Errorf("%s: LengthM = %v, want %v (multiple of 0.1)", id, r.LengthM, sum)
	}
	if len(r.NodeIDs) != len(r.Edges)+1 || r.NodeIDs[0] != from || r.NodeIDs[len(r.NodeIDs)-1] != to {
		t.Errorf("%s: NodeIDs = %v", id, r.NodeIDs)
	}
	if len(r.Coordinates) < len(r.Edges)+1 {
		t.Errorf("%s: %d coordinates for %d edges", id, len(r.Coordinates), len(r.Edges))
	}
	for _, c := range r.Coordinates {
		for _, v := range c {
			if v != math.Round(v*1e7)/1e7 {
				t.Errorf("%s: coordinate %v has more than 7 decimals", id, v)
			}
		}
	}
}
