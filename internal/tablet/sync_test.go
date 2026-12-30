package tablet

// Cases ported from M:tablet/tablet-sync.test.ts: DS 2020-03-02 (22.00 to 10.00 UTC), login 00.00, Operating since 00.30,
// site clock 05.00.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
)

type syncEnv struct {
	*env
	t *testing.T
	s auth.TabletSession
	n int
}

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	e := &syncEnv{env: flowEnv(t), t: t}
	e.clock("05:00")
	exec(t, e.pool, `INSERT INTO delay_code (code, category, name) VALUES ('S01', 'standby', 'Hujan'), ('S02', 'standby', 'Licin')
		ON CONFLICT DO NOTHING`)
	e.s = auth.TabletSession{UnitID: dt101, OperatorID: budi, SessionID: e.id(`INSERT INTO operator_session
		(unit_id, operator_id, shift_date, shift_code, login_at, hm_login, p2h)
		VALUES ('DT-101', 'OPR-1001', '2020-03-02', 'DS', '2020-03-02T00:00:00Z', 100, '{}') RETURNING id`)}
	e.log("00:30", "operating", "", "auto")
	var err error
	if e.s.Token, err = e.store.IssueTablet(t.Context(), dt101, budi, e.s.SessionID); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *syncEnv) clock(hhmm string) {
	e.t.Helper()
	if err := e.rdb.HSet(e.t.Context(), realtime.KeySimClock, "simTime", iso(at(hhmm))).Err(); err != nil {
		e.t.Fatal(err)
	}
}

func (e *syncEnv) id(q string) (id int64) {
	e.t.Helper()
	if err := e.pool.QueryRow(e.t.Context(), q).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// log starts a status row at hhmm and ends the one before.
func (e *syncEnv) log(hhmm, status, reason, source string) {
	e.t.Helper()
	ts := iso(at(hhmm))
	exec(e.t, e.pool, `UPDATE unit_state_log SET ended_at = '`+ts+`' WHERE unit_id = 'DT-101' AND ended_at IS NULL`,
		fmt.Sprintf(`INSERT INTO unit_state_log (unit_id, status, reason_code, started_at, source, shift_date, shift_code)
			VALUES ('DT-101', '%s', nullif('%s', ''), '%s', '%s', '2020-03-02', 'DS')`, status, reason, ts, source))
}

func (e *syncEnv) item(hhmm, kind, payload string) syncRaw {
	e.t.Helper()
	e.n++
	r := syncRaw{clientID: fmt.Sprintf("item-%06d", e.n)}
	raw := fmt.Sprintf(`{"clientId":"%s","sessionId":%d,"unitId":"DT-101","at":"%s","kind":"%s","payload":%s}`,
		r.clientID, e.s.SessionID, iso(at(hhmm)), kind, payload)
	if err := json.Unmarshal([]byte(raw), &r.fields); err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (r syncRaw) with(key string, v any) syncRaw { r.fields[key] = v; return r }

func (e *syncEnv) standby(hhmm, reason string) syncRaw {
	return e.item(hhmm, "status", `{"status":"standby","reasonCode":"`+reason+`"}`)
}

func (e *syncEnv) down(hhmm string) syncRaw {
	return e.item(hhmm, "breakdown", `{"categoryCode":"B01"}`)
}

func (e *syncEnv) msg(hhmm string) syncRaw {
	return e.item(hhmm, "message", `{"body":"Antri lama","quickCode":"Q02"}`)
}

// send is the outcome of every item as "outcome CODE", "" for an item without a result.
func (e *syncEnv) send(items ...syncRaw) []string {
	e.t.Helper()
	results, err := e.svc.Sync(e.t.Context(), e.cal, e.s, items)
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]string, len(items))
	for i, it := range items {
		for _, r := range results {
			if r.ClientID == it.clientID {
				out[i] = r.Outcome
				if r.Code != nil {
					out[i] += " " + *r.Code
				}
			}
		}
	}
	return out
}

func (e *syncEnv) want(got []string, want ...string) {
	e.t.Helper()
	if !slices.Equal(got, want) {
		e.t.Errorf("outcomes %q, want %q", got, want)
	}
}

