package breakdown

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	simNow     = "2026-12-05T02:00:00.000Z"
	liveJSON   = `{"lon":117.5,"lat":-1.25,"loc":"HR-01 KM 3,2","hm":1234.56,"spd":0}`
	operatorID = "OPR-1"
)

// apiEnv is a migrated database, the slot Redis with a pinned sim clock and the service on both.
type apiEnv struct {
	svc  *Service
	pool *pgxpool.Pool
	rdb  *redis.Client
}

func newAPIEnv(t *testing.T) apiEnv {
	t.Helper()
	pool := newPool(t)
	rdb := testenv.Redis(t)
	ctx := t.Context()
	keys := []string{realtime.StreamOps, realtime.KeySimClock, realtime.KeyLiveUnit(unitA), realtime.KeyLiveUnit(unitB)}
	rdb.Del(ctx, keys...)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), keys...) })
	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", simNow).Err(); err != nil {
		t.Fatal(err)
	}
	return apiEnv{svc: NewService(pool, rdb), pool: pool, rdb: rdb}
}

func (e apiEnv) setLive(t *testing.T, unit, raw string) {
	t.Helper()
	if err := e.rdb.Set(t.Context(), realtime.KeyLiveUnit(unit), raw, 0).Err(); err != nil {
		t.Fatal(err)
	}
}

func opsData(t *testing.T, rdb *redis.Client) []string {
	t.Helper()
	msgs, err := rdb.XRange(t.Context(), realtime.StreamOps, "-", "+").Result()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, fmt.Sprint(m.Values[realtime.StreamDataField]))
	}
	return out
}

// simListener subscribes to cmd:sim and returns what arrives within a short wait after the call under test.
type simListener struct{ ch <-chan *redis.Message }

func listenSim(t *testing.T, rdb *redis.Client) simListener {
	t.Helper()
	ps := rdb.Subscribe(t.Context(), realtime.ChannelSimCommand)
	t.Cleanup(func() { _ = ps.Close() })
	if _, err := ps.Receive(t.Context()); err != nil { // the subscribe confirmation
		t.Fatal(err)
	}
	return simListener{ch: ps.Channel()}
}

func (l simListener) next(t *testing.T) string {
	t.Helper()
	select {
	case m := <-l.ch:
		return m.Payload
	case <-time.After(2 * time.Second):
		t.Fatal("no cmd:sim message")
		return ""
	}
}

func (l simListener) none(t *testing.T) {
	t.Helper()
	select {
	case m := <-l.ch:
		t.Fatalf("unexpected cmd:sim message %s", m.Payload)
	case <-time.After(300 * time.Millisecond):
	}
}

func appErr(t *testing.T, err error, code apperr.Code) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want apperr %s", err, code)
	}
	return ae
}

