package dispatch

// Cases ported from DB:assignments.test.ts (assignmentFor, acknowledgeAssignment). The old test ran in a rollback on
// the seeded demo database; here a fresh migrated database holds the few rows each case needs. The assignment is
// compared as JSON text, because the key order is part of the contract.

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

const (
	apiOpr  = "OPR-1027"
	apiNote = "Fleet EX-01"
)

// apiPool is a migrated database with: trucks DT-103 and DT-305, loaders EX-01 (fleet F1, active) and EX-05 (fleet F5,
// inactive), the grader GR-01 (support task), the user `dispatcher`, one operator and the loading and dumping
// geofences of F1.
func apiPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	const geom = `ST_Multi(ST_GeomFromText('POLYGON((110 -3, 110.001 -3, 110.001 -3.001, 110 -3.001, 110 -3))', 4326))`
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('HD465-7R', 'dump_truck', 'K', 'HD', 'i'),
		   ('PC1250-8', 'excavator', 'K', 'PC', 'i'), ('GD825', 'grader', 'K', 'GD', 'i')`,
		`INSERT INTO unit (id, model_id, class, role) VALUES ('DT-103', 'HD465-7R', 'dump_truck', NULL),
		   ('DT-305', 'HD465-7R', 'dump_truck', NULL), ('EX-01', 'PC1250-8', 'excavator', 'loader'),
		   ('EX-05', 'PC1250-8', 'excavator', 'loader'), ('GR-01', 'GD825', 'grader', 'support:road_maintenance')`,
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste') ON CONFLICT DO NOTHING`,
		`INSERT INTO app_user (id, full_name, role, password_hash) VALUES ('dispatcher', 'Dina Dispatcher', 'dispatcher', 'x')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1027', 'Joko Susilo', 'A', 'operator')`,
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Loading 01', 'loading', ` + geom + `),
		   ('GF-DZ-T1', 'Dumping T1', 'dumping', ` + geom + `)`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, dump_geofence_id, is_active, calibration)
		   VALUES ('F1', 'Fleet EX-01', 'EX-01', 'OB', 'GF-LZ-01', 'GF-DZ-T1', true,
		           '{"ritase_per_truck_per_shift": 20.4, "per_shift_est": 5710}'),
		          ('F5', 'Fleet EX-05', 'EX-05', 'OB', NULL, NULL, false, '{}')`,
	} {
		exec(t, pool, q)
	}
	return pool
}

// assign closes the open assignment of the unit and opens a new one (fleetID nil = no fleet).
func assign(t *testing.T, pool *pgxpool.Pool, unit string, fleetID *string, startedAt time.Time) {
	t.Helper()
	exec(t, pool, `UPDATE fleet_assignment SET ended_at = $2 WHERE unit_id = $1 AND ended_at IS NULL`, unit, startedAt)
	exec(t, pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ($1, $2, $3)`, unit, fleetID, startedAt)
}

func openSession(t *testing.T, pool *pgxpool.Pool, unit string, loginAt time.Time) {
	t.Helper()
	exec(t, pool, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
		VALUES ($1, $2, '2030-03-02', 'DS', $3)`, unit, apiOpr, loginAt)
}

func assignmentJSON(t *testing.T, pool *pgxpool.Pool, unit string) string {
	t.Helper()
	a, err := AssignmentFor(t.Context(), pool, unit)
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsjson.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func eq(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("assignment\n got  %s\n want %s", got, want)
	}
}

const places = `"load":{"id":"GF-LZ-01","name":"Loading 01"},"dump":{"id":"GF-DZ-T1","name":"Dumping T1"},"material":{"code":"OB","name":"Overburden","unit":"BCM"}`

func TestAssignmentForTruckWithFleet(t *testing.T) {
	pool := apiPool(t)
	assign(t, pool, "DT-103", ptr("F1"), at("06:00"))
	// no operator on EX-01: loader.operatorName null; ritase is Math.round(20.4)
	eq(t, assignmentJSON(t, pool, "DT-103"), `{"kind":"fleet","fleetId":"F1","fleetName":"`+apiNote+`","loader":{"unitId":"EX-01","operatorName":null},`+
		places+`,"dumpOverridden":false,"pending":null,"target":{"ritase":20},"assignedBy":null,"assignedAt":"2030-03-02T06:00:00.000Z","acknowledgedAt":null}`)
}

func TestAssignmentForLoaderOperatorName(t *testing.T) {
	pool := apiPool(t)
	assign(t, pool, "DT-103", ptr("F1"), at("06:00"))
	openSession(t, pool, "EX-01", at("06:00"))
	got := assignmentJSON(t, pool, "DT-103")
	want := `"loader":{"unitId":"EX-01","operatorName":"Joko Susilo"}`
	if !strings.Contains(got, want) {
		t.Errorf("assignment %s lacks %s", got, want)
	}
}

func TestAssignmentForAssignedByAndAck(t *testing.T) {
	pool := apiPool(t)
	assign(t, pool, "DT-103", ptr("F1"), at("06:00"))
	exec(t, pool, `UPDATE fleet_assignment SET assigned_by = 'dispatcher', acknowledged_at = $1 WHERE unit_id = 'DT-103' AND ended_at IS NULL`, at("06:10"))
	got := assignmentJSON(t, pool, "DT-103")
	for _, want := range []string{`"assignedBy":{"id":"dispatcher","name":"Dina Dispatcher"}`, `"acknowledgedAt":"2030-03-02T06:10:00.000Z"`} {
		if !strings.Contains(got, want) {
			t.Errorf("assignment %s lacks %s", got, want)
		}
	}
}

