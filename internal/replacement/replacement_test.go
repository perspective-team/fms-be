package replacement

// Port of M:replacements/replacements.service.test.ts (one Go test per `it`), plus TestUpdateStaleReturn and
// TestAccessReplacements. The database is the bka fixture (db/fixtures/bka.sql.gz, the data the old tests ran on); the
// live snapshot is the old liveSnapshotJson: every unit of units.json at its initial road node, operating.

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/fleet"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	simNow     = "2026-12-07T02:00:00.000Z"
	dispatcher = "dispatcher"
)

type env struct {
	pool       *pgxpool.Pool
	rdb        *redis.Client
	rec        *redisrec.Recorder
	bds        *breakdown.Service
	svc        *Service
	h          http.Handler
	dispatcher string
	safety     string
}

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ensure(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}

func appErr(t *testing.T, err error, code apperr.Code) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
	return ae
}

func wantCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	_ = appErr(t, err, code)
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	mustOK(t, e.pool.QueryRow(t.Context(), q, args...).Scan(&n))
	return n
}

func (e *env) text(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s string
	mustOK(t, e.pool.QueryRow(t.Context(), q, args...).Scan(&s))
	return s
}

// liveSnapshot is the old liveSnapshotJson(over): every unit of units.json at its initial node, operating, `over` per unit.
func liveSnapshot(t *testing.T, pool *pgxpool.Pool, over map[string]string) string {
	t.Helper()
	raw, err := os.ReadFile("../siteconfig/data/master/units.json")
	mustOK(t, err)
	var file struct {
		Units []struct {
			ID      string `json:"id"`
			Initial struct {
				Node string `json:"node"`
			} `json:"initial"`
		} `json:"units"`
	}
	mustOK(t, json.Unmarshal(raw, &file))
	nodes := map[string][2]float64{}
	rows, err := pool.Query(t.Context(), `SELECT id, ST_X(geom), ST_Y(geom) FROM road_node`)
	mustOK(t, err)
	for rows.Next() {
		var id string
		var lon, lat float64
		mustOK(t, rows.Scan(&id, &lon, &lat))
		nodes[id] = [2]float64{lon, lat}
	}
	rows.Close()
	list := []map[string]any{}
	for _, u := range file.Units {
		st := "operating"
		if s, ok := over[u.ID]; ok {
			st = s
		}
		c := nodes[u.Initial.Node]
		list = append(list, map[string]any{"id": u.ID, "lat": c[1], "lon": c[0], "st": st, "loc": u.Initial.Node})
	}
	b, err := json.Marshal(list)
	mustOK(t, err)
	return string(b)
}

func newEnv(t *testing.T, over map[string]string) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	f, err := os.Open("../../db/fixtures/bka.sql.gz")
	mustOK(t, err)
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	mustOK(t, err)
	_, err = seed.Load(t.Context(), pool, gz, time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC))
	mustOK(t, err)
	e := &env{pool: pool, rdb: testenv.Redis(t)}
	ctx := context.WithoutCancel(t.Context())
	clear := func() { e.rdb.Del(ctx, "evt:ops", "sim:clock", "live:snapshot") }
	clear()
	t.Cleanup(clear)
	e.rdb.HSet(ctx, "sim:clock", "simTime", simNow)
	e.rdb.Set(ctx, "live:snapshot", liveSnapshot(t, pool, over), 0)
	e.rec = redisrec.Attach(e.rdb)
	roads := road.NewGraphCache(pool)
	e.bds = breakdown.NewService(pool, e.rdb)
	orders := dispatch.NewAPIService(pool, e.rdb, e.bds.OpenForUnit).WithRoads(roads)
	e.svc = NewService(pool, e.rdb, orders, fleet.NewService(pool, e.rdb, orders, roads), roads, e.bds.OpenForUnit)

	e.exec(t, `INSERT INTO app_user (id, full_name, role, password_hash) VALUES ('safety', 'Dewi', 'safety', 'x') ON CONFLICT DO NOTHING`)
	store := auth.NewStore(pool, e.rdb, config.Config{})
	for user, dst := range map[string]*string{dispatcher: &e.dispatcher, "safety": &e.safety} {
		tok, err := store.IssueControl(ctx, user)
		mustOK(t, err)
		*dst = tok
	}
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, e.rdb)))
	RegisterRoutes(api, NewHandler(e.svc), store)
	e.h = httpx.Wrap(mux)
	return e
}

