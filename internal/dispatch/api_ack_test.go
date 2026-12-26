package dispatch

// Cases ported from M:dispatch/dispatch-ack.test.ts (ackFromTablet). The old test mocked every IO; here the order
// and assignment rows are real, the clock is the slot Redis `sim:clock`, and a recorder keeps the XADD and PUBLISH
// lines in send order so the publish order and the payload bytes are asserted.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	simTime = "2030-03-02T02:00:00.000Z"
	truck   = "DT-103"
)

var clockNow = at("02:00") // simTime

type ackEnv struct {
	pool      *pgxpool.Pool
	rdb       *redis.Client
	rec       *redisrec.Recorder
	svc       *APIService
	breakdown *int64 // the open breakdown the injected lookup reports
	session   int64
}

func newAckEnv(t *testing.T) *ackEnv {
	t.Helper()
	e := &ackEnv{pool: apiPool(t), rdb: testenv.Redis(t)}
	ctx := context.WithoutCancel(t.Context())
	e.rdb.Del(ctx, "evt:ops", "sim:clock")
	e.rdb.HSet(ctx, "sim:clock", "simTime", simTime)
	t.Cleanup(func() { e.rdb.Del(ctx, "evt:ops", "sim:clock") })
	e.rec = redisrec.Attach(e.rdb)
	e.svc = NewAPIService(e.pool, e.rdb, func(context.Context, string) (*int64, error) { return e.breakdown, nil })
	// the truck has a fleet and an open tablet session of OPR-1027 that started before the accept
	assign(t, e.pool, truck, ptr("F1"), at("00:30"))
	err := e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
		VALUES ($1, $2, '2030-03-02', 'DS', $3) RETURNING id`, truck, apiOpr, at("01:00")).Scan(&e.session)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *ackEnv) tablet() TabletRef {
	return TabletRef{UnitID: truck, OperatorID: apiOpr, SessionID: e.session}
}

func (e *ackEnv) order(t *testing.T, kind string, fleetID *string, target string) int64 {
	t.Helper()
	var id int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO dispatch_order (unit_id, kind, fleet_id, target, status, created_at)
		VALUES ($1, $2, $3, $4::jsonb, 'sent', $5) RETURNING id`, truck, kind, fleetID, target, at("01:00")).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *ackEnv) ack(t *testing.T, id int64) AckResult {
	t.Helper()
	got, err := e.svc.AckFromTablet(t.Context(), id, e.tablet())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (e *ackEnv) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

func opsAcked(id int64) string {
	return fmt.Sprintf(`XADD evt:ops {"ts":"%s","actor":"OPR-1027","type":"order_acked","unitId":"DT-103","orderId":%d}`, simTime, id)
}

func simOrder(id int64, kind, rest string) string {
	return fmt.Sprintf(`PUBLISH cmd:sim {"cmd":"order","unitId":"DT-103","kind":"%s","orderId":%d,%s"execute":true}`, kind, id, rest)
}

func opsStatus(status, reason string) string {
	return fmt.Sprintf(`XADD evt:ops {"ts":"%s","actor":"OPR-1027","type":"status_set","unitId":"DT-103","status":"%s","reasonCode":%s,"source":"tablet"}`,
		simTime, status, reason)
}

func simStatus(status, reason string) string {
	return fmt.Sprintf(`PUBLISH cmd:sim {"cmd":"set_status","unitId":"DT-103","status":"%s","reasonCode":%s}`, status, reason)
}

const uiAssignment = `{"type":"order_updated","data":{"kind":"assignment","unitId":"DT-103"}}`

func TestAckAssignFleetSetsOperating(t *testing.T) {
	e := newAckEnv(t)
	id := e.order(t, "assign_fleet", ptr("F1"), `{}`)
	if got := e.ack(t, id); got != (AckResult{ID: id, Status: "acknowledged"}) {
		t.Errorf("result = %+v", got)
	}
	// the order command goes to the simulator first, the status after it
	e.lines(t,
		opsAcked(id),
		simOrder(id, "assign_fleet", `"fleetId":"F1","reasonCode":null,`),
		opsStatus("operating", "null"),
		simStatus("operating", "null"),
	)
}

func TestAckKindsThatKeepTheStatus(t *testing.T) {
	for _, c := range []struct {
		kind    string
		fleetID *string
	}{{"assign_fleet", nil}, {"go_to_workshop", nil}, {"refuel", nil}} {
		e := newAckEnv(t)
		id := e.order(t, c.kind, c.fleetID, `{}`)
		e.ack(t, id)
		e.lines(t, opsAcked(id), simOrder(id, c.kind, `"fleetId":null,"reasonCode":null,`))
	}
}

func TestAckStandbyReason(t *testing.T) {
	e := newAckEnv(t)
	id := e.order(t, "standby", nil, `{"reasonCode":"S12"}`)
	e.ack(t, id)
	e.lines(t, opsAcked(id), simOrder(id, "standby", `"fleetId":null,"reasonCode":"S12",`),
		opsStatus("standby", `"S12"`), simStatus("standby", `"S12"`))
	e.rec.Reset()
	id = e.order(t, "standby", nil, `{}`)
	e.ack(t, id)
	e.lines(t, opsAcked(id), simOrder(id, "standby", `"fleetId":null,"reasonCode":null,`),
		opsStatus("standby", `"S06"`), simStatus("standby", `"S06"`))
}

func TestAckResumeAcceptsTheAssignment(t *testing.T) {
	e := newAckEnv(t)
	id := e.order(t, "resume", nil, `{}`)
	e.ack(t, id)
	// status first, then the assignment accept tells the board and the tablet
	e.lines(t, opsAcked(id), simOrder(id, "resume", `"fleetId":null,"reasonCode":null,`),
		opsStatus("operating", "null"), simStatus("operating", "null"),
		"PUBLISH ui:events "+uiAssignment, "PUBLISH ui:unit:DT-103 "+uiAssignment)
	var at *time.Time
	var by *string
	err := e.pool.QueryRow(t.Context(), `SELECT acknowledged_at, acknowledged_by FROM fleet_assignment WHERE unit_id = $1 AND ended_at IS NULL`, truck).Scan(&at, &by)
	if err != nil || at == nil || !at.Equal(clockNow) || by == nil || *by != apiOpr {
		t.Errorf("assignment accept = %v by %v, %v; want %s by %s", at, by, err, simTime, apiOpr)
	}
}

func TestAckGoToAndFollowRouteDoNotAcceptTheAssignment(t *testing.T) {
	for _, kind := range []string{"go_to", "follow_route"} {
		e := newAckEnv(t)
		id := e.order(t, kind, nil, `{"nodeId":"PARK"}`)
		e.ack(t, id)
		e.lines(t, opsAcked(id), simOrder(id, kind, `"fleetId":null,"nodeId":"PARK","reasonCode":null,`),
			opsStatus("operating", "null"), simStatus("operating", "null"))
		var at *time.Time
		if err := e.pool.QueryRow(t.Context(), `SELECT acknowledged_at FROM fleet_assignment WHERE unit_id = $1 AND ended_at IS NULL`, truck).Scan(&at); err != nil || at != nil {
			t.Errorf("%s: assignment accepted at %v, %v", kind, at, err)
		}
	}
}

func TestAckFollowRouteCarriesTheRoute(t *testing.T) {
	e := newAckEnv(t)
	for _, q := range []string{
		`INSERT INTO road_node (id, kind, name, geom) VALUES ('A', 'junction', 'A', ST_SetSRID(ST_MakePoint(110, -3), 4326)),
		   ('B', 'junction', 'B', ST_SetSRID(ST_MakePoint(110.001, -3), 4326))`,
		`INSERT INTO route (id, name, kind, from_node, to_node, edges) VALUES ('R-C-01', 'Rute', 'custom', 'A', 'B',
		   '[{"edge":"E01","dir":"forward","extra":1},{"edge":"E02","dir":"reverse"}]')`,
	} {
		exec(t, e.pool, q)
	}
	id := e.order(t, "follow_route", nil, `{"routeId":"R-C-01","nodeId":"B","label":"Rute","lon":110.5,"lat":-3.25}`)
	e.ack(t, id)
	// fromNode and edges (zod strips the extra key), after lat; lon and lat keep the JS number text
	e.lines(t, opsAcked(id), simOrder(id, "follow_route",
		`"fleetId":null,"nodeId":"B","lon":110.5,"lat":-3.25,"reasonCode":null,"fromNode":"A","edges":[{"edge":"E01","dir":"forward"},{"edge":"E02","dir":"reverse"}],`),
		opsStatus("operating", "null"), simStatus("operating", "null"))
}

func TestAckOpenBreakdownKeepsTheStatus(t *testing.T) {
	e := newAckEnv(t)
	e.breakdown = ptr(int64(3))
	id := e.order(t, "assign_fleet", ptr("F1"), `{}`)
	e.ack(t, id)
	// the order still reaches the simulator, the status stays
	e.lines(t, opsAcked(id), simOrder(id, "assign_fleet", `"fleetId":"F1","reasonCode":null,`))
}

func appError(t *testing.T, err error, code apperr.Code, msg string) {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code || ae.Message != msg {
		t.Errorf("err = %v, want %s %q", err, code, msg)
	}
}

func TestAckOrderOfAnotherUnitOrMissingIs404(t *testing.T) {
	e := newAckEnv(t)
	var other int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO dispatch_order (unit_id, kind, status, created_at) VALUES ('DT-305', 'resume', 'sent', $1) RETURNING id`, at("01:00")).Scan(&other)
	if err != nil {
		t.Fatal(err)
	}
	const msg = "Perintah tidak ditemukan. Muat ulang halaman lalu coba lagi."
	_, err = e.svc.AckFromTablet(t.Context(), other, e.tablet())
	appError(t, err, apperr.CodeNotFound, msg)
	_, err = e.svc.AckFromTablet(t.Context(), other+1000, e.tablet())
	appError(t, err, apperr.CodeNotFound, msg)
	// English with the request language
	_, err = e.svc.AckFromTablet(i18n.WithLocale(t.Context(), i18n.LocaleEN), other, e.tablet())
	appError(t, err, apperr.CodeNotFound, "Order not found. Reload the page, then try again.")
	e.lines(t)
}

func TestAckAlreadyDecidedOrderIs409(t *testing.T) {
	e := newAckEnv(t)
	id := e.order(t, "resume", nil, `{}`)
	exec(t, e.pool, `UPDATE dispatch_order SET status = 'in_progress' WHERE id = $1`, id)
	_, err := e.svc.AckFromTablet(t.Context(), id, e.tablet())
	appError(t, err, apperr.CodeConflict, "Perintah ini sudah diterima atau dibatalkan.")
	_, err = e.svc.AckFromTablet(i18n.WithLocale(t.Context(), i18n.LocaleEN), id, e.tablet())
	appError(t, err, apperr.CodeConflict, "This order was already accepted or cancelled.")
	e.lines(t)
}

func TestAckCorruptTargetIsValidationAndPublishesNothing(t *testing.T) {
	e := newAckEnv(t)
	id := e.order(t, "go_to", nil, `{"nodeId": 5}`)
	_, err := e.svc.AckFromTablet(t.Context(), id, e.tablet())
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeValidation {
		t.Fatalf("err = %v, want VALIDATION (400)", err)
	}
	e.lines(t)
}

func TestOpenOrdersForUnit(t *testing.T) {
	e := newAckEnv(t)
	first := e.order(t, "go_to", nil, `{"nodeId":"B","label":"x"}`)
	second := e.order(t, "resume", nil, `{}`)
	exec(t, e.pool, `UPDATE dispatch_order SET created_at = $2 WHERE id = $1`, second, at("00:50"))
	acked := e.order(t, "standby", nil, `{}`)
	exec(t, e.pool, `UPDATE dispatch_order SET status = 'acknowledged' WHERE id = $1`, acked)
	got, err := e.svc.OpenOrdersForUnit(t.Context(), truck)
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsjson.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	// only 'sent', oldest first; target keys in jsonb order (short keys first), like the JS parse of the row
	want := fmt.Sprintf(`[{"id":%d,"unitId":"DT-103","kind":"resume","fleetId":null,"status":"sent","note":null,"target":{},"createdBy":null,`+
		`"createdAt":"2030-03-02T00:50:00.000Z","acknowledgedAt":null,"completedAt":null,"suggestionId":null},`+
		`{"id":%d,"unitId":"DT-103","kind":"go_to","fleetId":null,"status":"sent","note":null,"target":{"label":"x","nodeId":"B"},"createdBy":null,`+
		`"createdAt":"2030-03-02T01:00:00.000Z","acknowledgedAt":null,"completedAt":null,"suggestionId":null}]`, second, first)
	if string(b) != want {
		t.Errorf("orders\n got  %s\n want %s", b, want)
	}
	none, err := e.svc.OpenOrdersForUnit(t.Context(), "DT-305")
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("no orders = %#v, %v; want an empty non-nil list (JSON [])", none, err)
	}
}

func TestFleetLoaders(t *testing.T) {
	e := newAckEnv(t)
	got, err := e.svc.FleetLoaders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsjson.Marshal(got)
	if err != nil || string(b) != `{"F1":"Fleet EX-01","F5":"Fleet EX-05"}` {
		t.Errorf("loaders = %s, %v", b, err)
	}
}

func TestRecordAssignmentAckWithoutSessionDoesNothing(t *testing.T) {
	e := newAckEnv(t)
	got, err := RecordAssignmentAck(t.Context(), e.rdb, e.pool, RecordAckParams{UnitID: truck, OperatorID: apiOpr, SessionID: e.session + 99, At: at("02:00")})
	if err != nil || got != nil {
		t.Errorf("ack = %v, %v; want nil", got, err)
	}
	e.lines(t)
}