func TestAssignmentForLoaderOfActiveFleet(t *testing.T) {
	pool := apiPool(t)
	assign(t, pool, "DT-103", ptr("F1"), at("06:00"))
	assign(t, pool, "DT-305", ptr("F1"), at("06:00"))
	// trucks sit between target and assignedBy, in unit id order; production is the fleet's per_shift_est
	eq(t, assignmentJSON(t, pool, "EX-01"), `{"kind":"loader","fleetId":"F1","fleetName":"`+apiNote+`","loader":null,`+places+
		`,"target":{"production":5710,"unit":"BCM"},"trucks":["DT-103","DT-305"],"assignedBy":null,"assignedAt":null,"acknowledgedAt":null}`)
}

func TestAssignmentForLoaderOfInactiveFleet(t *testing.T) {
	pool := apiPool(t)
	// none, but the fleet is still named so the card can say which one
	eq(t, assignmentJSON(t, pool, "EX-05"), `{"kind":"none","fleetId":"F5","fleetName":"Fleet EX-05","loader":null,"load":null,"dump":null,`+
		`"material":null,"target":null,"assignedBy":null,"assignedAt":null,"acknowledgedAt":null}`)
	// switched on by a dispatcher at 07:30: loader card with no trucks yet and who/when
	exec(t, pool, `UPDATE fleet SET is_active = true, updated_by = 'dispatcher', updated_at = $1 WHERE id = 'F5'`, at("07:30"))
	eq(t, assignmentJSON(t, pool, "EX-05"), `{"kind":"loader","fleetId":"F5","fleetName":"Fleet EX-05","loader":null,"load":null,"dump":null,`+
		`"material":{"code":"OB","name":"Overburden","unit":"BCM"},"target":null,"trucks":[],`+
		`"assignedBy":{"id":"dispatcher","name":"Dina Dispatcher"},"assignedAt":"2030-03-02T07:30:00.000Z","acknowledgedAt":null}`)
}

func TestAssignmentForSupportNoneAndUnknown(t *testing.T) {
	pool := apiPool(t)
	// task comes last (the old code spreads EMPTY, then adds it)
	eq(t, assignmentJSON(t, pool, "GR-01"), `{"kind":"support","fleetId":null,"fleetName":null,"loader":null,"load":null,"dump":null,`+
		`"material":null,"target":null,"assignedBy":null,"assignedAt":null,"acknowledgedAt":null,"task":"Perawatan jalan"}`)
	empty := `{"kind":"none","fleetId":null,"fleetName":null,"loader":null,"load":null,"dump":null,"material":null,"target":null,` +
		`"assignedBy":null,"assignedAt":null,"acknowledgedAt":null}`
	assign(t, pool, "DT-305", nil, at("06:00"))
	eq(t, assignmentJSON(t, pool, "DT-305"), empty)
	eq(t, assignmentJSON(t, pool, "NOPE-01"), empty)
}

func TestAcknowledgeAssignmentIdempotentPerSession(t *testing.T) {
	pool := apiPool(t)
	assign(t, pool, "DT-103", ptr("F1"), at("06:00"))
	assign(t, pool, "DT-305", nil, at("06:00"))
	ack := func(unit string, loginAt, now time.Time) *time.Time {
		t.Helper()
		got, err := AcknowledgeAssignment(t.Context(), pool, AckInput{UnitID: unit, OperatorID: apiOpr, At: now, SessionLoginAt: loginAt})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	same := func(got *time.Time, want time.Time) {
		t.Helper()
		if got == nil || !got.Equal(want) {
			t.Errorf("ack time = %v, want %v", got, want)
		}
	}
	l, t1 := at("06:00"), at("06:10")
	same(ack("DT-103", l, t1), t1)
	var by string
	if err := pool.QueryRow(t.Context(), `SELECT acknowledged_by FROM fleet_assignment WHERE unit_id = 'DT-103' AND ended_at IS NULL`).Scan(&by); err != nil || by != apiOpr {
		t.Errorf("acknowledged_by = %q, %v", by, err)
	}
	// a second tap: the accept time does not move
	same(ack("DT-103", l, at("06:11")), t1)
	// a new session after the old accept: replaced
	t3 := at("18:05")
	same(ack("DT-103", at("18:00"), t3), t3)
	// no fleet, not a truck: nothing to accept
	if got := ack("DT-305", l, t1); got != nil {
		t.Errorf("truck without fleet ack = %v, want nil", got)
	}
	if got := ack("EX-01", l, t1); got != nil {
		t.Errorf("loader ack = %v, want nil", got)
	}
}

func TestAPIPayloadTypes(t *testing.T) {
	t.Parallel()
	jsjson.CheckType(t, reflect.TypeFor[TabletAssignment]())
	jsjson.CheckType(t, reflect.TypeFor[OrderDTO]())
	jsjson.CheckType(t, reflect.TypeFor[AckResult]())
	jsjson.CheckType(t, reflect.TypeFor[simOrderCmd]())
}
