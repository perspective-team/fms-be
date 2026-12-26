package tablet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

// Site clock of the old tests (tablet-login.test.ts): NOON is 12.00 WITA (day shift), EARLY 17.50 WITA, ten minutes
// before the night shift (early login window).
const (
	noon  = "2026-11-07T04:00:00.000Z"
	early = "2026-11-07T09:50:00.000Z"
	pin   = "1234"
)

// Fixture: units with a tablet (DT-101, DT-102, DT-105), one without (LV-01), operators of both crews and a spare.
const (
	dt101 = "DT-101"
	dt102 = "DT-102"
	budi  = "OPR-1001" // crew A, roster DT-101
	nina  = "OPR-1002" // crew B, roster DT-101
	spare = "OPR-1003" // crew A spare
	cici  = "OPR-1007" // crew A, roster DT-105
	dedi  = "OPR-1009" // crew A, roster DT-102
)

// fleetF1 inserts fleet F1 (material OB, which must exist) keyed on the loading front GF-LZ-01, without an excavator.
var fleetF1 = []string{
	`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
	   ST_Multi(ST_GeomFromText('POLYGON((116.85 -0.62, 116.851 -0.62, 116.851 -0.621, 116.85 -0.621, 116.85 -0.62))', 4326)))`,
	`INSERT INTO fleet (id, name, load_geofence_id, material_code) VALUES ('F1', 'Fleet 1', 'GF-LZ-01', 'OB')`,
}

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	store *auth.Store
	svc   *Service
	cal   shift.Calendar
}

func newEnv(t *testing.T, simTime string) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	ctx := context.WithoutCancel(t.Context())
	clearRedis(t, rdb)
	t.Cleanup(func() { clearRedis(t, rdb) })
	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", simTime).Err(); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'Hino', 'FM 260', 'dt'),
		  ('M-LV', 'light_vehicle', 'Toyota', 'Hilux', 'lv')`,
		`INSERT INTO unit (id, model_id, class, devices) VALUES
		  ('DT-101', 'M-DT', 'dump_truck', '{"tablet":"TAB-101"}'), ('DT-102', 'M-DT', 'dump_truck', '{"tablet":"TAB-102"}'),
		  ('DT-105', 'M-DT', 'dump_truck', '{"tablet":"TAB-105"}'), ('LV-01', 'M-LV', 'light_vehicle', '{}')`,
		`INSERT INTO operator (id, full_name, employee_no, crew, role) VALUES
		  ('OPR-1001', 'Budi', 'K-1001', 'A', 'operator'), ('OPR-1002', 'Nina', NULL, 'B', 'operator'),
		  ('OPR-1003', 'Adi', NULL, 'A', 'operator_spare'), ('OPR-1007', 'Cici', 'K-1007', 'A', 'operator'),
		  ('OPR-1009', 'Dedi', NULL, 'A', 'operator')`,
		`INSERT INTO unit_roster (unit_id, crew, operator_id) VALUES ('DT-101', 'A', 'OPR-1001'), ('DT-101', 'B', 'OPR-1002'),
		  ('DT-105', 'A', 'OPR-1007'), ('DT-102', 'A', 'OPR-1009')`,
		`INSERT INTO breakdown_category (code, name) VALUES ('B01', 'Mesin')`,
	)
	if _, err := pool.Exec(t.Context(), `UPDATE operator SET pin_hash = $1`, string(hash)); err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocation("Asia/Makassar")
	if err != nil {
		t.Fatal(err)
	}
	cal, err := shift.NewCalendar(shift.InitialSchedule, loc)
	if err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool, rdb, config.Config{})
	return &env{
		pool: pool, rdb: rdb, rec: redisrec.Attach(rdb), store: store, cal: cal,
		svc: NewService(pool, rdb, store, breakdown.NewService(pool, rdb), operator.NewService(pool), road.NewGraphCache(pool)),
	}
}

// clearRedis removes what these tests write to the slot Redis.
func clearRedis(t *testing.T, rdb *redis.Client) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	keys := []string{realtime.StreamOps, realtime.KeySimClock}
	for k := range rdb.Scan(ctx, 0, "tablet:*", 0).Iterator().Vals(ctx) {
		keys = append(keys, k)
	}
	rdb.Del(ctx, keys...)
}

// exec runs seed statements.
func exec(t *testing.T, pool *pgxpool.Pool, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func ts(iso string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		panic(err)
	}
	return t
}

// session inserts an open session (source tablet or sim) and returns its id.
func (e *env) session(t *testing.T, unitID, operatorID, source string) int64 {
	t.Helper()
	var id int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login, source)
		VALUES ($1, $2, '2026-11-07', 'DS', '2026-11-07T00:00:00Z', 100, $3) RETURNING id`, unitID, operatorID, source).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) breakdown(t *testing.T, unitID string) {
	t.Helper()
	exec(t, e.pool, fmt.Sprintf(`INSERT INTO breakdown (unit_id, category_code, source, reported_at)
		VALUES ('%s', 'B01', 'dispatcher', '2026-11-07T01:00:00Z')`, unitID))
}

