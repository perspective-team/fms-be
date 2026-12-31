package tablet

// Cases ported one to one from M:tablet/start-work.test.ts, shift-end.test.ts and fit-check.test.ts. The old tests
// mocked Redis, the publishers and openBreakdownForUnit; here Redis is the slot Redis (published lines through redisrec)
// and an open breakdown is a real row. DT-103 (fleet F1) is DT-101 here, DT-305 (no assignment) is DT-102.

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// flowEnv is newEnv at 10.00 UTC on the old test day plus fleet F1 (fleetF1), the delay codes, the "Lainnya"
// category and DT-101's conversation.
func flowEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, iso(at("10:00")))
	exec(t, e.pool,
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste')`,
		`INSERT INTO delay_code (code, category, name) VALUES ('S06', 'standby', 'Menunggu perintah'),
		  ('S12', 'standby', 'Istirahat'), ('D01', 'delay', 'Antre'), ('M01', 'maintenance', 'Servis') ON CONFLICT DO NOTHING`,
		`INSERT INTO breakdown_category (code, name) VALUES ('B09', 'Lainnya')`,
		`INSERT INTO conversation (id, kind, unit_id, title) VALUES ('unit:DT-101', 'unit', 'DT-101', 'DT-101')`,
	)
	exec(t, e.pool, fleetF1...)
	for _, u := range []string{dt101, dt102} {
		e.rdb.Del(t.Context(), realtime.KeyLiveUnit(u))
		t.Cleanup(func() { e.rdb.Del(t.Context(), realtime.KeyLiveUnit(u)) })
	}
	return e
}