func (e *env) do(t *testing.T, method, path, body, token string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w.Code, strings.TrimSpace(w.Body.String())
}

// openBreakdown is the old setup: earlier open breakdowns of the unit resolved, then a new one.
func (e *env) openBreakdown(t *testing.T, unit string) int64 {
	t.Helper()
	e.resolveAll(t, unit)
	var id int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO breakdown (unit_id, category_code, source, location_label, reported_at)
		VALUES ($1, 'B01', 'tablet', 'HR-01 KM 5,0', $2) RETURNING id`, unit, simNow).Scan(&id)
	mustOK(t, err)
	return id
}

func (e *env) resolveAll(t *testing.T, unit string) {
	t.Helper()
	e.exec(t, `UPDATE breakdown SET status = 'resolved', resolved_at = $2 WHERE unit_id = $1 AND status <> 'resolved'`, unit, simNow)
}

func (e *env) resolve(t *testing.T, id int64) {
	t.Helper()
	e.exec(t, `UPDATE breakdown SET status = 'resolved', resolved_at = $2 WHERE id = $1`, id, simNow)
}

func (e *env) card(t *testing.T, id int64) breakdown.BreakdownDTO {
	t.Helper()
	list, err := e.bds.List(t.Context(), breakdown.ListFilter{Since: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)})
	mustOK(t, err)
	i := slices.IndexFunc(list, func(b breakdown.BreakdownDTO) bool { return b.ID == id })
	if i < 0 {
		t.Fatalf("breakdown %d not on the board", id)
	}
	return list[i]
}

func (e *env) published(t *testing.T, sub string) bool {
	t.Helper()
	return slices.ContainsFunc(e.rec.Lines(), func(l string) bool { return strings.Contains(l, sub) })
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func truckPlan(t *testing.T, v ReplacementViewDTO) ReplacementTruckPlanDTO {
	t.Helper()
	p, ok := v.Plan.(ReplacementTruckPlanDTO)
	if v.Kind != KindTruck || !ok {
		t.Fatalf("kind %s", v.Kind)
	}
	return p
}

func loaderPlan(t *testing.T, v ReplacementViewDTO) ReplacementLoaderPlanDTO {
	t.Helper()
	p, ok := v.Plan.(ReplacementLoaderPlanDTO)
	if v.Kind != KindLoader || !ok {
		t.Fatalf("kind %s", v.Kind)
	}
	return p
}

var dt204 = map[string]string{"DT-204": "breakdown"}

// "kandidat untuk DT-204: konteks F2, kandidat dari F1, FMX tidak bisa dipakai"
func TestTruckCandidates(t *testing.T) {
	e := newEnv(t, dt204)
	e.openBreakdown(t, "DT-204")
	v, err := e.svc.Replacements(t.Context(), "DT-204")
	mustOK(t, err)
	p := truckPlan(t, v)
	ensure(t, v.Fleet.ID == "F2", "fleet %s", v.Fleet.ID)
	ensure(t, math.Abs(float64(p.Context.MFWithout)-1.198) < 0.0005 && p.Context.Enough, "context %+v", p.Context)
	// standby spare trucks first, then trucks of other fleets
	ensure(t, len(p.Candidates) > 0 && p.Candidates[0].Group == "standby", "first candidate %+v", p.Candidates)
	i := slices.IndexFunc(p.Candidates, func(c ReplacementTruckCandidateDTO) bool { return c.Group == "other_fleet" })
	ensure(t, i >= 0 && p.Candidates[i].Source.FleetID == "F1" && p.Candidates[i].EtaMin != nil, "other fleet candidate %d", i)
	ensure(t, slices.Contains(p.Unavailable, ReplacementUnavailableDTO{"DT-305", "FMX440-8x4", "model_incompatible"}), "unavailable %+v", p.Unavailable)
}

// "tugaskan: truk rusak keluar dari fleet, pengganti dapat perintah, kedua kali ditolak"
func TestReplaceTruck(t *testing.T) {
	e := newEnv(t, dt204)
	bd := e.openBreakdown(t, "DT-204")
	e.rec.Reset()
	res, err := e.svc.Replace(t.Context(), ReplaceInput{"DT-204", "DT-107"}, dispatcher)
	mustOK(t, err)
	ensure(t, res.Kind == KindTruck && res.BreakdownID == bd && res.Order != nil, "result %+v", res)
	var fleetID *string
	var asgBd int64
	var reason string
	err = e.pool.QueryRow(t.Context(), `SELECT fleet_id, breakdown_id, reason FROM fleet_assignment WHERE unit_id = 'DT-204' AND ended_at IS NULL`).Scan(&fleetID, &asgBd, &reason)
	mustOK(t, err)
	ensure(t, fleetID == nil && asgBd == bd && reason == "Breakdown #"+itoa(bd)+", diganti DT-107", "assignment %v %d %q", fleetID, asgBd, reason)
	var kind, of, target string
	err = e.pool.QueryRow(t.Context(), `SELECT kind, fleet_id, target->>'replaces' FROM dispatch_order WHERE unit_id = 'DT-107' AND status = 'sent'`).Scan(&kind, &of, &target)
	mustOK(t, err)
	ensure(t, kind == "assign_fleet" && of == "F2" && target == "DT-204", "order %s %s %s", kind, of, target)
	ensure(t, e.published(t, `"type":"fleet_assigned","unitId":"DT-204","fleetId":null`), "no fleet_assigned: %q", e.rec.Lines())
	ensure(t, e.published(t, `PUBLISH cmd:sim {"cmd":"assign_fleet","unitId":"DT-204","fleetId":null}`), "no sim assign_fleet: %q", e.rec.Lines())
	ensure(t, e.published(t, `{"type":"site_changed","data":{"kind":"fleets","id":"F2"}}`), "no site_changed")

	_, err = e.svc.Replace(t.Context(), ReplaceInput{"DT-204", "DT-107"}, dispatcher)
	wantCode(t, err, apperr.CodeReplaceNoFleet)
	ensure(t, e.count(t, `SELECT count(*)::int FROM dispatch_order WHERE kind = 'assign_fleet' AND status <> 'cancelled' AND (target->>'breakdownId')::bigint = $1`, bd) == 1, "more than one order")
	ensure(t, e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'breakdown_replace' AND entity_id = $1`, itoa(bd)) == 1, "audit row")

	after, err := e.svc.Replacements(t.Context(), "DT-204")
	mustOK(t, err)
	ensure(t, after.Kind == KindReplaced && str(after.ReplacementUnitID) == "DT-107" && after.OrderStatus != nil && str(*after.OrderStatus) == "sent", "after %+v", after)
	c := e.card(t, bd)
	ensure(t, c.UnitClass == "dump_truck" && str(c.ReplacementUnitID) == "DT-107" && str(c.ReturnFleetID) == "F2", "card %+v", c)
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// "pengganti yang tidak memenuhi syarat ditolak tanpa mengubah apa pun"
func TestReplaceNotEligible(t *testing.T) {
	e := newEnv(t, dt204)
	e.openBreakdown(t, "DT-204")
	_, err := e.svc.Replace(t.Context(), ReplaceInput{"DT-204", "DT-305"}, dispatcher)
	ae := appErr(t, err, apperr.CodeReplaceNotEligible)
	ensure(t, ae.GetStatus() == 409 && ae.Message == "DT-305 tidak bisa dipakai: model truk tidak bisa dimuat alat muat fleet ini. Pilih kandidat lain.", "%q", ae.Message)
	ensure(t, e.text(t, `SELECT fleet_id FROM fleet_assignment WHERE unit_id = 'DT-204' AND ended_at IS NULL`) == "F2", "DT-204 left F2")
	ensure(t, e.count(t, `SELECT count(*)::int FROM dispatch_order WHERE unit_id = 'DT-305' AND status = 'sent'`) == 0, "order sent")
	_, err = e.svc.Replace(t.Context(), ReplaceInput{"DT-204", "EX-01"}, dispatcher)
	ae = appErr(t, err, apperr.CodeReplaceNotEligible)
	ensure(t, ae.Message == "EX-01 bukan kandidat pengganti Fleet EX-02. Pilih kandidat dari daftar.", "%q", ae.Message)
}