// events is the evt:ops events of one type.
func (e *syncEnv) events(typ string) []map[string]any {
	e.t.Helper()
	return slices.DeleteFunc(e.ops(e.t), func(m map[string]any) bool { return m["type"] != typ })
}

func (e *syncEnv) count(what string, want int64) {
	e.t.Helper()
	if n := e.id(`SELECT count(*) FROM ` + what); n != want {
		e.t.Errorf("count of %s = %d, want %d", what, n, want)
	}
}

// "status, breakdown, dan pesan berlaku dengan jam operator menekan tombol, dan ditandai kiriman tertunda".
func TestSyncUsesTapTime(t *testing.T) {
	e := newSyncEnv(t)
	e.want(e.send(e.msg("02:00"), e.standby("03:00", "S01"), e.down("04:00")), "applied", "recorded SUPERSEDED", "applied")
	e.count(`breakdown WHERE reported_at = '2020-03-02T04:00:00Z' AND operator_id = 'OPR-1001'`, 1)
	e.count(`message WHERE sender_unit_id = 'DT-101' AND created_at = '2020-03-02T02:00:00Z'`, 1)
	if got := e.events("status_set"); len(got) != 0 {
		t.Errorf("status_set %v", got)
	}
}

// "cuma status terbaru yang berlaku, status lama jadi catatan yang tidak perlu ditampilkan".
func TestSyncNewestStatusOnly(t *testing.T) {
	e := newSyncEnv(t)
	e.want(e.send(e.standby("02:00", "S01"), e.standby("03:00", "S02")), "recorded SUPERSEDED", "applied")
	got := e.events("status_set")
	if len(got) != 1 || got[0]["reasonCode"] != "S02" || got[0]["ts"] != iso(at("03:00")) || got[0]["queued"] != true {
		t.Errorf("status_set %v", got)
	}
	// an older one that arrives later still does not replace it
	e.want(e.send(e.standby("02:30", "S01")), "recorded SUPERSEDED")
	if got := e.events("status_set"); len(got) != 1 {
		t.Errorf("status_set %v", got)
	}
	e.count(`tablet_sync`, 3)
	e.count(`tablet_sync WHERE code = 'SUPERSEDED' AND message IS NULL`, 2)
}

// "kirim ulang membalas hasil yang tersimpan tanpa dijalankan lagi".
func TestSyncResend(t *testing.T) {
	e := newSyncEnv(t)
	items := []syncRaw{e.msg("02:00"), e.down("04:00")}
	first := e.send(items...)
	e.want(e.send(items...), first...)
	e.count(`breakdown`, 1)
	e.count(`message`, 1)
	if got := e.events("breakdown_reported"); len(got) != 1 {
		t.Errorf("breakdown_reported %v", got)
	}
}

// "kiriman langsung yang balasannya hilang lalu masuk antrean dengan client id sama: tidak kembar"; the direct call sent
// again gets the first answer, not a 409.
func TestSyncAfterDirectCall(t *testing.T) {
	e := newSyncEnv(t)
	ctx := t.Context()
	s, b, code := e.standby("05:00", "S01"), e.down("05:00"), "S01"
	for range 2 {
		r, err := e.svc.SetStatusOnce(ctx, e.s, &s.clientID, "standby", &code)
		if err != nil || r.Status != "standby" || r.ReasonCode == nil || *r.ReasonCode != code {
			t.Fatalf("status %+v %v", r, err)
		}
	}
	var first int64
	for range 2 {
		r, err := e.svc.ReportBreakdownOnce(ctx, e.s, &b.clientID, "B01", nil)
		if err != nil || r == nil || (first != 0 && r.ID != first) {
			t.Fatalf("breakdown %+v %v", r, err)
		}
		first = r.ID
	}
	e.want(e.send(s, b), "applied", "applied")
	if n, m := len(e.events("status_set")), len(e.events("breakdown_reported")); n != 1 || m != 1 {
		t.Errorf("%d status_set, %d breakdown_reported, want 1 and 1", n, m)
	}
	e.count(`breakdown`, 1)
}