func iso(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// open is the old seed(): open sessions of the unit or OPR-1001 closed, the unit's assignment replaced by one to F1
// (fleet false: none), then a session logged in at 06.00 with HM 100 and the given P2H JSON ("" = no P2H yet).
func (e *env) open(t *testing.T, unitID string, fleet bool, p2h string) auth.TabletSession {
	t.Helper()
	exec(t, e.pool,
		`UPDATE operator_session SET logout_at = '2020-03-02T05:00:00Z' WHERE logout_at IS NULL AND (unit_id = '`+unitID+`' OR operator_id = 'OPR-1001')`,
		`UPDATE fleet_assignment SET ended_at = '2020-03-02T05:00:00Z' WHERE unit_id = '`+unitID+`' AND ended_at IS NULL`)
	if fleet {
		exec(t, e.pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('`+unitID+`', 'F1', '2020-03-02T05:00:00Z')`)
	}
	var p *string
	if p2h != "" {
		p = &p2h
	}
	var id int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login, p2h)
		VALUES ($1, 'OPR-1001', '2020-03-02', 'DS', '2020-03-02T06:00:00Z', 100, $2::jsonb) RETURNING id`, unitID, p).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return auth.TabletSession{UnitID: unitID, OperatorID: budi, SessionID: id}
}

func (e *env) setLive(t *testing.T, unitID, st, rs string, spd float64) {
	t.Helper()
	r := "null"
	if rs != "" {
		r = `"` + rs + `"`
	}
	v := fmt.Sprintf(`{"id":"%s","st":"%s","rs":%s,"spd":%v,"hm":100}`, unitID, st, r, spd)
	if err := e.rdb.Set(t.Context(), realtime.KeyLiveUnit(unitID), v, 0).Err(); err != nil {
		t.Fatal(err)
	}
}

// liveHM is setLive for the tests that need only the telemetry HM.
func (e *env) liveHM(t *testing.T, unitID string, hm float64) {
	t.Helper()
	v := fmt.Sprintf(`{"id":"%s","st":"standby","rs":null,"spd":0,"hm":%v}`, unitID, hm)
	if err := e.rdb.Set(t.Context(), realtime.KeyLiveUnit(unitID), v, 0).Err(); err != nil {
		t.Fatal(err)
	}
}

// withTemplate is the old test template for dump trucks: `a` code AA (stop), `b` code A (may run, fix in 24 h).
func (e *env) withTemplate(t *testing.T) {
	t.Helper()
	exec(t, e.pool, `DELETE FROM p2h_template`,
		`INSERT INTO p2h_template (id, doc_no, revision, title, unit_classes, danger_codes) VALUES
		  ('T-DT', 'FR-X', '003', 'P2H uji', '{dump_truck}',
		   '{"AA":{"action":"stop","label":"Stop operasi"},"A":{"action":"fix_24h","label":"1 x 24 jam"}}')`,
		`INSERT INTO p2h_item (template_id, item_key, section_code, section_title, sort, label, danger_code) VALUES
		  ('T-DT', 'a', 'A', 'Luar', 1, 'Rem', 'AA'), ('T-DT', 'b', 'A', 'Luar', 2, 'Lampu kabin', 'A')`)
}

// openBreakdown inserts an open breakdown on the unit (the old openBreakdown mock returning an id) and returns its id.
func (e *env) openBreakdown(t *testing.T, unitID string) int64 {
	t.Helper()
	var id int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO breakdown (unit_id, category_code, source, reported_at)
		VALUES ($1, 'B01', 'dispatcher', '2020-03-02T07:00:00Z') RETURNING id`, unitID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// ops is the evt:ops events published so far, decoded.
func (e *env) ops(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range e.rec.Lines() {
		raw, ok := strings.CutPrefix(l, "XADD evt:ops ")
		if !ok {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// statusSets is the old statusSets(): the status_set events as "status/reasonCode/source".
func (e *env) statusSets(t *testing.T) []string {
	t.Helper()
	out := []string{}
	for _, m := range e.ops(t) {
		if m["type"] == "status_set" {
			out = append(out, fmt.Sprintf("%v/%v/%v", m["status"], m["reasonCode"], m["source"]))
		}
	}
	return out
}

func (e *env) has(t *testing.T, line string) bool {
	t.Helper()
	return slices.Contains(e.rec.Lines(), line)
}

func (e *env) ackOf(t *testing.T, unitID string) (at *time.Time, by *string) {
	t.Helper()
	if err := e.pool.QueryRow(t.Context(), `SELECT acknowledged_at, acknowledged_by FROM fleet_assignment
		WHERE unit_id = $1 AND ended_at IS NULL`, unitID).Scan(&at, &by); err != nil {
		t.Fatal(err)
	}
	return at, by
}

func wantErr(t *testing.T, err error, status int, code apperr.Code, msg string) {
	t.Helper()
	ae := appErr(t, err, code)
	if ae.GetStatus() != status || (msg != "" && ae.Message != msg) {
		t.Errorf("got %d %q, want %d %q", ae.GetStatus(), ae.Message, status, msg)
	}
}

func (e *env) noPublish(t *testing.T) {
	t.Helper()
	if l := e.rec.Lines(); len(l) != 0 {
		t.Errorf("published %q, want nothing", l)
	}
}

// ---- start-work.test.ts ----

// "sukses dari Standby S06: jam terima tercatat, status Operasi, papan diberi tahu".
func TestStartWorkFromS06(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	e.setLive(t, dt101, "standby", "S06", 0)
	r, err := e.svc.StartWork(t.Context(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "operating" || r.AcknowledgedAt == nil || !r.AcknowledgedAt.Equal(at("10:00")) {
		t.Errorf("result %+v", r)
	}
	ackAt, by := e.ackOf(t, dt101)
	if ackAt == nil || !ackAt.Equal(at("10:00")) || by == nil || *by != budi {
		t.Errorf("ack %v %v", ackAt, by)
	}
	e.lines(t, concat(assignmentChanged(dt101), []string{
		`XADD evt:ops {"ts":"2020-03-02T10:00:00.000Z","actor":"OPR-1001","type":"status_set","unitId":"DT-101","status":"operating","reasonCode":null,"source":"tablet"}`,
		`PUBLISH cmd:sim {"cmd":"set_status","unitId":"DT-101","status":"operating","reasonCode":null}`,
	})...)
}

// "diketuk dua kali: jam terima tetap yang pertama".
func TestStartWorkTwiceKeepsFirstAck(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	e.setLive(t, dt101, "standby", "S06", 0)
	if _, err := e.svc.StartWork(t.Context(), s, nil); err != nil {
		t.Fatal(err)
	}
	e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", iso(at("10:01")))
	r, err := e.svc.StartWork(t.Context(), s, nil)
	if err != nil || r.AcknowledgedAt == nil || !r.AcknowledgedAt.Equal(at("10:00")) {
		t.Errorf("second %+v %v", r, err)
	}
}

// "P2H belum dikirim: 409 P2H_REQUIRED tanpa publish".
func TestStartWorkNeedsP2H(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.setLive(t, dt101, "standby", "S04", 0)
	_, err := e.svc.StartWork(t.Context(), s, nil)
	wantErr(t, err, 409, apperr.CodeP2HRequired, "Kirim P2H dulu sebelum mulai kerja.")
	e.noPublish(t)
}

// "breakdown terbuka: 409 UNIT_BREAKDOWN".
func TestStartWorkBreakdown(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	e.setLive(t, dt101, "breakdown", "B01", 0)
	e.openBreakdown(t, dt101)
	_, err := e.svc.StartWork(t.Context(), s, nil)
	wantErr(t, err, 409, apperr.CodeUnitBreakdown, "")
	e.noPublish(t)
}

// "sudah Operasi: 409 ALREADY_OPERATING".
func TestStartWorkAlreadyOperating(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	e.setLive(t, dt101, "operating", "", 0)
	_, err := e.svc.StartWork(t.Context(), s, nil)
	wantErr(t, err, 409, apperr.CodeAlreadyOperating, "")
}

// "tanpa penugasan (DT-305): 409 NO_ASSIGNMENT".
func TestStartWorkNoAssignment(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt102, false, "{}")
	e.setLive(t, dt102, "standby", "S06", 0)
	_, err := e.svc.StartWork(t.Context(), s, nil)
	wantErr(t, err, 409, apperr.CodeNoAssignment, "Belum ada penugasan. Tunggu dispatcher.")
	e.noPublish(t)
}

// "P2H pernah ada X lalu breakdown selesai: boleh mulai tanpa P2H ulang".
func TestStartWorkAfterRepairedP2H(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, `{"failed":["oil"]}`)
	e.setLive(t, dt101, "standby", "S06", 0)
	if r, err := e.svc.StartWork(t.Context(), s, nil); err != nil || r.Status != "operating" {
		t.Fatalf("%+v %v", r, err)
	}
}

// "setStatus Operasi dari S06 = Mulai kerja (jam terima tercatat)"; brief: TestStatusOperatingIsStartWork.
func TestStatusOperatingIsStartWork(t *testing.T) {
	for _, from := range [][2]string{{"standby", "S06"}, {"standby", "S12"}, {"delay", "D01"}} {
		t.Run(from[1], func(t *testing.T) {
			e := flowEnv(t)
			s := e.open(t, dt101, true, "{}")
			e.setLive(t, dt101, from[0], from[1], 0)
			r, err := e.svc.SetStatus(t.Context(), s, "operating", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.AcknowledgedAt == nil || *r.AcknowledgedAt == nil || !(*r.AcknowledgedAt).Equal(at("10:00")) {
				t.Errorf("result %+v", r)
			}
			if ackAt, _ := e.ackOf(t, dt101); ackAt == nil || !ackAt.Equal(at("10:00")) {
				t.Errorf("ack %v", ackAt)
			}
			if got := e.statusSets(t); !slices.Equal(got, []string{"operating/<nil>/tablet"}) {
				t.Errorf("status sets %v", got)
			}
		})
	}
}

// "setStatus Operasi dari Delay tanpa P2H: 409 P2H_REQUIRED tanpa publish" and "... tanpa penugasan: 409 NO_ASSIGNMENT".
func TestStatusOperatingChecks(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.setLive(t, dt101, "delay", "D01", 0)
	_, err := e.svc.SetStatus(t.Context(), s, "operating", nil, nil)
	wantErr(t, err, 409, apperr.CodeP2HRequired, "")
	e.noPublish(t)

	s = e.open(t, dt102, false, "{}")
	e.setLive(t, dt102, "delay", "D01", 0)
	_, err = e.svc.SetStatus(t.Context(), s, "operating", nil, nil)
	wantErr(t, err, 409, apperr.CodeNoAssignment, "")
}

// "setStatus Operasi saat sudah Operasi: tidak ada yang berubah".
func TestStatusOperatingWhenOperating(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	e.setLive(t, dt101, "operating", "", 0)
	r, err := e.svc.SetStatus(t.Context(), s, "operating", nil, nil)
	if err != nil || r.Status != "operating" || r.ReasonCode != nil || r.AcknowledgedAt != nil {
		t.Errorf("%+v %v", r, err)
	}
	e.noPublish(t)
}

// Reason checks and the plain status path of setStatus (tablet.service.ts:606).
func TestStatusReasons(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	code := func(c string) *string { return &c }
	_, err := e.svc.SetStatus(t.Context(), s, "standby", code("S99"), nil)
	wantErr(t, err, 400, apperr.CodeBadRequest, "Alasan tidak dikenal.")
	_, err = e.svc.SetStatus(t.Context(), s, "delay", code("S12"), nil)
	wantErr(t, err, 400, apperr.CodeBadRequest, "Alasan tidak cocok dengan status yang dipilih.")
	_, err = e.svc.SetStatus(t.Context(), s, "standby", nil, nil)
	wantErr(t, err, 400, apperr.CodeBadRequest, "Pilih alasan standby atau delay dulu.")
	e.noPublish(t)

	r, err := e.svc.SetStatus(t.Context(), s, "standby", code("S12"), nil)
	if err != nil || r.Status != "standby" || *r.ReasonCode != "S12" || r.AcknowledgedAt != nil {
		t.Fatalf("%+v %v", r, err)
	}
	e.lines(t, standby(iso(at("10:00")), budi, dt101, "S12")...)
	if _, err := e.svc.SetStatus(t.Context(), s, "maintenance", code("M01"), nil); err != nil {
		t.Errorf("maintenance: %v", err)
	}

	e.rec.Reset()
	e.openBreakdown(t, dt101)
	_, err = e.svc.SetStatus(t.Context(), s, "standby", code("S12"), nil)
	wantErr(t, err, 409, apperr.CodeConflict,
		"Unit masih breakdown. Status kembali ke Operasi setelah control room menyelesaikan perbaikan.")
	e.noPublish(t)
}

func noAnswers() map[string]bool { return map[string]bool{} }

// "P2H dikirim ulang setelah sudah ada: jawaban sama, HM dan status tidak berubah"; brief: TestP2HReplayNoSideEffects.
func TestP2HReplayNoSideEffects(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	// telemetry went up meanwhile: a resend still does not overwrite the stored HM start
	e.liveHM(t, dt101, 999)
	r, err := e.svc.P2H(t.Context(), s, P2HInput{Items: map[string]bool{"a": true}})
	if err != nil || !r.OK || len(r.Failed) != 0 || len(r.Warnings) != 0 || r.BreakdownID != nil {
		t.Fatalf("%+v %v", r, err)
	}
	e.noPublish(t)
	var hm float64
	if err := e.pool.QueryRow(t.Context(), `SELECT hm_login FROM operator_session WHERE id = $1`, s.SessionID).Scan(&hm); err != nil || hm != 100 {
		t.Errorf("hm_login %v %v", hm, err)
	}
}

// "P2H tidak lolos dikirim ulang: breakdown yang sama, tidak dibuat lagi".
func TestP2HFailedReplay(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, `{"failed":["oil"]}`)
	bd := e.openBreakdown(t, dt101)
	r, err := e.svc.P2H(t.Context(), s, P2HInput{Items: map[string]bool{"oil": false}, Reasons: map[string]string{"oil": "bocor"}})
	if err != nil || r.OK || !slices.Equal(r.Failed, []string{"oil"}) || len(r.Warnings) != 0 || r.BreakdownID == nil || *r.BreakdownID != bd {
		t.Fatalf("%+v %v", r, err)
	}
	e.noPublish(t)
}

// "P2H dua kali bersamaan: cuma satu yang menyimpan dan mengubah status".
func TestP2HConcurrent(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.withTemplate(t)
	in := P2HInput{Items: map[string]bool{"a": true, "b": true}}
	type res struct {
		r   P2HResult
		err error
	}
	ch := make(chan res, 2)
	for range 2 {
		go func() {
			r, err := e.svc.P2H(t.Context(), s, in)
			ch <- res{r, err}
		}()
	}
	a, b := <-ch, <-ch
	if a.err != nil || b.err != nil || !a.r.OK || !b.r.OK || a.r.BreakdownID != nil || b.r.BreakdownID != nil {
		t.Fatalf("%+v %+v", a, b)
	}
	if got := e.statusSets(t); len(got) != 1 {
		t.Errorf("status sets %v, want one", got)
	}
}

// "P2H: jawaban harus pas dengan template kelas unit (kurang atau kunci asing ditolak)".
func TestP2HMustMatchTemplate(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.withTemplate(t)
	msg := "Isian P2H tidak cocok dengan formulir unit ini. Muat ulang tablet lalu isi lagi."
	_, err := e.svc.P2H(t.Context(), s, P2HInput{Items: map[string]bool{"a": true}})
	wantErr(t, err, 400, apperr.CodeBadRequest, msg)
	_, err = e.svc.P2H(t.Context(), s, P2HInput{Items: map[string]bool{"a": true, "b": true, "a01": true}})
	wantErr(t, err, 400, apperr.CodeBadRequest, msg)
	e.noPublish(t)
}

// "P2H poin X kode A (non-stop): lolos dengan peringatan, snapshot label dan kode tersimpan".
func TestP2HWarningSnapshot(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.withTemplate(t)
	r, err := e.svc.P2H(t.Context(), s, P2HInput{
		Items: map[string]bool{"a": true, "b": false}, Reasons: map[string]string{"b": "lampu mati"}, HM: f64(999999),
	})
	if err != nil || !r.OK || len(r.Failed) != 0 || !slices.Equal(r.Warnings, []string{"b"}) || r.BreakdownID != nil {
		t.Fatalf("%+v %v", r, err)
	}
	if got := e.statusSets(t); !slices.Equal(got, []string{"standby/S06/tablet"}) {
		t.Errorf("status sets %v", got)
	}
	var stored string
	if err := e.pool.QueryRow(t.Context(), `SELECT jsonb_build_object('templateId', p2h->'templateId', 'revision', p2h->'revision',
		'failed', p2h->'failed', 'warnings', p2h->'warnings', 'reasons', p2h->'reasons', 'findings', p2h->'findings',
		'docNo', p2h->'docNo', 'hm', p2h->'hm', 'hmSource', p2h->'hmSource', 'note', p2h->'note', 'at', p2h->'at', 'items', p2h->'items')::text
		FROM operator_session WHERE id = $1`, s.SessionID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	want := `{"at": "2020-03-02T10:00:00.000Z", "hm": 999999, "note": null, "docNo": "FR-X", "items": {"a": true, "b": false}, ` +
		`"failed": [], "reasons": {"b": "lampu mati"}, "findings": {"b": {"due": "1 x 24 jam", "code": "A", "label": "Lampu kabin", ` +
		`"action": "fix_24h"}}, "hmSource": "operator", "revision": "003", "warnings": ["b"], "templateId": "T-DT"}`
	if stored != want {
		t.Errorf("stored p2h\n got  %s\n want %s", stored, want)
	}
}

// "P2H poin X kode AA (stop): tidak lolos, unit breakdown" (open breakdown: note appended, status confirmed).
func TestP2HStopFailsIntoOpenBreakdown(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.withTemplate(t)
	bd := e.openBreakdown(t, dt101)
	r, err := e.svc.P2H(t.Context(), s, P2HInput{
		Items: map[string]bool{"a": false, "b": false}, Reasons: map[string]string{"a": "blong", "b": "mati"},
	})
	if err != nil || r.OK || !slices.Equal(r.Failed, []string{"a"}) || !slices.Equal(r.Warnings, []string{"b"}) ||
		r.BreakdownID == nil || *r.BreakdownID != bd {
		t.Fatalf("%+v %v", r, err)
	}
	if got := e.statusSets(t); !slices.Equal(got, []string{"breakdown/<nil>/tablet"}) {
		t.Errorf("status sets %v", got)
	}
	var desc string
	if err := e.pool.QueryRow(t.Context(), `SELECT description FROM breakdown WHERE id = $1`, bd).Scan(&desc); err != nil ||
		!strings.Contains(desc, "P2H tidak lolos (1 poin): Rem (blong)") {
		t.Errorf("description %q %v", desc, err)
	}
}

// No open breakdown: the P2H breakdown is created under category B09 with the note, like the Lapor breakdown button.
func TestP2HStopCreatesBreakdown(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.withTemplate(t)
	r, err := e.svc.P2H(t.Context(), s, P2HInput{
		Items: map[string]bool{"a": false, "b": true}, Reasons: map[string]string{"a": "blong"},
	})
	if err != nil || r.OK || r.BreakdownID == nil {
		t.Fatalf("%+v %v", r, err)
	}
	var cat, desc, src string
	if err := e.pool.QueryRow(t.Context(), `SELECT category_code, description, source FROM breakdown WHERE id = $1`, *r.BreakdownID).
		Scan(&cat, &desc, &src); err != nil || cat != P2HBreakdownCategory || desc != "P2H tidak lolos (1 poin): Rem (blong)" || src != "tablet" {
		t.Errorf("breakdown %q %q %q %v", cat, desc, src, err)
	}
	if !slices.ContainsFunc(e.ops(t), func(m map[string]any) bool { return m["type"] == "breakdown_reported" }) {
		t.Errorf("no breakdown_reported in %q", e.rec.Lines())
	}
}

// p2hHM is what the P2H stored: the session's HM start, and hm and hmSource of the P2H itself ("" for null).
func (e *env) p2hHM(t *testing.T, id int64) (login *float64, hm, source string) {
	t.Helper()
	if err := e.pool.QueryRow(t.Context(), `SELECT hm_login::float8, coalesce(p2h->>'hm', ''), coalesce(p2h->>'hmSource', '')
		FROM operator_session WHERE id = $1`, id).Scan(&login, &hm, &source); err != nil {
		t.Fatal(err)
	}
	return login, hm, source
}

// "P2H: HM awal diambil sistem (telemetri vs HM terakhir, yang lebih besar), bukan ketikan", "P2H: HM awal ketikan
// operator menggantikan HM sistem, sumber operator (Abel 16 Des)", plus the same number typed, telemetry behind the last
// HM, and no HM anywhere (the stored HM start stays).
func TestP2HSystemHM(t *testing.T) {
	const last = 200
	for _, c := range []struct {
		name       string
		prev       bool // a session of the unit that ended at HM 200
		live       float64
		typed      *float64
		login      float64
		hm, source string
	}{
		{"telemetry above the last HM", true, last + 12.34, nil, 212.3, "212.3", "system"},
		{"telemetry behind the last HM", true, 150, nil, last, "200", "system"},
		{"typed", true, 201, f64(203), 203, "203", "operator"},
		{"typed the filled-in value", true, 201.04, f64(201), 201, "201", "system"},
		{"typed below the telemetry", true, 220, f64(210), 210, "210", "operator"},
		{"no HM at all", false, 0, nil, 100, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := flowEnv(t)
			if c.prev {
				exec(t, e.pool, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, hm_logout)
					VALUES ('DT-102', 'OPR-1002', '2020-03-01', 'DS', '2020-03-01T06:00:00Z', '2020-03-01T10:00:00Z', 190, 200)`)
			}
			s := e.open(t, dt102, true, "") // no template for the unit: {} is the whole form
			if c.live > 0 {
				e.liveHM(t, dt102, c.live)
			}
			if _, err := e.svc.P2H(t.Context(), s, P2HInput{Items: noAnswers(), HM: c.typed}); err != nil {
				t.Fatal(err)
			}
			login, hm, source := e.p2hHM(t, s.SessionID)
			if login == nil || *login != c.login || hm != c.hm || source != c.source {
				t.Errorf("hm_login %v, p2h hm %q source %q; want %v %q %q", *login, hm, source, c.login, c.hm, c.source)
			}
		})
	}
}