// "truk yang masih punya perintah pindah fleet belum diterima bukan kandidat"
func TestPendingMoveNotCandidate(t *testing.T) {
	e := newEnv(t, dt204)
	e.openBreakdown(t, "DT-204")
	e.exec(t, `INSERT INTO dispatch_order (unit_id, kind, fleet_id, target, status, created_by, created_at)
		VALUES ('DT-107', 'assign_fleet', 'F2', '{}'::jsonb, 'sent', 'dispatcher', $1)`, simNow)
	v, err := e.svc.Replacements(t.Context(), "DT-204")
	mustOK(t, err)
	p := truckPlan(t, v)
	ensure(t, !slices.ContainsFunc(p.Candidates, func(c ReplacementTruckCandidateDTO) bool { return c.UnitID == "DT-107" }), "DT-107 is a candidate")
	_, err = e.svc.Replace(t.Context(), ReplaceInput{"DT-204", "DT-107"}, dispatcher)
	wantCode(t, err, apperr.CodeReplaceNotEligible)
	ensure(t, e.count(t, `SELECT count(*)::int FROM dispatch_order WHERE unit_id = 'DT-107' AND status = 'sent'`) == 1, "orders of DT-107 changed")
}

// "jenis unit lain"
func TestOtherUnitKinds(t *testing.T) {
	e := newEnv(t, dt204)
	e.resolveAll(t, "EX-02")
	e.resolveAll(t, "DT-201")
	for _, c := range []struct{ unit, reason string }{{"EX-02", ReasonNotInBd}, {"DZ-01", ReasonUnsupported}, {"DT-201", ReasonNotInBd}} {
		v, err := e.svc.Replacements(t.Context(), c.unit)
		mustOK(t, err)
		ensure(t, v.Kind == KindNotNeeded && str(v.Reason) == c.reason, "%s: %+v", c.unit, v)
	}
	_, err := e.svc.Replacements(t.Context(), "XX-99")
	wantCode(t, err, apperr.CodeNotFound)
	_, err = e.svc.Replace(t.Context(), ReplaceInput{"DZ-01", "DT-107"}, dispatcher)
	wantCode(t, err, apperr.CodeBadRequest)
	_, err = e.svc.Replace(t.Context(), ReplaceInput{"DT-201", "DT-107"}, dispatcher)
	wantCode(t, err, apperr.CodeReplaceNotBreakdown)
}