func TestDirectCallReplay(t *testing.T) {
	e := newSyncEnv(t)
	ctx := t.Context()
	b, code := "direct-0001", "S01"
	if _, err := e.svc.ReportBreakdownOnce(ctx, e.s, &b, "B01", nil); err != nil {
		t.Fatal(err)
	}
	// resolved by now: the report did arrive, there is only nothing open to show
	exec(t, e.pool, `UPDATE breakdown SET status = 'resolved', resolved_at = '2020-03-02T05:00:00Z'`)
	if r, err := e.svc.ReportBreakdownOnce(ctx, e.s, &b, "B01", nil); err != nil || r != nil {
		t.Errorf("replay after repair %+v %v", r, err)
	}
	// without a client id every call runs
	for range 2 {
		if _, err := e.svc.SetStatusOnce(ctx, e.s, nil, "standby", &code); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.events("status_set"); len(got) != 2 {
		t.Errorf("status_set %v", got)
	}
}

// A direct resend of an item the queue only recorded is a 409.
func TestDirectResendOfRecorded(t *testing.T) {
	e := newSyncEnv(t)
	old, code := e.standby("02:00", "S01"), "S01"
	e.send(old, e.standby("03:00", "S02"))
	_, err := e.svc.SetStatusOnce(t.Context(), e.s, &old.clientID, "standby", &code)
	wantErr(t, err, 409, apperr.CodeConflict, "Status yang lebih baru sudah berlaku.")
}

// "server terganggu di tengah: tidak ada hasil, dikirim ulang, breakdown tetap satu dan sampai ke worker".
func TestSyncServerFailure(t *testing.T) {
	e := newSyncEnv(t)
	items := []syncRaw{e.standby("03:00", "S01"), e.down("04:00")}
	e.rdb.Del(t.Context(), realtime.StreamOps)
	e.rdb.Set(t.Context(), realtime.StreamOps, "x", 0) // XADD fails: wrong type
	e.want(e.send(items...), "", "")
	e.count(`tablet_sync`, 0)
	e.rdb.Del(t.Context(), realtime.StreamOps)
	e.rec.Reset()
	e.want(e.send(items...), "recorded SUPERSEDED", "applied")
	e.count(`breakdown`, 1)
	if got := e.events("breakdown_reported"); len(got) != 1 {
		t.Errorf("breakdown_reported %v", got)
	}
}

// "kiriman langsung yang sebenarnya sudah berlaku, lalu dikirim ulang dengan jam tekan: berlaku, bukan ditolak".
func TestSyncAlreadyInForce(t *testing.T) {
	e := newSyncEnv(t)
	e.log("03:01", "standby", "S01", "tablet") // the answer got lost and the outcome was never stored
	e.want(e.send(e.standby("03:00", "S01")), "applied")
	exec(t, e.pool, `INSERT INTO breakdown (unit_id, operator_id, category_code, source, status, reported_at)
		VALUES ('DT-101', 'OPR-1001', 'B01', 'tablet', 'reported', '2020-03-02T04:01:00Z')`)
	e.want(e.send(e.down("04:00")), "applied")
	e.count(`breakdown`, 1)
	if got := e.events("breakdown_reported"); len(got) != 1 { // the event that got lost then
		t.Errorf("breakdown_reported %v", got)
	}
}

// "Redis putus: ditolak sementara sebelum ada yang tersimpan, tablet menyimpan antreannya".
func TestSyncRedisDown(t *testing.T) {
	e := newSyncEnv(t)
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = dead.Close() })
	svc := NewService(e.pool, dead, e.store, breakdown.NewService(e.pool, dead), operator.NewService(e.pool), road.NewGraphCache(e.pool))
	_, err := svc.Sync(t.Context(), e.cal, e.s, []syncRaw{e.standby("03:00", "S01")})
	wantErr(t, err, 503, apperr.CodeUnavailable, "Server sedang terganggu. Coba lagi sebentar lagi.")
	e.count(`tablet_sync`, 0)
}

// "status atau breakdown dari control room yang lebih baru tetap di atas".
func TestSyncNewerFromControlRoom(t *testing.T) {
	e := newSyncEnv(t)
	e.log("04:00", "standby", "S02", "dispatcher")
	e.want(e.send(e.standby("03:00", "S01")), "recorded NEWER_STATUS")
	e.want(e.send(e.down("03:30")), "recorded NEWER_STATUS")
	e.want(e.send(e.standby("04:30", "S01")), "applied")
	if got := e.events("breakdown_reported"); len(got) != 0 {
		t.Errorf("breakdown_reported %v", got)
	}
}