// "P2H lolos: Standby S06, bukan Operasi".
func TestP2HPassIsStandbyS06(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.withTemplate(t)
	r, err := e.svc.P2H(t.Context(), s, P2HInput{Items: map[string]bool{"a": true, "b": true}})
	if err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	e.lines(t, standby(iso(at("10:00")), budi, dt101, "S06")...)
}

// "P2H lolos saat breakdown terbuka: status tidak diubah".
func TestP2HPassDuringBreakdown(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	e.withTemplate(t)
	e.openBreakdown(t, dt101)
	if _, err := e.svc.P2H(t.Context(), s, P2HInput{Items: map[string]bool{"a": true, "b": true}}); err != nil {
		t.Fatal(err)
	}
	e.noPublish(t)
}

// tablet.service.ts:443-480: X without a reason (checked first, even before a replay), and an HM start below the unit's
// last HM (unit without a template: only {} is accepted).
func TestP2HReasonsAndHMStart(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	_, err := e.svc.P2H(t.Context(), s, P2HInput{Items: map[string]bool{"a": false, "b": false}, Reasons: map[string]string{"a": ""}, HM: f64(1)})
	wantErr(t, err, 400, apperr.CodeBadRequest, "2 poin ditandai X tanpa alasan. Tulis alasan tiap poin X dulu.")

	s = e.open(t, dt102, true, "")
	exec(t, e.pool, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, hm_logout)
		VALUES ('DT-102', 'OPR-1002', '2020-03-01', 'DS', '2020-03-01T06:00:00Z', '2020-03-01T10:00:00Z', 200, 210.5)`)
	_, err = e.svc.P2H(t.Context(), s, P2HInput{Items: noAnswers(), HM: f64(210.4)})
	wantErr(t, err, 400, apperr.CodeBadRequest, "HM awal 210,4 lebih kecil dari HM terakhir unit ini (210,5). Cek lagi angka di HM meter.")
	var stored bool
	if err := e.pool.QueryRow(t.Context(), `SELECT p2h IS NOT NULL FROM operator_session WHERE id = $1`, s.SessionID).Scan(&stored); err != nil || stored {
		t.Errorf("p2h stored %v %v, want refused", stored, err)
	}
	e.noPublish(t)
	if r, err := e.svc.P2H(t.Context(), s, P2HInput{Items: noAnswers(), HM: f64(210.5)}); err != nil || !r.OK {
		t.Errorf("%+v %v", r, err)
	}
}

// The HM start fills the HM end of the unit's previous session that was left open without one (session_hm_filled).
func TestP2HFillsPreviousHmEnd(t *testing.T) {
	e := flowEnv(t)
	var prev int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, end_reason)
		VALUES ('DT-102', 'OPR-1002', '2020-03-01', 'NS', '2020-03-01T14:00:00Z', '2020-03-02T02:00:00Z', 200, 'timeout') RETURNING id`).Scan(&prev); err != nil {
		t.Fatal(err)
	}
	s := e.open(t, dt102, true, "")
	if _, err := e.svc.P2H(t.Context(), s, P2HInput{Items: noAnswers(), HM: f64(250)}); err != nil {
		t.Fatal(err)
	}
	e.lines(t, concat([]string{fmt.Sprintf(`XADD evt:ops {"ts":"2020-03-02T10:00:00.000Z","actor":"OPR-1001","type":"session_hm_filled","unitId":"DT-102","sessionId":%d}`, prev)},
		standby(iso(at("10:00")), budi, dt102, "S06"))...)
}