var ex02 = map[string]string{"EX-02": "breakdown"}

func (e *env) fleetLoader(t *testing.T, id string) string {
	t.Helper()
	return e.text(t, `SELECT loader_unit_id FROM fleet WHERE id = $1`, id)
}

func (e *env) areaLoader(t *testing.T, id string) string {
	t.Helper()
	return e.text(t, `SELECT coalesce(loader_unit_id, '-') FROM geofence WHERE id = $1`, id)
}

// "kandidat EX-02: EX-05 bebas dulu, lalu dari fleet lain; PC2000 tidak bisa memuat HD465"
func TestLoaderCandidates(t *testing.T) {
	e := newEnv(t, ex02)
	bd := e.openBreakdown(t, "EX-02")
	v, err := e.svc.Replacements(t.Context(), "EX-02")
	mustOK(t, err)
	p := loaderPlan(t, v)
	ensure(t, *v.BreakdownID == bd && v.Fleet.ID == "F2", "view %+v", v)
	var ids []string
	for _, c := range p.Candidates {
		ids = append(ids, c.UnitID)
	}
	ensure(t, slices.Equal(ids, []string{"EX-05", "EX-03", "EX-04"}), "candidates %v", ids)
	ensure(t, p.Candidates[0].Group == "idle" && p.Candidates[0].Source == nil && math.Abs(float64(p.Candidates[0].TargetMFAfter)-1.5) < 0.05, "first %+v", p.Candidates[0])
	s := p.Candidates[2].Source
	ensure(t, s != nil && s.FleetID == "F4" && s.FleetName != "" && s.Trucks == 4, "source %+v", s)
	ensure(t, slices.Contains(p.Unavailable, ReplacementUnavailableDTO{"EX-01", "PC2000-8", "model_incompatible"}), "unavailable %+v", p.Unavailable)
}