func (e *env) login(t *testing.T, unitID, operatorID string) LoginResult {
	t.Helper()
	r, err := e.svc.Login(t.Context(), e.cal, unitID, operatorID, pin)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// endReason is the end_reason of a session, "" while it is open.
func (e *env) endReason(t *testing.T, id int64) string {
	t.Helper()
	var r *string
	if err := e.pool.QueryRow(t.Context(), `SELECT end_reason FROM operator_session WHERE id = $1`, id).Scan(&r); err != nil {
		t.Fatal(err)
	}
	if r == nil {
		return ""
	}
	return *r
}

func (e *env) openCount(t *testing.T, unitID string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM operator_session WHERE unit_id = $1 AND logout_at IS NULL`,
		unitID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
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

// Published lines, in the format of redisrec, for the old publish helpers.

func opsSession(at, actor, unitID, operatorID string, sessionID int64, hold bool) string {
	op, sid := "null", "null"
	if operatorID != "" {
		op, sid = `"`+operatorID+`"`, fmt.Sprint(sessionID)
	}
	h := ""
	if hold {
		h = `,"hold":true`
	}
	return fmt.Sprintf(`XADD evt:ops {"ts":"%s","actor":"%s","type":"operator_session","unitId":"%s","operatorId":%s,"sessionId":%s%s}`,
		at, actor, unitID, op, sid, h)
}

func simTablet(unitID string, attached bool) string {
	if attached {
		return `PUBLISH cmd:sim {"cmd":"tablet","unitId":"` + unitID + `","attached":true}`
	}
	return `PUBLISH cmd:sim {"cmd":"tablet","unitId":"` + unitID + `","attached":false,"hold":true}`
}

func standby(at, actor, unitID, reason string) []string {
	return []string{
		fmt.Sprintf(`XADD evt:ops {"ts":"%s","actor":"%s","type":"status_set","unitId":"%s","status":"standby","reasonCode":"%s","source":"tablet"}`,
			at, actor, unitID, reason),
		fmt.Sprintf(`PUBLISH cmd:sim {"cmd":"set_status","unitId":"%s","status":"standby","reasonCode":"%s"}`, unitID, reason),
	}
}

func assignmentChanged(unitID string) []string {
	ev := `{"type":"order_updated","data":{"kind":"assignment","unitId":"` + unitID + `"}}`
	return []string{"PUBLISH ui:events " + ev, "PUBLISH ui:unit:" + unitID + " " + ev}
}

func operatorChanged(at, unitID, operatorID, name string, sessionID int64) string {
	if operatorID == "" {
		return fmt.Sprintf(`PUBLISH ui:events {"type":"operator_changed","data":{"unitId":"%s","operatorId":null,"operatorName":null,"sessionId":null,"at":"%s"}}`,
			unitID, at)
	}
	return fmt.Sprintf(`PUBLISH ui:events {"type":"operator_changed","data":{"unitId":"%s","operatorId":"%s","operatorName":"%s","sessionId":%d,"at":"%s"}}`,
		unitID, operatorID, name, sessionID, at)
}

// hold is what holdUnit publishes (S07 unless breakdown).
func hold(at, actor, unitID string, inBreakdown bool) []string {
	out := []string{opsSession(at, actor, unitID, "", 0, true), simTablet(unitID, false)}
	if !inBreakdown {
		out = append(out, standby(at, actor, unitID, "S07")...)
	}
	out = append(out, assignmentChanged(unitID)...)
	return append(out, operatorChanged(at, unitID, "", "", 0))
}

// attach is what a login publishes for its own unit (S04 unless breakdown).
func attach(at, unitID, operatorID, name string, sessionID int64, inBreakdown bool) []string {
	out := []string{opsSession(at, operatorID, unitID, operatorID, sessionID, false), simTablet(unitID, true)}
	if !inBreakdown {
		out = append(out, standby(at, operatorID, unitID, "S04")...)
	}
	out = append(out, assignmentChanged(unitID)...)
	return append(out, operatorChanged(at, unitID, operatorID, name, sessionID))
}