// ---- fit-check.test.ts ----

var fitOK = FitAnswers{Slept6h: true, Medication: false, Problem: false, Ready: true}

// "jawaban aman: tersimpan, tanpa alert".
func TestFitCheckSafe(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	fit, risks, err := e.svc.FitCheck(t.Context(), s, fitOK)
	if err != nil || !fit || len(risks) != 0 || risks == nil {
		t.Fatalf("%v %v %v", fit, risks, err)
	}
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM alert WHERE type = 'fit_to_work'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d alerts", n)
	}
	e.noPublish(t)
}

// "jawaban berisiko: alert peringatan ke control room, judul menyebut risikonya".
func TestFitCheckRisky(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	a := fitOK
	a.Slept6h, a.Ready = false, false
	fit, risks, err := e.svc.FitCheck(t.Context(), s, a)
	if err != nil || fit || !slices.Equal(risks, []string{"slept6h", "ready"}) {
		t.Fatalf("%v %v %v", fit, risks, err)
	}
	var sev, title, refTable string
	var roles []string
	if err := e.pool.QueryRow(t.Context(), `SELECT severity, title, target_roles, ref_table FROM alert
		WHERE type = 'fit_to_work' AND ref_id = $1`, s.SessionID).Scan(&sev, &title, &roles, &refTable); err != nil {
		t.Fatal(err)
	}
	if sev != "warning" || title != "DT-101: operator belum fit (tidur kurang dari 6 jam, belum siap bekerja)" ||
		!slices.Equal(roles, []string{"dispatcher", "safety"}) || refTable != "operator_session" {
		t.Errorf("alert %q %q %v %q", sev, title, roles, refTable)
	}
	lines := e.rec.Lines()
	if len(lines) != 2 || !strings.HasPrefix(lines[0], `PUBLISH ui:events {"type":"alert","data":{"id":`) ||
		!strings.HasPrefix(lines[1], `PUBLISH ui:unit:DT-101 {"type":"alert"`) {
		t.Errorf("published %q", lines)
	}
}

