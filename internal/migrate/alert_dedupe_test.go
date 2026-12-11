package migrate_test

import (
	"testing"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

const alertDedupeMigration = "migrations/20261211083907_fmsbe_alert_dedupe.sql"

// The dedupe migration on a database that already holds duplicate worker alerts (Q-P3-4): the oldest id per key stays,
// the user activity of a removed duplicate moves to it, and rows outside the key are untouched.
func TestAlertDedupeMigration(t *testing.T) {
	pool := migratetest.Migrated(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, migrationSection(t, alertDedupeMigration, "down")); err != nil {
		t.Fatalf("down: %v", err)
	}
	const at = "'2026-12-01T06:00:00Z'"
	for _, sql := range []string{
		"INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'b', 'm', 'i')",
		"INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M1', 'dump_truck')",
		// ids 1 and 2: idle duplicate; 3: refuel deviation; 4: its twin (not in the key); 5 and 6: two geofences;
		// 7 and 8: breakdown twins (not in the key)
		"INSERT INTO alert (type, severity, unit_id, title, created_at) VALUES ('idle', 'info', 'DT-101', 'a', " + at + ")",
		"INSERT INTO alert (type, severity, unit_id, title, created_at) VALUES ('idle', 'info', 'DT-101', 'b', " + at + ")",
		"INSERT INTO alert (type, severity, unit_id, ref_table, ref_id, title, created_at) VALUES " +
			"('fuel_anomaly', 'warning', 'DT-101', 'refuel_event', 1, 'r', " + at + ")",
		"INSERT INTO alert (type, severity, unit_id, ref_table, ref_id, title, created_at) VALUES " +
			"('fuel_anomaly', 'warning', 'DT-101', 'refuel_event', 1, 'r', " + at + ")",
		"INSERT INTO alert (type, severity, unit_id, title, created_at, payload) VALUES " +
			"('geofence_violation', 'critical', 'DT-101', 'g', " + at + ", '{\"geofenceId\":\"GF-1\"}')",
		"INSERT INTO alert (type, severity, unit_id, title, created_at, payload) VALUES " +
			"('geofence_violation', 'critical', 'DT-101', 'g', " + at + ", '{\"geofenceId\":\"GF-2\"}')",
		"INSERT INTO alert (type, severity, unit_id, title, created_at) VALUES ('breakdown', 'critical', 'DT-101', 'x', " + at + ")",
		"INSERT INTO alert (type, severity, unit_id, title, created_at) VALUES ('breakdown', 'critical', 'DT-101', 'x', " + at + ")",
		"INSERT INTO alert_activity (alert_id, actor, action) VALUES (1, 'system', 'created'), (2, 'system', 'created')," +
			" (2, 'dispatcher1', 'acknowledged')",
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	if _, err := pool.Exec(ctx, migrationSection(t, alertDedupeMigration, "up")); err != nil {
		t.Fatalf("up: %v", err)
	}
	var ids string
	if err := pool.QueryRow(ctx, "SELECT string_agg(id::text, ',' ORDER BY id) FROM alert").Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if ids != "1,3,4,5,6,7,8" {
		t.Errorf("alert ids = %s, want 1,3,4,5,6,7,8", ids)
	}
	var acts string
	if err := pool.QueryRow(ctx,
		"SELECT string_agg(alert_id::text || ' ' || action, ',' ORDER BY id) FROM alert_activity").Scan(&acts); err != nil {
		t.Fatal(err)
	}
	if acts != "1 created,1 acknowledged" {
		t.Errorf("activity = %s, want 1 created,1 acknowledged", acts)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO alert (type, severity, unit_id, title, created_at) VALUES "+
		"('idle', 'info', 'DT-101', 'c', "+at+") ON CONFLICT DO NOTHING"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM alert WHERE type = 'idle'").Scan(&n); err != nil || n != 1 {
		t.Errorf("idle rows after a duplicate insert = %d (%v), want 1", n, err)
	}
}
