package realtime

import (
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

func opsEntries(t *testing.T, rdb *redis.Client) []redis.XMessage {
	t.Helper()
	msgs, err := rdb.XRange(t.Context(), StreamOps, "-", "+").Result()
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func TestPublishOpsRejectsInvalid(t *testing.T) {
	rdb := testenv.Redis(t)
	ctx := t.Context()
	rdb.Del(ctx, StreamOps)
	t.Cleanup(func() { rdb.Del(ctx, StreamOps) })

	bad := []any{
		OpsStatusSet{OpsBase: OpsBase{TS: "2026-11-05T07:30:00.000Z", Actor: "op", Type: "status_set"}, UnitID: "DT-01", Status: "flying", Source: "tablet"},
		OpsStatusSet{OpsBase: OpsBase{TS: "yesterday", Actor: "op", Type: "status_set"}, UnitID: "DT-01", Status: "standby", Source: "tablet"},
		OpsRulesChanged{OpsBase{TS: "2026-11-05T07:30:00.000Z", Actor: "", Type: "rules_changed"}},
		map[string]any{"type": "nope", "ts": "2026-11-05T07:30:00.000Z", "actor": "op"},
	}
	for i, ev := range bad {
		if err := PublishOps(ctx, rdb, ev); err == nil {
			t.Errorf("case %d: PublishOps accepted an invalid event", i)
		}
	}
	if n := len(opsEntries(t, rdb)); n != 0 {
		t.Errorf("%d entries written for invalid events, want 0", n)
	}
}

func TestPublishOpsXAdd(t *testing.T) {
	rdb := testenv.Redis(t)
	ctx := t.Context()
	rdb.Del(ctx, StreamOps)
	t.Cleanup(func() { rdb.Del(ctx, StreamOps) })

	reason := "P2H"
	if err := PublishOps(ctx, rdb, OpsStatusSet{
		OpsBase: OpsBase{TS: "2026-11-05T07:30:00.000Z", Actor: "OP-001", Type: "status_set"},
		UnitID:  "DT-01", Status: "standby", ReasonCode: &reason, Source: "tablet",
	}); err != nil {
		t.Fatal(err)
	}
	// Like JSON.stringify(opsEventSchema.parse(ev)): unknown keys dropped, defaults filled, schema key order.
	if err := PublishOps(ctx, rdb, map[string]any{
		"junk": 1, "categoryCode": "ENG", "breakdownId": 7, "unitId": "DT-02", "type": "breakdown_reported",
		"actor": "OP-002", "ts": "2026-11-05T07:31:00+08:00",
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`{"ts":"2026-11-05T07:30:00.000Z","actor":"OP-001","type":"status_set","unitId":"DT-01","status":"standby","reasonCode":"P2H","source":"tablet"}`,
		`{"ts":"2026-11-05T07:31:00+08:00","actor":"OP-002","type":"breakdown_reported","unitId":"DT-02","breakdownId":7,"categoryCode":"ENG","note":null,"lon":null,"lat":null}`,
	}
	msgs := opsEntries(t, rdb)
	if len(msgs) != len(want) {
		t.Fatalf("%d entries, want %d", len(msgs), len(want))
	}
	for i, m := range msgs {
		if len(m.Values) != 1 || m.Values[StreamDataField] != want[i] {
			t.Errorf("entry %d = %v, want %s=%s", i, m.Values, StreamDataField, want[i])
		}
	}
}

// The optional fields of a tablet status and the correction event of the control room (events.ts at 6c092b5).
func TestParseCorrectionOps(t *testing.T) {
	const base = `{"ts":"2026-11-05T07:30:00.000Z","actor":"OP-001","type":`
	e, err := ParseOps([]byte(base + `"status_set","unitId":"DT-01","status":"standby","reasonCode":"S01","source":"tablet","eventId":"a","queued":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := e.(OpsStatusSet); !ok || s.EventID == nil || *s.EventID != "a" || s.Queued == nil || !*s.Queued {
		t.Errorf("status_set = %+v", e)
	}
	if _, err := ParseOps([]byte(base + `"status_set","unitId":"DT-01","status":"standby","reasonCode":null,"source":"tablet","queued":null}`)); err == nil {
		t.Error("queued null accepted; it is optional, not nullable")
	}
	if e, err = ParseOps([]byte(base + `"cycles_corrected"}`)); err != nil || e.OpsType() != "cycles_corrected" {
		t.Errorf("cycles_corrected = %+v, %v", e, err)
	}
}