// "belum P2H: ditolak; dikirim dua kali: ditolak".
func TestFitCheckOrder(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "")
	_, _, err := e.svc.FitCheck(t.Context(), s, fitOK)
	wantErr(t, err, 409, apperr.CodeP2HRequired, "Kirim P2H dulu sebelum form bugar selamat.")
	s = e.open(t, dt101, true, "{}")
	if _, _, err := e.svc.FitCheck(t.Context(), s, fitOK); err != nil {
		t.Fatal(err)
	}
	_, _, err = e.svc.FitCheck(t.Context(), s, fitOK)
	wantErr(t, err, 409, apperr.CodeFitCheckDone, "Form bugar selamat sesi ini sudah dikirim.")
}

// ---- shift-end.test.ts ----

// shiftSeed is the old seed(): only this open session on DT-101 (login 06.00, HM start or nil), the unit Operating
// since the login.
func (e *env) shiftSeed(t *testing.T, hmLogin *float64) auth.TabletSession {
	t.Helper()
	exec(t, e.pool, `DELETE FROM operator_session WHERE unit_id = 'DT-101'`, `DELETE FROM unit_state_log WHERE unit_id = 'DT-101'`)
	var id int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login)
		VALUES ('DT-101', 'OPR-1001', '2020-03-02', 'DS', '2020-03-02T06:00:00Z', $1) RETURNING id`, hmLogin).Scan(&id); err != nil {
		t.Fatal(err)
	}
	exec(t, e.pool, `INSERT INTO unit_state_log (unit_id, status, started_at, ended_at, source, shift_date, shift_code)
		VALUES ('DT-101', 'operating', '2020-03-02T06:00:00Z', NULL, 'auto', '2020-03-02', 'DS')`)
	return auth.TabletSession{UnitID: dt101, OperatorID: budi, SessionID: id, Token: "tok"}
}

type sessionRow struct {
	LogoutAt               *time.Time
	EndReason, HmLogoutSrc *string
	HmLogout               *float64
}

func (e *env) rowOf(t *testing.T, id int64) sessionRow {
	t.Helper()
	var r sessionRow
	if err := e.pool.QueryRow(t.Context(), `SELECT logout_at, end_reason, hm_logout::float8, hm_logout_source FROM operator_session WHERE id = $1`, id).
		Scan(&r.LogoutAt, &r.EndReason, &r.HmLogout, &r.HmLogoutSrc); err != nil {
		t.Fatal(err)
	}
	return r
}

func f64(v float64) *float64 { return &v }

// "ringkasan sampai sekarang tanpa menutup sesi".
func TestShiftSummary(t *testing.T) {
	e := flowEnv(t)
	s := e.shiftSeed(t, f64(100))
	r, err := e.svc.ShiftSummary(t.Context(), e.cal, s)
	if err != nil {
		t.Fatal(err)
	}
	if !summaryAt10(r) {
		t.Errorf("%+v", r)
	}
	if e.rowOf(t, s.SessionID).LogoutAt != nil {
		t.Errorf("session closed")
	}
	if len(r.Materials) != 1 || r.Materials[0].Code != "OB" || r.Materials[0].Name != "Overburden" {
		t.Errorf("materials %+v", r.Materials)
	}
}

// summaryAt10 is the old expectation of the summary at 10.00 for a 06.00 login with HM 100.
func summaryAt10(r ShiftSummary) bool {
	sum := r.Summary
	return sum.WorkSeconds == 14400 && sum.HmStart != nil && float64(*sum.HmStart) == 100 && sum.HmEnd == nil &&
		r.HmStart != nil && *r.HmStart == 100 && r.LoginAt.Equal(at("06:00")) && r.EndsAt.Equal(at("10:00")) &&
		r.HmEnd != nil && *r.HmEnd == 100 && // no telemetry yet: the HM start of the session
		r.PrevHm == nil && r.Shift.Code == "DS" && r.Shift.Name == "Shift Siang"
}

// "lembur lewat jam ganti shift: nama shift tetap shift milik sesi, bukan shift sekarang".
func TestShiftSummaryOvertime(t *testing.T) {
	e := flowEnv(t)
	s := e.shiftSeed(t, f64(100))
	e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", iso(at("11:00")))
	r, err := e.svc.ShiftSummary(t.Context(), e.cal, s)
	if err != nil || r.Shift.Code != "DS" || r.Shift.Name != "Shift Siang" || r.Shift.ShiftDate != day {
		t.Errorf("%+v %v", r.Shift, err)
	}
}

// "HM di bawah HM awal: 400 HM_BELOW_START, sesi masih terbuka".
func TestShiftEndBelowStart(t *testing.T) {
	e := flowEnv(t)
	s := e.shiftSeed(t, f64(100))
	_, err := e.svc.ShiftEnd(t.Context(), s, f64(99.9), false)
	wantErr(t, err, 400, apperr.CodeHMBelowStart, "HM akhir 99,9 lebih kecil dari HM awal (100,0). Cek lagi angka di HM meter.")
	if e.rowOf(t, s.SessionID).LogoutAt != nil {
		t.Errorf("session closed")
	}
	e.noPublish(t)
}

// "HM awal kosong: batas bawah HM terakhir unit dari sesi lain".
func TestShiftEndWithoutHMStart(t *testing.T) {
	e := flowEnv(t)
	s := e.shiftSeed(t, nil)
	exec(t, e.pool, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, hm_logout)
		VALUES ('DT-101', 'OPR-1001', '2020-03-01', 'DS', '2020-03-01T06:00:00Z', '2020-03-01T10:00:00Z', 200, 210)`)
	_, err := e.svc.ShiftEnd(t.Context(), s, f64(209.9), false)
	wantErr(t, err, 400, apperr.CodeHMBelowStart, "HM akhir 209,9 lebih kecil dari HM terakhir unit (210,0). Cek lagi angka di HM meter.")
	if e.rowOf(t, s.SessionID).LogoutAt != nil {
		t.Errorf("session closed")
	}
	if _, err := e.svc.ShiftEnd(t.Context(), s, f64(500), false); err != nil {
		t.Fatal(err)
	}
	if r := e.rowOf(t, s.SessionID); r.HmLogout == nil || *r.HmLogout != 500 || r.HmLogoutSrc == nil || *r.HmLogoutSrc != "operator" {
		t.Errorf("row %+v", r)
	}
}