// "breakdown yang sudah dilaporkan dan diselesaikan control room sesudahnya tidak dibuka lagi".
func TestSyncBreakdownResolvedSince(t *testing.T) {
	e := newSyncEnv(t)
	exec(t, e.pool, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, resolved_at)
		VALUES ('DT-101', 'B01', 'dispatcher', 'resolved', '2020-03-02T02:00:00Z', '2020-03-02T04:00:00Z')`)
	e.want(e.send(e.down("03:00"), e.standby("03:30", "S01")), "recorded NEWER_STATUS", "recorded NEWER_STATUS")
}

// "potongan ganti aktivitas dan offline sesudahnya bukan perubahan status".
func TestSyncCutRowsAreNoChange(t *testing.T) {
	e := newSyncEnv(t)
	e.log("01:00", "standby", "S02", "dispatcher")
	e.log("03:30", "offline", "", "auto")
	e.log("04:00", "standby", "S02", "dispatcher")
	e.want(e.send(e.standby("03:00", "S01")), "applied")
}

// "shift yang sudah ditutup tidak berubah, pesan tetap sampai".
func TestSyncShiftClosed(t *testing.T) {
	e := newSyncEnv(t)
	exec(t, e.pool, `INSERT INTO shift_close (shift_date, shift_code, closed_by, closed_at)
		VALUES ('2020-03-02', 'DS', 'admin', '2020-03-02T04:30:00Z')`)
	e.want(e.send(e.standby("03:00", "S01"), e.down("03:10"), e.msg("03:20")),
		"recorded SHIFT_CLOSED", "recorded SHIFT_CLOSED", "applied")
	if got := e.ops(t); len(got) != 0 {
		t.Errorf("evt:ops %v", got)
	}
}

// "sesi sudah ditutup: cuma catatan atas nama operator asli, tidak ada yang berlaku". Over HTTP: another operator works on
// the unit by now and the token of the first one still books on the first one's session, never on the open one.
func TestSyncSessionClosed(t *testing.T) {
	e := newSyncEnv(t)
	exec(t, e.pool, `UPDATE operator_session SET logout_at = '2020-03-02T04:00:00Z'`)
	other := e.id(`INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
		VALUES ('DT-101', 'OPR-1003', '2020-03-02', 'DS', '2020-03-02T04:10:00Z') RETURNING id`)
	h := e.server()
	hdr := map[string]string{"Authorization": "Bearer " + e.s.Token}
	post := func(items ...syncRaw) (out struct {
		Data struct{ Results []TabletSyncResultDTO }
	},
	) {
		t.Helper()
		list := make([]map[string]any, len(items))
		for i, it := range items {
			list[i] = it.fields
		}
		b, _ := json.Marshal(map[string]any{"items": list})
		rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/sync", body: string(b), header: hdr})
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("%d %s", rec.Code, body(rec))
		}
		return out
	}
	r := post(e.standby("03:00", "S01"), e.down("03:10"), e.msg("03:20")).Data.Results
	if len(r) != 3 {
		t.Fatalf("results %+v", r)
	}
	for _, x := range r {
		if x.Outcome != "recorded" || x.Code == nil || *x.Code != "SESSION_CLOSED" {
			t.Errorf("result %+v", x)
		}
	}
	// the items claim the session of the operator who works now: refused, nothing stored
	r = post(e.standby("04:30", "S01").with("sessionId", other)).Data.Results
	if len(r) != 1 || r[0].Outcome != "rejected" || *r[0].Code != "SESSION_MISMATCH" {
		t.Errorf("other session %+v", r)
	}
	if got := e.ops(t); len(got) != 0 {
		t.Errorf("evt:ops %v", got)
	}
	e.count(`breakdown`, 0)
	e.count(`message`, 0)
	e.count(`tablet_sync y JOIN operator_session s ON s.id = y.session_id WHERE s.operator_id = 'OPR-1001'`, 3)
	e.count(`tablet_sync`, 3)
	// every other route still needs the open session
	if rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/start-work", header: hdr}); rec.Code != http.StatusUnauthorized {
		t.Errorf("start-work on a closed session: %d", rec.Code)
	}
}

// "login lewat batas umurnya: sesi masih terbuka di DB, kiriman tetap diterima sebagai catatan".
func TestSyncPastLoginLimit(t *testing.T) {
	e := newSyncEnv(t)
	e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", "2020-03-04T00:00:00.000Z")
	e.want(e.send(e.down("03:00")), "recorded SESSION_CLOSED")
}

// "kiriman sesi atau unit lain ditolak"; a token that is not one of this site is a 401 (cookie site lain).
func TestSyncOtherSession(t *testing.T) {
	e := newSyncEnv(t)
	e.want(e.send(e.standby("03:00", "S01").with("sessionId", float64(e.s.SessionID+1))), "rejected SESSION_MISMATCH")
	e.want(e.send(e.standby("03:00", "S01").with("unitId", dt102)), "rejected SESSION_MISMATCH")
	e.count(`tablet_sync`, 0)
	h := e.server()
	for _, hdr := range []map[string]string{nil, {"Authorization": "Bearer " + strings.Repeat("A", 43)}} {
		rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/sync", body: `{`, header: hdr})
		check(t, rec, http.StatusUnauthorized,
			`{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`)
	}
}

// "breakdown yang cuma jadi catatan: control room dapat satu alert, kecuali sudah tahu".
func TestSyncMissedBreakdownAlert(t *testing.T) {
	e := newSyncEnv(t)
	const alerts = `alert WHERE unit_id = 'DT-101' AND type = 'breakdown' AND created_at = '2020-03-02T05:00:00Z'`
	e.log("04:00", "standby", "S02", "dispatcher")
	late := e.item("03:30", "breakdown", `{"categoryCode":"B01","note":" rem bunyi "}`)
	r, err := e.svc.Sync(t.Context(), e.cal, e.s, []syncRaw{late})
	const told = "Laporan telat sampai, status unit tidak diubah jadi Breakdown. Control room dapat peringatan, kabari juga lewat radio."
	if err != nil || len(r) != 1 || *r[0].Code != "NEWER_STATUS" || *r[0].Message != told {
		t.Fatalf("%+v %v", r, err)
	}
	e.want(e.send(late), "recorded NEWER_STATUS")
	e.count(alerts, 1)
	e.count(alerts+` AND title = 'DT-101 laporan breakdown telat: Mesin' AND severity = 'warning'
		AND target_roles = '{dispatcher,maintenance}' AND message LIKE 'Ditekan operator % 11.30 saat tablet putus.% Catatan: rem bunyi'`, 1)
	ui := slices.DeleteFunc(e.rec.Lines(), func(l string) bool { return !strings.HasPrefix(l, `PUBLISH ui:events {"type":"alert"`) })
	if len(ui) != 1 {
		t.Errorf("ui:events %q", ui)
	}
	exec(t, e.pool, `UPDATE operator_session SET logout_at = '2020-03-02T04:30:00Z'`, `UPDATE breakdown_category SET safety_alert = true`)
	e.want(e.send(e.down("04:10")), "recorded SESSION_CLOSED")
	e.count(alerts, 2)
	e.count(alerts+` AND 'safety' = ANY(target_roles)`, 1)
	// the control room has a breakdown of this unit already
	exec(t, e.pool, `INSERT INTO breakdown (unit_id, category_code, source, reported_at)
		VALUES ('DT-101', 'B01', 'dispatcher', '2020-03-02T04:20:00Z')`)
	e.want(e.send(e.down("04:12")), "recorded SESSION_CLOSED")
	e.count(alerts, 2)
}

// "jam tablet yang meleset dibatasi antara login dan sekarang".
func TestSyncClampsTabletClock(t *testing.T) {
	e := newSyncEnv(t)
	e.want(e.send(e.msg("00:00").with("at", "2019-01-01T00:00:00.000Z"), e.msg("00:00").with("at", "2030-01-01T00:00:00.000Z")), "applied", "applied")
	e.count(`tablet_sync WHERE at = '2020-03-02T00:00:00Z'`, 1)
	e.count(`tablet_sync WHERE at = '2020-03-02T05:00:00Z'`, 1)
}

// "ditolak dengan alasan: kiriman rusak, status saat breakdown, mulai kerja pertama".
func TestSyncRejected(t *testing.T) {
	e := newSyncEnv(t)
	e.want(e.send(e.item("03:00", "status", `{"status":"breakdown","reasonCode":null}`)), "rejected INVALID")
	exec(t, e.pool, `INSERT INTO breakdown (unit_id, category_code, source, reported_at)
		VALUES ('DT-101', 'B01', 'dispatcher', '2020-03-02T01:00:00Z')`)
	e.want(e.send(e.standby("03:00", "S01")), "rejected CONFLICT")
	exec(t, e.pool, `DELETE FROM breakdown`, `DELETE FROM unit_state_log`)
	e.want(e.send(e.item("03:00", "status", `{"status":"operating","reasonCode":null}`)), "rejected WORK_NOT_STARTED")
}

// Back to work after a standby counts from the queue, but it does not accept an assignment the operator never saw.
func TestSyncBackToWork(t *testing.T) {
	e := newSyncEnv(t)
	exec(t, e.pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-101', 'F1', '2020-03-02T00:00:00Z')`)
	e.log("02:00", "standby", "S01", "tablet")
	e.setLive(t, dt101, "standby", "S01", 0)
	e.want(e.send(e.item("03:00", "status", `{"status":"operating","reasonCode":null}`)), "applied")
	if at, _ := e.ackOf(t, dt101); at != nil {
		t.Errorf("assignment accepted at %v", at)
	}
}

func TestParseSyncItem(t *testing.T) {
	long := strings.Repeat("x", 501)
	base := map[string]any{"sessionId": 1.0, "unitId": "DT-101", "at": "2020-03-02T03:00:00+08:00"}
	for _, c := range []struct {
		kind, payload string
		change        map[string]any
		want          string // stored payload, "" when refused
	}{
		{"status", `{"status":"standby","reasonCode":"S01","x":1}`, nil, `{"status":"standby","reasonCode":"S01"}`},
		{"status", `{"status":"operating","reasonCode":null}`, nil, `{"status":"operating","reasonCode":null}`},
		{"status", `{"status":"standby"}`, nil, ""},
		{"status", `{"status":"offline","reasonCode":null}`, nil, ""},
		{"status", `{"status":"standby","reasonCode":"X1"}`, nil, ""},
		{"status", `{"status":"standby","reasonCode":7}`, nil, ""},
		{"breakdown", `{"categoryCode":"B01"}`, nil, `{"categoryCode":"B01"}`},
		{"breakdown", `{"categoryCode":"B01","note":" a "}`, nil, `{"categoryCode":"B01","note":"a"}`},
		{"breakdown", `{"categoryCode":"B01","note":null}`, nil, ""},
		{"breakdown", `{"categoryCode":"B01","note":"` + long + `"}`, nil, ""},
		{"breakdown", `{"categoryCode":"X"}`, nil, ""},
		{"message", `{"body":" ok ","quickCode":"Q02"}`, nil, `{"body":"ok","quickCode":"Q02"}`},
		// "pesan ketikan bebas tidak diterima dari antrean"
		{"message", `{"body":"halo","quickCode":null}`, nil, ""},
		{"message", `{"body":" ","quickCode":"Q02"}`, nil, ""},
		{"message", `{"body":"{x}","quickCode":"Q02"}`, nil, ""},
		{"message", `{"body":"` + long + `","quickCode":"Q02"}`, nil, ""},
		{"other", `{}`, nil, ""},
		{"message", `[]`, nil, ""},
		{"breakdown", `{"categoryCode":"B01"}`, map[string]any{"sessionId": 1.5}, ""},
		{"breakdown", `{"categoryCode":"B01"}`, map[string]any{"sessionId": 0.0}, ""},
		{"breakdown", `{"categoryCode":"B01"}`, map[string]any{"sessionId": "1"}, ""},
		{"breakdown", `{"categoryCode":"B01"}`, map[string]any{"unitId": "x y"}, ""},
		{"breakdown", `{"categoryCode":"B01"}`, map[string]any{"at": "kemarin"}, ""},
	} {
		f := map[string]any{"kind": c.kind}
		for _, m := range []map[string]any{base, c.change} {
			for k, v := range m {
				f[k] = v
			}
		}
		var p any
		if err := json.Unmarshal([]byte(c.payload), &p); err != nil {
			t.Fatal(err)
		}
		f["payload"] = p
		it, ok := parseSyncItem(syncRaw{clientID: "item-0001", fields: f})
		got := ""
		if ok {
			b, _ := json.Marshal(it.payload())
			got = string(b)
			if !it.at.Equal(time.Date(2020, 3, 1, 19, 0, 0, 0, time.UTC)) {
				t.Errorf("at %v", it.at)
			}
		}
		if got != c.want {
			t.Errorf("%s %.60s %v: %q, want %q", c.kind, c.payload, c.change, got, c.want)
		}
	}
}

func TestSyncValidationOverHTTP(t *testing.T) {
	e := newSyncEnv(t)
	h := e.server()
	hdr := map[string]string{"Cookie": auth.CookieTablet + "=" + e.s.Token}
	en := withLang(hdr, "en")
	const bad = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid`
	const badEN = `{"error":{"code":"VALIDATION","message":"The submitted data is not valid`
	list := func(n int) string {
		return `{"items":[` + strings.TrimSuffix(strings.Repeat(`{"clientId":"item-0001"},`, n), ",") + `]}`
	}
	for _, c := range []struct {
		body   string
		header map[string]string
		want   string
	}{
		{`{`, hdr, `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`},
		{`[]`, hdr, bad + `: Input tidak valid: diharapkan object, diterima array."}}`},
		{`{}`, hdr, bad + ` (items): Input tidak valid: diharapkan array, diterima undefined."}}`},
		{`{"items":[1]}`, hdr, bad + ` (items.0): Input tidak valid: diharapkan object, diterima number."}}`},
		{`{"items":[{}]}`, hdr, bad + ` (items.0.clientId): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{`{"items":[{"clientId":"x"}]}`, hdr, bad + ` (items.0.clientId): String tidak valid: harus sesuai pola /^[\\w-]{8,64}$/."}}`},
		{list(0), hdr, bad + ` (items): Terlalu kecil: diharapkan array memiliki >=1 item."}}`},
		{list(101), hdr, bad + ` (items): Terlalu besar: diharapkan array memiliki <=100 item."}}`},
		{list(0), en, badEN + ` (items): Too small: expected array to have >=1 items."}}`},
		{list(101), en, badEN + ` (items): Too big: expected array to have <=100 items."}}`},
	} {
		rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/sync", body: c.body, header: c.header})
		if rec.Code != http.StatusBadRequest || body(rec) != c.want {
			t.Errorf("%.60s:\n got  %d %s\n want 400 %s", c.body, rec.Code, body(rec), c.want)
		}
	}
	// an item with another fault is its own result
	rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/sync", body: `{"items":[{"clientId":"item-0001"}]}`, header: hdr})
	check(t, rec, http.StatusOK, `{"data":{"results":[{"clientId":"item-0001","outcome":"rejected","code":"INVALID",`+
		`"message":"Isi kiriman tidak dikenal. Kirim ulang dari layar utama."}]}}`)
}

// The direct calls over HTTP with the same clientId twice: the same status code and body, one event.
func TestDirectResendOverHTTP(t *testing.T) {
	e := newSyncEnv(t)
	h := e.server()
	hdr := map[string]string{"Cookie": auth.CookieTablet + "=" + e.s.Token}
	for _, c := range []struct {
		path, body, event string
		status            int
	}{
		{"status", `{"status":"standby","reasonCode":"S01","clientId":"direct-0001"}`, "status_set", http.StatusOK},
		{"breakdown", `{"categoryCode":"B01","clientId":"direct-0002"}`, "breakdown_reported", http.StatusCreated},
	} {
		var first string
		for range 2 {
			rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/" + c.path, body: c.body, header: hdr})
			if rec.Code != c.status || (first != "" && body(rec) != first) {
				t.Errorf("%s: %d %s\nfirst %s", c.path, rec.Code, body(rec), first)
			}
			first = body(rec)
		}
		if got := e.events(c.event); len(got) != 1 {
			t.Errorf("%s: events %v", c.path, got)
		}
	}
}