// "ganti dengan EX-05, kedua kali ditolak, lalu kembalikan setelah selesai"
func TestReplaceAndReturnLoader(t *testing.T) {
	e := newEnv(t, ex02)
	bd := e.openBreakdown(t, "EX-02")
	seedCal := e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F2'`)
	e.rec.Reset()
	res, err := e.svc.Replace(t.Context(), ReplaceInput{"EX-02", "EX-05"}, dispatcher)
	mustOK(t, err)
	ensure(t, res.Kind == KindLoader && res.BreakdownID == bd && str(res.ReplacementUnitID) == "EX-05" && res.Orders != nil && len(*res.Orders) == 0, "result %+v", res)
	ensure(t, e.fleetLoader(t, "F2") == "EX-05" && e.count(t, `SELECT count(*)::int FROM fleet WHERE id = 'F2' AND is_active`) == 1, "F2 loader")
	ensure(t, e.text(t, `SELECT calibration->>'load_min' FROM fleet WHERE id = 'F2'`) == "3.2", "load_min")
	ensure(t, e.areaLoader(t, "GF-LZ-02") == "EX-05" && e.areaLoader(t, "GF-LZ-05") == "-", "areas")
	ensure(t, e.published(t, `PUBLISH cmd:sim {"cmd":"fleets_changed"}`) && e.published(t, `"type":"fleet_changed","fleetId":"F2"`), "publishes %q", e.rec.Lines())

	_, err = e.svc.Replace(t.Context(), ReplaceInput{"EX-02", "EX-04"}, dispatcher)
	ae := appErr(t, err, apperr.CodeReplaceAlready)
	ensure(t, ae.Message == "EX-02 sudah diganti EX-05. Muat ulang panel.", "%q", ae.Message)
	v, err := e.svc.Replacements(t.Context(), "EX-02")
	mustOK(t, err)
	ensure(t, v.Kind == KindReplaced && str(v.ReplacementUnitID) == "EX-05" && v.OrderStatus != nil && *v.OrderStatus == nil, "view %+v", v)
	c := e.card(t, bd)
	ensure(t, c.UnitClass == "excavator" && str(c.ReplacementUnitID) == "EX-05" && str(c.ReturnFleetID) == "F2", "card %+v", c)
	e.checkReturn(t, bd, seedCal)
}