// "selisih besar tanpa konfirmasi: 400 HM_LARGE_GAP; dengan confirmLargeGap sukses".
func TestShiftEndLargeGap(t *testing.T) {
	e := flowEnv(t)
	s := e.shiftSeed(t, f64(100))
	_, err := e.svc.ShiftEnd(t.Context(), s, f64(110), false)
	wantErr(t, err, 400, apperr.CodeHMLargeGap, "Selisih HM 10,0 jam, padahal kerja 4,0 jam. Cek lagi HM meter, lalu konfirmasi.")
	if e.rowOf(t, s.SessionID).LogoutAt != nil {
		t.Errorf("session closed")
	}
	sum, err := e.svc.ShiftEnd(t.Context(), s, f64(110), true)
	if err != nil || sum.HmEnd == nil || float64(*sum.HmEnd) != 110 {
		t.Fatalf("%+v %v", sum, err)
	}
	if r := e.rowOf(t, s.SessionID); r.EndReason == nil || *r.EndReason != "shift_end" {
		t.Errorf("end reason %v", r.EndReason)
	}
}

// "isian sama dengan HM sistem (operator tidak mengganti): sumber system" and the three cases of "tanpa isian, HM akhir
// dari sistem (meeting 11 Des)": telemetry above the HM start, telemetry behind the last HM, no HM at all.
func TestShiftEndSystemHM(t *testing.T) {
	system := "system"
	for _, c := range []struct {
		name    string
		hmLogin *float64
		prev    bool // another session of the unit that ended at HM 210
		live    float64
		typed   *float64
		want    *float64
		source  *string
	}{
		{"typed the filled-in value", f64(100), false, 104.5, f64(104.5), f64(104.5), &system},
		{"telemetry above the HM start", f64(100), false, 104.46, nil, f64(104.5), &system},
		{"telemetry behind the last HM", nil, true, 150, nil, f64(210), &system},
		{"no telemetry: the HM start", f64(100), false, 0, nil, f64(100), &system},
		{"no HM at all", nil, false, 0, nil, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := flowEnv(t)
			s := e.shiftSeed(t, c.hmLogin)
			if c.prev {
				exec(t, e.pool, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, hm_logout)
					VALUES ('DT-101', 'OPR-1001', '2020-03-01', 'DS', '2020-03-01T06:00:00Z', '2020-03-01T10:00:00Z', 200, 210)`)
			}
			if c.live > 0 {
				e.liveHM(t, dt101, c.live)
			}
			pre, err := e.svc.ShiftSummary(t.Context(), e.cal, s)
			if err != nil || !reflect.DeepEqual(pre.HmEnd, c.want) {
				t.Errorf("summary hmEnd %v %v, want %v", pre.HmEnd, err, c.want)
			}
			sum, err := e.svc.ShiftEnd(t.Context(), s, c.typed, false)
			if err != nil || !reflect.DeepEqual((*float64)(sum.HmEnd), c.want) {
				t.Fatalf("closed with %v %v, want %v", sum.HmEnd, err, c.want)
			}
			row := e.rowOf(t, s.SessionID)
			if row.EndReason == nil || *row.EndReason != "shift_end" || !reflect.DeepEqual(row.HmLogout, c.want) ||
				!reflect.DeepEqual(row.HmLogoutSrc, c.source) {
				t.Errorf("row %+v, want hm %v source %v", row, c.want, c.source)
			}
		})
	}
}

// "sukses: baris ditutup, ringkasan, unit ditahan, cookie dihancurkan" (here: the token is revoked).
func TestShiftEndCloses(t *testing.T) {
	e := flowEnv(t)
	r := e.login(t, dt101, budi)
	exec(t, e.pool, `UPDATE operator_session SET login_at = '2020-03-02T06:00:00Z', hm_login = 100 WHERE id = `+itoa(r.SessionID))
	s := auth.TabletSession{UnitID: dt101, OperatorID: budi, SessionID: r.SessionID, Token: r.Token}
	e.liveHM(t, dt101, 104.5)
	e.rec.Reset()
	sum, err := e.svc.ShiftEnd(t.Context(), s, nil, false)
	if err != nil || sum.HmStart == nil || float64(*sum.HmStart) != 100 || float64(*sum.HmEnd) != 104.5 || sum.WorkSeconds != 14400 {
		t.Fatalf("%+v %v", sum, err)
	}
	row := e.rowOf(t, s.SessionID)
	if *row.EndReason != "shift_end" || *row.HmLogout != 104.5 || *row.HmLogoutSrc != "system" || !row.LogoutAt.Equal(at("10:00")) {
		t.Errorf("row %+v", row)
	}
	now := iso(at("10:00"))
	e.lines(t, append(hold(now, budi, dt101, false),
		`PUBLISH ui:events {"type":"shift_ended","data":{"unitId":"DT-101","operatorName":"Budi","at":"`+now+`"}}`)...)
	if open, _ := opsession.OpenSessions(t.Context(), e.pool, opsession.Filter{UnitID: dt101}); len(open) != 0 {
		t.Errorf("open sessions %v", open)
	}
	// the token stays for the queue of a tablet that never got this answer
	var revoked bool
	if err := e.pool.QueryRow(t.Context(), `SELECT revoked_at IS NOT NULL FROM auth_session`).Scan(&revoked); err != nil || revoked {
		t.Errorf("token revoked: %v", err)
	}
}

// "unit breakdown terbuka: status_set tidak dipublish, hold tetap".
func TestShiftEndInBreakdown(t *testing.T) {
	e := flowEnv(t)
	s := e.shiftSeed(t, f64(100))
	e.openBreakdown(t, dt101)
	if _, err := e.svc.ShiftEnd(t.Context(), s, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := e.statusSets(t); len(got) != 0 {
		t.Errorf("status sets %v", got)
	}
	if !e.has(t, simTablet(dt101, false)) {
		t.Errorf("no hold in %q", e.rec.Lines())
	}
}

// "panggilan kedua (sesi sudah tertutup): 401 TABLET_LOGIN_REQUIRED, tidak ada hold kedua"; brief: TestShiftEndTwiceUnauthorized
// (the HTTP half is in flow_handler_test.go).
func TestShiftEndTwiceUnauthorized(t *testing.T) {
	e := flowEnv(t)
	s := e.shiftSeed(t, f64(100))
	if _, err := e.svc.ShiftEnd(t.Context(), s, nil, false); err != nil {
		t.Fatal(err)
	}
	e.rec.Reset()
	_, err := e.svc.ShiftEnd(t.Context(), s, nil, false)
	wantErr(t, err, 401, apperr.CodeTabletLoginRequired, "")
	e.noPublish(t)
}

// ---- messages, breakdown, ack ----

// brief: TestMessageBlockedWhenMoving (speed above rules.chat.block_free_text_over_kmh; since 6c092b59 the
// site files say 999, so in practice free text is always allowed).
func TestMessageBlockedWhenMoving(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	e.setLive(t, dt101, "operating", "", 999.5)
	ctx := sitestate.WithState(t.Context(), sitestate.State{Profile: sitestate.DefaultProfile}) // as sitestate.Middleware
	_, err := e.svc.SendMessage(ctx, s, chat.SendInput{Body: "halo"})
	wantErr(t, err, 409, apperr.CodeConflict, "Ketik pesan saat unit berhenti. Saat jalan pakai tombol pesan cepat.")
	e.noPublish(t)

	q := "Q01"
	if _, err := e.svc.SendMessage(ctx, s, chat.SendInput{Body: "Siap", QuickCode: &q}); err != nil {
		t.Errorf("quick message while moving: %v", err)
	}
	e.setLive(t, dt101, "operating", "", 999)
	if m, err := e.svc.SendMessage(ctx, s, chat.SendInput{Body: "halo"}); err != nil || m.Body != "halo" {
		t.Errorf("at the limit: %+v %v", m, err)
	}
}

// reportBreakdown: "Lainnya" (B09) needs a note of 3 characters (UTF-16 length), others go to breakdown.Create.
func TestReportBreakdown(t *testing.T) {
	e := flowEnv(t)
	s := e.open(t, dt101, true, "{}")
	short := "ab"
	_, err := e.svc.ReportBreakdown(t.Context(), s, P2HBreakdownCategory, &short, nil)
	wantErr(t, err, 400, apperr.CodeNoteRequired, "Tulis kerusakannya dulu untuk breakdown Lainnya, minimal 3 huruf.")
	_, err = e.svc.ReportBreakdown(t.Context(), s, P2HBreakdownCategory, nil, nil)
	wantErr(t, err, 400, apperr.CodeNoteRequired, "")
	e.noPublish(t)
	emoji := "\U0001F527x" // two UTF-16 units plus one: length 3
	b, err := e.svc.ReportBreakdown(t.Context(), s, P2HBreakdownCategory, &emoji, nil)
	if err != nil || b.UnitID != dt101 || b.OperatorID == nil || *b.OperatorID != budi || b.Source != "tablet" {
		t.Fatalf("%+v %v", b, err)
	}
}