func TestCreateBreakdownPublishes(t *testing.T) {
	e := newAPIEnv(t)
	e.setLive(t, unitA, liveJSON)
	sim := listenSim(t, e.rdb)
	note := "bocor"

	dto, err := e.svc.Create(t.Context(), CreateInput{UnitID: unitA, CategoryCode: categoryOK, Note: &note}, operatorID, "tablet", operatorID)
	if err != nil {
		t.Fatal(err)
	}

	// Order: evt:ops breakdown_reported, then cmd:sim breakdown (old create), then the DTO read back.
	wantOps := fmt.Sprintf(`{"ts":%q,"actor":"OPR-1","type":"breakdown_reported","unitId":"DT-101","breakdownId":%d,"categoryCode":"ENGINE","note":"bocor","lon":117.5,"lat":-1.25}`, simNow, dto.ID)
	if got := opsData(t, e.rdb); len(got) != 1 || got[0] != wantOps {
		t.Errorf("evt:ops = %v, want [%s]", got, wantOps)
	}
	if got, want := sim.next(t), `{"cmd":"breakdown","unitId":"DT-101","categoryCode":"ENGINE"}`; got != want {
		t.Errorf("cmd:sim = %s, want %s", got, want)
	}

	b, err := jsjson.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"id":%d,"unitId":"DT-101","unitModel":"M1","operatorId":"OPR-1","operatorName":"N","categoryCode":"ENGINE","categoryName":"Mesin","categoryIcon":null,"description":"bocor","source":"tablet","status":"reported","locationLabel":"HR-01 KM 3,2","lon":117.5,"lat":-1.25,"reportedAt":%q,"acknowledgedAt":null,"mechanicDispatchedAt":null,"mechanicArrivedAt":null,"resolvedAt":null,"assignedTo":null,"unitClass":"dump_truck","hmAtReport":1234.6,"hmAtResolve":null,"engineSeconds":null,"hmSource":"auto","readyEtaAt":null,"readyEtaByName":null,"replacementUnitId":null,"returnFleetId":null,"mttrMin":null}`, dto.ID, simNow)
	if string(b) != want {
		t.Errorf("DTO json\n got %s\nwant %s", b, want)
	}
}

func TestCreateBreakdownWithoutLivePosition(t *testing.T) {
	e := newAPIEnv(t)
	dto, err := e.svc.Create(t.Context(), CreateInput{UnitID: unitB, CategoryCode: categoryOK}, "dispatcher1", "dispatcher", "")
	if err != nil {
		t.Fatal(err)
	}
	if dto.OperatorID != nil || dto.Lon != nil || dto.LocationLabel != nil || dto.HMAtReport != nil || dto.Description != nil || dto.Source != "dispatcher" {
		t.Errorf("DTO = %+v, want no operator, position, hm or note", dto)
	}
	want := fmt.Sprintf(`{"ts":%q,"actor":"dispatcher1","type":"breakdown_reported","unitId":"DT-102","breakdownId":%d,"categoryCode":"ENGINE","note":null,"lon":null,"lat":null}`, simNow, dto.ID)
	if got := opsData(t, e.rdb); len(got) != 1 || got[0] != want {
		t.Errorf("evt:ops = %v, want [%s]", got, want)
	}
}

func TestCreateBreakdownConflictWhenOpen(t *testing.T) {
	e := newAPIEnv(t)
	in := CreateInput{UnitID: unitA, CategoryCode: categoryOK}
	if _, err := e.svc.Create(t.Context(), in, operatorID, "tablet", operatorID); err != nil {
		t.Fatal(err)
	}
	sim := listenSim(t, e.rdb)
	_, err := e.svc.Create(t.Context(), in, operatorID, "tablet", operatorID)
	ae := appErr(t, err, apperr.CodeConflict)
	if want := "DT-101 masih punya breakdown yang belum selesai. Perbarui laporan yang ada."; ae.Message != want {
		t.Errorf("message = %q, want %q", ae.Message, want)
	}
	enCtx := i18n.WithLocale(t.Context(), i18n.LocaleEN)
	_, err = e.svc.Create(enCtx, in, operatorID, "tablet", operatorID)
	if ae := appErr(t, err, apperr.CodeConflict); ae.Message != "DT-101 still has an unresolved breakdown. Update the existing report." {
		t.Errorf("English message = %q", ae.Message)
	}
	// Nothing more was published by the refused calls.
	if n := len(opsData(t, e.rdb)); n != 1 {
		t.Errorf("%d evt:ops entries, want 1", n)
	}
	sim.none(t)
}

func TestCreateBreakdownUnknownCategory(t *testing.T) {
	e := newAPIEnv(t)
	_, err := e.svc.Create(t.Context(), CreateInput{UnitID: unitA, CategoryCode: "B99"}, operatorID, "tablet", operatorID)
	if ae := appErr(t, err, apperr.CodeBadRequest); ae.Message != "Kategori breakdown tidak dikenal." {
		t.Errorf("message = %q", ae.Message)
	}
	if n := len(opsData(t, e.rdb)); n != 0 {
		t.Errorf("%d evt:ops entries, want 0", n)
	}
}

// A note over 500 characters would fail the evt:ops schema: the old zod parse made it a 400 VALIDATION (after the row
// was saved), never a 500.
func TestCreateBreakdownLongNoteIsValidationError(t *testing.T) {
	e := newAPIEnv(t)
	long := strings.Repeat("ä", 501) // counts code points, not bytes
	_, err := e.svc.Create(t.Context(), CreateInput{UnitID: unitA, CategoryCode: categoryOK, Note: &long}, operatorID, "tablet", operatorID)
	ae := appErr(t, err, apperr.CodeValidation)
	if want := "Data yang dikirim tidak valid (note): Terlalu besar: diharapkan string memiliki <=500 karakter."; ae.Message != want {
		t.Errorf("message = %q, want %q", ae.Message, want)
	}
	_, err = e.svc.Create(i18n.WithLocale(t.Context(), i18n.LocaleEN), CreateInput{UnitID: unitB, CategoryCode: categoryOK, Note: &long}, operatorID, "tablet", operatorID)
	if ae := appErr(t, err, apperr.CodeValidation); ae.Message != "The submitted data is not valid (note): Too big: expected string to have <=500 characters." {
		t.Errorf("English message = %q", ae.Message)
	}
	if n := len(opsData(t, e.rdb)); n != 0 {
		t.Errorf("%d evt:ops entries, want 0", n)
	}
}

func TestCreateBreakdownNoteOf500IsAccepted(t *testing.T) {
	e := newAPIEnv(t)
	ok := strings.Repeat("ä", 500)
	if _, err := e.svc.Create(t.Context(), CreateInput{UnitID: unitA, CategoryCode: categoryOK, Note: &ok}, operatorID, "tablet", operatorID); err != nil {
		t.Fatal(err)
	}
	if n := len(opsData(t, e.rdb)); n != 1 {
		t.Errorf("%d evt:ops entries, want 1", n)
	}
}

func TestEnsureForUnitAppends(t *testing.T) {
	e := newAPIEnv(t)
	ctx := t.Context()

	// No open breakdown: it behaves like Create.
	first, err := e.svc.EnsureForUnit(ctx, EnsureInput{UnitID: unitA, CategoryCode: categoryOK, Note: "P2H gagal"}, operatorID, "tablet", operatorID)
	if err != nil {
		t.Fatal(err)
	}
	sim := listenSim(t, e.rdb)

	// An open one: the note is appended on a new line, status_set + cmd:sim breakdown are published again.
	again, err := e.svc.EnsureForUnit(ctx, EnsureInput{UnitID: unitA, CategoryCode: categoryOK, Note: "rem blong"}, operatorID, "tablet", operatorID)
	if err != nil {
		t.Fatal(err)
	}
	if again != first {
		t.Errorf("id = %d, want the open one %d", again, first)
	}
	dto, err := e.svc.Get(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if dto.Description == nil || *dto.Description != "P2H gagal\nrem blong" {
		t.Errorf("description = %v", dto.Description)
	}
	ops := opsData(t, e.rdb)
	wantSet := fmt.Sprintf(`{"ts":%q,"actor":"OPR-1","type":"status_set","unitId":"DT-101","status":"breakdown","reasonCode":null,"source":"tablet"}`, simNow)
	if len(ops) != 2 || ops[1] != wantSet {
		t.Errorf("evt:ops = %v, want second entry %s", ops, wantSet)
	}
	if got, want := sim.next(t), `{"cmd":"breakdown","unitId":"DT-101","categoryCode":"ENGINE"}`; got != want {
		t.Errorf("cmd:sim = %s, want %s", got, want)
	}

	// A dispatcher source is kept in status_set; any other source means tablet.
	if _, err := e.svc.EnsureForUnit(ctx, EnsureInput{UnitID: unitA, CategoryCode: categoryOK, Note: "x"}, "dispatcher1", "dispatcher", ""); err != nil {
		t.Fatal(err)
	}
	if ops = opsData(t, e.rdb); len(ops) != 3 || !strings.Contains(ops[2], `"source":"dispatcher"`) {
		t.Errorf("third evt:ops = %v", ops)
	}
}

func TestOpenForUnit(t *testing.T) {
	e := newAPIEnv(t)
	if id, err := e.svc.OpenForUnit(t.Context(), unitA); err != nil || id != nil {
		t.Fatalf("OpenForUnit = %v, %v; want nil", id, err)
	}
	dto, err := e.svc.Create(t.Context(), CreateInput{UnitID: unitA, CategoryCode: categoryOK}, operatorID, "tablet", operatorID)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := e.svc.OpenForUnit(t.Context(), unitA); err != nil || id == nil || *id != dto.ID {
		t.Fatalf("OpenForUnit = %v, %v; want %d", id, err, dto.ID)
	}
}

func TestGetBreakdownJoins(t *testing.T) {
	e := newAPIEnv(t)
	ctx := t.Context()
	dto, err := e.svc.Create(ctx, CreateInput{UnitID: unitA, CategoryCode: categoryOK}, operatorID, "tablet", operatorID)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE breakdown_category SET icon = 'engine', mttr_min = int4range(45, 110) WHERE code = 'ENGINE'`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('disp1', 'Dewi', 'dispatcher', 'x')`,
		`UPDATE breakdown SET ready_eta_at = '2026-12-05T04:00:00Z', ready_eta_by = 'disp1', assigned_to = 'LV-02', status = 'in_repair',
		   hm_at_resolve = 1300.04, engine_seconds = 90, hm_source = 'manual'`,
	} {
		if _, err := e.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.svc.Get(ctx, dto.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsjson.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		"categoryIcon": "engine", "assignedTo": "LV-02", "status": "in_repair", "hmAtResolve": 1300.0, "engineSeconds": 90.0,
		"hmSource": "manual", "readyEtaAt": "2026-12-05T04:00:00.000Z", "readyEtaByName": "Dewi",
	} {
		if !reflect.DeepEqual(m[k], want) {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
	// mttr_min is the half open range [45,110): lower and upper - 1, like the old SELECT.
	if !reflect.DeepEqual(m["mttrMin"], []any{45.0, 109.0}) {
		t.Errorf("mttrMin = %v, want [45 109]", m["mttrMin"])
	}
}

func TestGetBreakdownReplacementAndReturnFleet(t *testing.T) {
	e := newAPIEnv(t)
	ctx := t.Context()
	dto, err := e.svc.Create(ctx, CreateInput{UnitID: unitA, CategoryCode: categoryOK}, operatorID, "tablet", operatorID)
	if err != nil {
		t.Fatal(err)
	}
	// A cancelled order is ignored; the newest assign_fleet order that is not cancelled names the replacement.
	// The truck left fleet F1 because of this breakdown (open assignment without fleet, breakdown_id set): F1 is the
	// fleet it returns to.
	for _, q := range []string{
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste') ON CONFLICT DO NOTHING`,
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.85 -0.62, 116.851 -0.62, 116.851 -0.621, 116.85 -0.621, 116.85 -0.62))', 4326)))`,
		`INSERT INTO fleet (id, name, load_geofence_id, material_code) VALUES ('F1', 'Fleet 1', 'GF-LZ-01', 'OB')`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, ended_at) VALUES ('` + unitA + `', 'F1', '2026-12-05T00:00:00Z', '2026-12-05T01:00:00Z')`,
		fmt.Sprintf(`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, breakdown_id) VALUES ('%s', NULL, '2026-12-05T01:00:00Z', %d)`, unitA, dto.ID),
		fmt.Sprintf(`INSERT INTO dispatch_order (unit_id, kind, status, target) VALUES ('%s', 'assign_fleet', 'cancelled', '{"breakdownId":%d}')`, unitA, dto.ID),
		fmt.Sprintf(`INSERT INTO dispatch_order (unit_id, kind, status, target) VALUES ('%s', 'assign_fleet', 'sent', '{"breakdownId":%d}')`, unitB, dto.ID),
	} {
		if _, err := e.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	got, err := e.svc.Get(ctx, dto.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ReplacementUnitID == nil || *got.ReplacementUnitID != unitB {
		t.Errorf("replacementUnitId = %v, want %s", got.ReplacementUnitID, unitB)
	}
	if got.ReturnFleetID == nil || *got.ReturnFleetID != "F1" {
		t.Errorf("returnFleetId = %v, want F1", got.ReturnFleetID)
	}
}

func TestGetBreakdownNotFound(t *testing.T) {
	e := newAPIEnv(t)
	if _, err := e.svc.Get(t.Context(), 424242); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get = %v, want ErrNotFound", err)
	}
}

func TestBreakdownDTOCheckType(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[BreakdownDTO]())
}

func TestBreakdownEventsCheckType(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[simBreakdown]())
}

// A report the tablet could not send keeps the time the operator pressed; sent again (the first answer was lost) it gives
// the open breakdown and tells the worker once more. Another operator, category or time is a new report: 409.
func TestCreateBreakdownQueued(t *testing.T) {
	e := newAPIEnv(t)
	now, err := time.Parse(time.RFC3339, simNow)
	if err != nil {
		t.Fatal(err)
	}
	queued := now.Add(-20 * time.Minute)
	in := CreateInput{UnitID: unitA, CategoryCode: categoryOK, QueuedAt: &queued}
	first, err := e.svc.Create(t.Context(), in, operatorID, "tablet", operatorID)
	if err != nil || !time.Time(first.ReportedAt).Equal(queued) {
		t.Fatalf("reported at %v, want %v: %v", time.Time(first.ReportedAt), queued, err)
	}
	near := queued.Add(119 * time.Second)
	in.QueuedAt = &near
	again, err := e.svc.Create(t.Context(), in, operatorID, "tablet", operatorID)
	if err != nil || again.ID != first.ID {
		t.Fatalf("again = %d, %v; want %d", again.ID, err, first.ID)
	}
	ops := opsData(t, e.rdb)
	if len(ops) != 2 || ops[0] != ops[1] {
		t.Errorf("evt:ops = %q, want the same report twice", ops)
	}
	far := queued.Add(120 * time.Second)
	for name, c := range map[string]struct {
		in CreateInput
		by string
	}{
		"not queued":     {CreateInput{UnitID: unitA, CategoryCode: categoryOK}, operatorID},
		"other time":     {CreateInput{UnitID: unitA, CategoryCode: categoryOK, QueuedAt: &far}, operatorID},
		"other operator": {CreateInput{UnitID: unitA, CategoryCode: categoryOK, QueuedAt: &queued}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.svc.Create(t.Context(), c.in, operatorID, "tablet", c.by)
			_ = appErr(t, err, apperr.CodeConflict)
		})
	}
}