// checkReturn is the second half of TestReplaceAndReturnLoader: not ready while in breakdown, then back, then 404.
func (e *env) checkReturn(t *testing.T, bd int64, seedCal string) {
	t.Helper()
	_, err := e.svc.ReturnLoader(t.Context(), bd, dispatcher)
	wantCode(t, err, apperr.CodeReplaceReturnNotReady)
	e.resolve(t, bd)
	r, err := e.svc.ReturnLoader(t.Context(), bd, dispatcher)
	mustOK(t, err)
	ensure(t, r.ID == "F2", "return %+v", r)
	ensure(t, e.fleetLoader(t, "F2") == "EX-02" && e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F2'`) == seedCal, "F2 not back")
	ensure(t, e.areaLoader(t, "GF-LZ-02") == "EX-02" && e.areaLoader(t, "GF-LZ-05") == "EX-05", "areas not back")
	c := e.card(t, bd)
	ensure(t, str(c.ReplacementUnitID) == "EX-05" && c.ReturnFleetID == nil, "card after %+v", c)
	_, err = e.svc.ReturnLoader(t.Context(), bd, dispatcher)
	ae := appErr(t, err, apperr.CodeNotFound)
	ensure(t, ae.GetStatus() == 404, "status %d", ae.GetStatus())
}

// "dari fleet lain: F4 nonaktif, truknya dapat perintah ke tanpa fleet, F4 tetap nonaktif setelah kembali"
func TestReplaceLoaderFromOtherFleet(t *testing.T) {
	e := newEnv(t, ex02)
	bd := e.openBreakdown(t, "EX-02")
	res, err := e.svc.Replace(t.Context(), ReplaceInput{"EX-02", "EX-04"}, dispatcher)
	mustOK(t, err)
	var units []string
	for _, o := range *res.Orders {
		units = append(units, o.UnitID)
	}
	slices.Sort(units)
	ensure(t, slices.Equal(units, []string{"DT-210", "DT-211", "DT-212", "DT-213"}) && len(*res.Skipped) == 0, "orders %v skipped %v", units, *res.Skipped)
	ensure(t, e.count(t, `SELECT count(*)::int FROM fleet WHERE id = 'F4' AND NOT is_active AND loader_unit_id = 'EX-04'`) == 1 && e.fleetLoader(t, "F2") == "EX-04", "fleets")
	ensure(t, e.areaLoader(t, "GF-LZ-02") == "EX-04" && e.areaLoader(t, "GF-LZ-04") == "-", "areas")
	ensure(t, e.count(t, `SELECT count(*)::int FROM dispatch_order WHERE unit_id = 'DT-210' AND kind = 'assign_fleet' AND status = 'sent' AND fleet_id IS NULL`) == 1, "DT-210 order")
	e.resolve(t, bd)
	_, err = e.svc.ReturnLoader(t.Context(), bd, dispatcher)
	mustOK(t, err)
	ensure(t, e.areaLoader(t, "GF-LZ-02") == "EX-02" && e.areaLoader(t, "GF-LZ-04") == "EX-04", "areas not back")
	ensure(t, e.count(t, `SELECT count(*)::int FROM fleet WHERE id = 'F4' AND NOT is_active`) == 1, "F4 switched on")
}

// "kandidat tidak memenuhi syarat dan fleet yang sudah diubah lewat Setting fleet: 409" (the stale return writes nothing).
func TestUpdateStaleReturn(t *testing.T) {
	e := newEnv(t, ex02)
	bd := e.openBreakdown(t, "EX-02")
	_, err := e.svc.Replace(t.Context(), ReplaceInput{"EX-02", "EX-01"}, dispatcher)
	ae := appErr(t, err, apperr.CodeReplaceNotEligible)
	ensure(t, ae.Message == "EX-01 tidak bisa dipakai: tidak bisa memuat semua model truk di fleet ini. Pilih kandidat lain.", "%q", ae.Message)
	ensure(t, e.fleetLoader(t, "F2") == "EX-02", "F2 changed")
	_, err = e.svc.Replace(t.Context(), ReplaceInput{"EX-02", "EX-05"}, dispatcher)
	mustOK(t, err)
	e.resolve(t, bd)
	e.exec(t, `UPDATE fleet SET loader_unit_id = 'EX-02' WHERE id = 'F2'`)
	cal := e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F2'`)
	e.rec.Reset()
	_, err = e.svc.ReturnLoader(t.Context(), bd, dispatcher)
	ae = appErr(t, err, apperr.CodeReplaceReturnChanged)
	ensure(t, ae.GetStatus() == 409, "status %d", ae.GetStatus())
	ensure(t, e.count(t, `SELECT count(*)::int FROM loader_replacement WHERE breakdown_id = $1 AND returned_at IS NULL`, bd) == 1, "replacement closed")
	ensure(t, e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F2'`) == cal && e.areaLoader(t, "GF-LZ-05") == "-", "something was written")
	ensure(t, len(e.rec.Lines()) == 0, "published %q", e.rec.Lines())
}

func errBody(code, msg string) string {
	b, _ := jsjson.Marshal(map[string]any{"error": map[string]string{"code": code, "message": msg}})
	return string(b)
}

func TestAccessReplacements(t *testing.T) {
	e := newEnv(t, nil)
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/dispatch/replacements?unitId=bad"},
		{http.MethodPost, "/api/dispatch/replace"},
		{http.MethodPost, "/api/dispatch/replace/return"},
	}
	for _, r := range routes {
		code, body := e.do(t, r.method, r.path, `{"x":`, "")
		ensure(t, code == 401 && body == errBody("UNAUTHORIZED", "Sesi berakhir. Silakan masuk lagi."), "%s %s: %d %s", r.method, r.path, code, body)
		code, body = e.do(t, r.method, r.path, `{"x":`, e.safety)
		ensure(t, code == 403 && body == errBody("FORBIDDEN", "Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."), "%s %s: %d %s", r.method, r.path, code, body)
	}
}

// The zod texts of the three inputs.
func TestReplacementSchemas(t *testing.T) {
	e := newEnv(t, nil)
	v := func(where, text string) string {
		return errBody("VALIDATION", "Data yang dikirim tidak valid"+where+": "+text+".")
	}
	for _, c := range []struct{ method, path, body, want string }{
		{http.MethodGet, "/api/dispatch/replacements", "", v(" (unitId)", "Input tidak valid: diharapkan string, diterima undefined")},
		{http.MethodGet, "/api/dispatch/replacements?unitId=x", "", v(" (unitId)", "Kode unit tidak valid")},
		{http.MethodPost, "/api/dispatch/replace", `{"brokenUnitId":"DT-204"}`, v(" (replacementUnitId)", "Input tidak valid: diharapkan string, diterima undefined")},
		{http.MethodPost, "/api/dispatch/replace", `{"brokenUnitId":5,"replacementUnitId":"x"}`, v(" (brokenUnitId)", "Input tidak valid: diharapkan string, diterima number")},
		{http.MethodPost, "/api/dispatch/replace", `[]`, v("", "Input tidak valid: diharapkan object, diterima array")},
		{http.MethodPost, "/api/dispatch/replace", `{`, errBody("BAD_REQUEST", "Body permintaan bukan JSON yang valid.")},
		{http.MethodPost, "/api/dispatch/replace/return", `{}`, v(" (breakdownId)", "Input tidak valid: diharapkan number, diterima undefined")},
		{http.MethodPost, "/api/dispatch/replace/return", `{"breakdownId":1.5}`, v(" (breakdownId)", "Input tidak valid: diharapkan int, diterima number")},
		{http.MethodPost, "/api/dispatch/replace/return", `{"breakdownId":0}`, v(" (breakdownId)", "Terlalu kecil: diharapkan number menjadi >0")},
	} {
		code, body := e.do(t, c.method, c.path, c.body, e.dispatcher)
		ensure(t, code == 400 && body == c.want, "%s %s %s: %d %s\nwant %s", c.method, c.path, c.body, code, body, c.want)
	}
	code, body := e.do(t, http.MethodGet, "/api/dispatch/replacements?unitId=DZ-01", "", e.dispatcher)
	ensure(t, code == 200 && body == `{"data":{"kind":"not_needed","unitId":"DZ-01","reason":"unsupported"}}`, "%d %s", code, body)
	code, body = e.do(t, http.MethodPost, "/api/dispatch/replace/return", `{"breakdownId":999999}`, e.dispatcher)
	ensure(t, code == 404 && body == errBody("NOT_FOUND", "Penggantian excavator Breakdown #999999 tidak ditemukan. Muat ulang halaman lalu coba lagi."), "%d %s", code, body)
}
