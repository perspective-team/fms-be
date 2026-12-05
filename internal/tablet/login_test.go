package tablet

// Cases ported from M:tablet/tablet-login.test.ts. The old test mocked the DB, Redis, publishOps and the cookie; here
// the rows are real (migrated database), the clock and PIN counter are the slot Redis, and redisrec keeps every XADD
// and PUBLISH in send order, so the publish order and payload bytes are asserted (instead of a PSUBSCRIBE: the
// recorder also orders evt:ops against the pub/sub channels, which is what the parity harness compares).

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/realtime"
)

func concat(parts ...[]string) []string { return slices.Concat(parts...) }

// "di unit yang sama: ditutup replaced, unit tidak ditahan": the old session of another operator on this unit is
// closed replaced at the site time, nothing is held, the unit goes to Standby S04.
func TestLoginSameUnitReplacedNotHeld(t *testing.T) {
	e := newEnv(t, noon)
	old := e.session(t, dt101, dedi, "tablet")
	r := e.login(t, dt101, budi)
	if got := e.endReason(t, old); got != "replaced" {
		t.Errorf("old session end_reason %q, want replaced", got)
	}
	var logout time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT logout_at FROM operator_session WHERE id = $1`, old).Scan(&logout); err != nil {
		t.Fatal(err)
	}
	if !logout.Equal(ts(noon)) {
		t.Errorf("logout_at %v, want the site time %s", logout, noon)
	}
	if n := e.openCount(t, dt101); n != 1 {
		t.Errorf("%d open sessions on DT-101, want 1", n)
	}
	if r.UnitID != dt101 || r.OperatorID != budi || r.OperatorName != "Budi" || r.SessionID == old || r.Token == "" {
		t.Errorf("result: unit %s operator %s (%s) session %d (old %d), token empty %t", r.UnitID, r.OperatorID, r.OperatorName,
			r.SessionID, old, r.Token == "")
	}
	e.lines(t, attach(noon, dt101, budi, "Budi", r.SessionID, false)...)
	// the login marks the new session as seen (touchTablet): sim clock = the site time, TTL 86400 s
	key := realtime.KeyTabletSeen(r.SessionID)
	var seen struct{ Wall, Sim int64 }
	if raw, err := e.rdb.Get(t.Context(), key).Result(); err != nil {
		t.Errorf("%s: %v", key, err)
	} else if err := json.Unmarshal([]byte(raw), &seen); err != nil || seen.Sim != ts(noon).UnixMilli() {
		t.Errorf("%s = %q (%v), want sim %d", key, raw, err, ts(noon).UnixMilli())
	}
	if d := e.rdb.TTL(t.Context(), key).Val(); d < 86390*time.Second || d > 86400*time.Second {
		t.Errorf("%s TTL %v, want 86400 s", key, d)
	}
}

// "unit yang dipegang sedang breakdown: status tidak diubah".
func TestLoginUnitInBreakdownKeepsStatus(t *testing.T) {
	e := newEnv(t, noon)
	e.breakdown(t, dt101)
	r := e.login(t, dt101, budi)
	e.lines(t, attach(noon, dt101, budi, "Budi", r.SessionID, true)...)
}

// "di unit lain: ditutup replaced, unit lama Standby S07 dan ditahan" and "tablet di unit lain: operator_changed null
// untuk unit yang ditahan": the held unit is published first, then the new unit.
func TestLoginOtherUnitHeld(t *testing.T) {
	e := newEnv(t, noon)
	old := e.session(t, dt102, budi, "tablet")
	r := e.login(t, dt101, budi)
	if got := e.endReason(t, old); got != "replaced" {
		t.Errorf("old session end_reason %q, want replaced", got)
	}
	e.lines(t, concat(hold(noon, budi, dt102, false), attach(noon, dt101, budi, "Budi", r.SessionID, false))...)
}

// "sesi lain di unit ini dan sesi operator di unit lain: hanya unit lain yang ditahan".
func TestLoginThisUnitAndElsewhereOnlyOtherHeld(t *testing.T) {
	e := newEnv(t, noon)
	here := e.session(t, dt101, dedi, "tablet")
	there := e.session(t, dt102, budi, "tablet")
	r := e.login(t, dt101, budi)
	if e.endReason(t, here) != "replaced" || e.endReason(t, there) != "replaced" {
		t.Errorf("both old sessions must be closed replaced")
	}
	e.lines(t, concat(hold(noon, budi, dt102, false), attach(noon, dt101, budi, "Budi", r.SessionID, false))...)
}

// "sesi sim di unit lain: ditutup replaced, unit tidak ditahan, worker diberi tahu tanpa hold".
func TestLoginSimSessionOtherUnitReleasedWithoutHold(t *testing.T) {
	e := newEnv(t, noon)
	old := e.session(t, dt102, budi, "sim")
	r := e.login(t, dt101, budi)
	if got := e.endReason(t, old); got != "replaced" {
		t.Errorf("sim session end_reason %q, want replaced", got)
	}
	e.lines(t, concat(
		[]string{opsSession(noon, budi, dt102, "", 0, false), operatorChanged(noon, dt102, "", "", 0)},
		attach(noon, dt101, budi, "Budi", r.SessionID, false),
	)...)
}

// "sesi sim di unit ini: ditutup replaced, operator_changed unit ini berisi operator baru".
func TestLoginSimSessionThisUnit(t *testing.T) {
	e := newEnv(t, noon)
	old := e.session(t, dt101, dedi, "sim")
	r := e.login(t, dt101, budi)
	if got := e.endReason(t, old); got != "replaced" {
		t.Errorf("sim session end_reason %q, want replaced", got)
	}
	e.lines(t, attach(noon, dt101, budi, "Budi", r.SessionID, false)...)
}

// "unit lama sedang breakdown: status tidak diubah, tetap ditahan".
func TestLoginOldUnitInBreakdownStillHeld(t *testing.T) {
	e := newEnv(t, noon)
	e.session(t, dt102, budi, "tablet")
	e.breakdown(t, dt102)
	r := e.login(t, dt101, budi)
	e.lines(t, concat(hold(noon, budi, dt102, true), attach(noon, dt101, budi, "Budi", r.SessionID, false))...)
}

// "unit dan operator dikunci di transaksi sebelum sesi terbuka dibaca (login bersamaan antre)": two logins of two
// operators on the same unit at once. With the advisory locks the second waits for the first and closes it, so one
// session stays open; without them both would insert.
func TestConcurrentLoginSameUnit(t *testing.T) {
	e := newEnv(t, noon)
	var wg sync.WaitGroup
	ops := []string{budi, dedi, spare, cici, nina} // five so the transactions really overlap
	errs := make([]error, len(ops))
	for i, op := range ops {
		wg.Go(func() { _, errs[i] = e.svc.Login(t.Context(), e.cal, dt101, op, pin) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := e.openCount(t, dt101); n != 1 {
		t.Fatalf("%d open sessions on DT-101 after %d concurrent logins, want 1", n, len(ops))
	}
	var replaced int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM operator_session WHERE end_reason = 'replaced'`).Scan(&replaced); err != nil {
		t.Fatal(err)
	}
	if replaced != len(ops)-1 {
		t.Errorf("%d replaced sessions, want %d", replaced, len(ops)-1)
	}
}

// The same operator on two units at once: one open session remains and the other unit is held.
func TestConcurrentLoginSameOperator(t *testing.T) {
	e := newEnv(t, noon)
	var wg sync.WaitGroup
	for _, unit := range []string{dt101, dt102} {
		wg.Go(func() {
			if _, err := e.svc.Login(t.Context(), e.cal, unit, budi, pin); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM operator_session WHERE operator_id = $1 AND logout_at IS NULL`,
		budi).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d open sessions of %s, want 1", n, budi)
	}
	holds := 0
	for _, l := range e.rec.Lines() {
		if l == simTablet(dt101, false) || l == simTablet(dt102, false) {
			holds++
		}
	}
	if holds != 1 {
		t.Errorf("%d units held, want 1", holds)
	}
}

func tryLogin(e *env, t *testing.T, operatorID, p string) error {
	t.Helper()
	_, err := e.svc.Login(t.Context(), e.cal, dt101, operatorID, p)
	return err
}

// "salah 1 sampai 4: 401 dengan sisa percobaan, salah ke-5: jeda 30 detik".
func TestLoginWrongPinCountsDown(t *testing.T) {
	e := newEnv(t, noon)
	for i, want := range []string{"PIN salah, sisa 4 kali.", "PIN salah, sisa 3 kali.", "PIN salah, sisa 2 kali.", "PIN salah, sisa 1 kali."} {
		ae := appErr(t, tryLogin(e, t, budi, "0000"), apperr.CodeInvalidPin)
		if ae.Message != want || ae.GetStatus() != 401 {
			t.Errorf("try %d: %d %q, want 401 %q", i+1, ae.GetStatus(), ae.Message, want)
		}
	}
	ae := appErr(t, tryLogin(e, t, budi, "0000"), apperr.CodePinCooldown)
	if want := "PIN salah 5 kali. Tunggu 30 detik lalu coba lagi, atau hubungi pengawas."; ae.Message != want || ae.GetStatus() != 429 {
		t.Errorf("5th: %d %q", ae.GetStatus(), ae.Message)
	}
	key := realtime.KeyTabletPinFails(budi)
	if v, _ := e.rdb.Get(t.Context(), key).Result(); v != "5" {
		t.Errorf("%s = %q, want 5", key, v)
	}
	if d := e.rdb.TTL(t.Context(), key).Val(); d <= 0 || d > 30*time.Second {
		t.Errorf("TTL %v, want up to 30 s", d)
	}
}

// B-15: 10 wrong PINs in parallel get at most 5 bcrypt checks; the old code (GET, bcrypt, INCR) gave all 10 a check.
func TestLoginParallelWrongPinsLimited(t *testing.T) {
	e := newEnv(t, noon)
	var compares atomic.Int32
	inner := e.svc.comparePin
	e.svc.comparePin = func(hash, p []byte) error {
		compares.Add(1)
		time.Sleep(50 * time.Millisecond) // keep the checks overlapping, like real bcrypt cost
		return inner(hash, p)
	}
	const n = 10
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			_, errs[i] = e.svc.checkPin(t.Context(), budi, "0000")
		})
	}
	close(start)
	wg.Wait()
	var invalid, cooldown int
	for _, err := range errs {
		var ae *apperr.Error
		switch {
		case errors.As(err, &ae) && ae.Code == apperr.CodeInvalidPin:
			invalid++
		case errors.As(err, &ae) && ae.Code == apperr.CodePinCooldown:
			cooldown++
		default:
			t.Errorf("unexpected %v", err)
		}
	}
	if c := compares.Load(); c > PinMaxFails {
		t.Errorf("bcrypt checks %d, want at most %d", c, PinMaxFails)
	}
	if invalid != PinMaxFails-1 || cooldown != n-invalid {
		t.Errorf("INVALID_PIN %d, PIN_COOLDOWN %d, want %d and %d", invalid, cooldown, PinMaxFails-1, n-PinMaxFails+1)
	}
	t.Logf("bcrypt checks %d, INVALID_PIN %d, PIN_COOLDOWN %d", compares.Load(), invalid, cooldown)
}

// "selama jeda PIN benar pun ditolak tanpa bcrypt, pesan menyebut sisa detik; operator lain tidak kena".
func TestLoginCooldownRejectsRightPin(t *testing.T) {
	e := newEnv(t, noon)
	e.rdb.Set(t.Context(), realtime.KeyTabletPinFails(budi), 5, 12*time.Second)
	ae := appErr(t, tryLogin(e, t, budi, pin), apperr.CodePinCooldown)
	if want := "PIN salah 5 kali. Tunggu 12 detik lalu coba lagi, atau hubungi pengawas."; ae.Message != want {
		t.Errorf("message %q", ae.Message)
	}
	if n := e.openCount(t, dt101); n != 0 {
		t.Errorf("a session was opened during the cooldown")
	}
	if err := tryLogin(e, t, dedi, pin); err != nil {
		t.Errorf("another operator: %v", err)
	}
}

// "PIN benar menghapus counter; jeda habis (key kedaluwarsa) bisa masuk lagi".
func TestLoginRightPinClearsCounter(t *testing.T) {
	e := newEnv(t, noon)
	key := realtime.KeyTabletPinFails(budi)
	e.rdb.Set(t.Context(), key, 3, 30*time.Second)
	if err := tryLogin(e, t, budi, pin); err != nil {
		t.Fatal(err)
	}
	if n := e.rdb.Exists(t.Context(), key).Val(); n != 0 {
		t.Errorf("%s still set", key)
	}
}

// An unknown or inactive operator is a wrong PIN and counts too (the old `!op?.isActive || !valid`).
func TestLoginUnknownOrInactiveOperator(t *testing.T) {
	e := newEnv(t, noon)
	exec(t, e.pool, `UPDATE operator SET is_active = false WHERE id = 'OPR-1009'`)
	for _, op := range []string{"OPR-9998", dedi} {
		ae := appErr(t, tryLogin(e, t, op, pin), apperr.CodeInvalidPin)
		if ae.Message != "PIN salah, sisa 4 kali." {
			t.Errorf("%s: %q", op, ae.Message)
		}
	}
}

// Redis down: the PIN counter is skipped (old readyRedis() null) and the wrong PIN answers at once with the plain
// message. The rest of the login needs Redis, as in the old code.
func TestCheckPinRedisDownSkipsCounter(t *testing.T) {
	e := newEnv(t, noon)
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = dead.Close() })
	svc := *e.svc
	svc.rdb = dead
	start := time.Now()
	_, err := svc.checkPin(t.Context(), budi, "0000")
	ae := appErr(t, err, apperr.CodeInvalidPin)
	if want := "PIN salah. Coba lagi, atau hubungi pengawas kalau lupa PIN."; ae.Message != want {
		t.Errorf("message %q, want %q", ae.Message, want)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v", d)
	}
	if op, err := svc.checkPin(t.Context(), budi, pin); err != nil || op == nil || op.ID != budi {
		t.Errorf("right PIN with Redis down: %v, %v", op, err)
	}
}

func TestLoginUnitWithoutTablet(t *testing.T) {
	e := newEnv(t, noon)
	for _, unit := range []string{"LV-01", "ZZ-999"} {
		_, err := e.svc.Login(t.Context(), e.cal, unit, budi, pin)
		ae := appErr(t, err, apperr.CodeNotFound)
		if want := fmt.Sprintf("Tablet unit %s tidak ditemukan. Muat ulang halaman lalu coba lagi.", unit); ae.Message != want {
			t.Errorf("%q", ae.Message)
		}
	}
	// the PIN is not checked first: no counter for an unknown unit
	if n := e.rdb.Exists(t.Context(), realtime.KeyTabletPinFails(budi)).Val(); n != 0 {
		t.Errorf("counter written")
	}
}

func sessionShift(t *testing.T, e *env, id int64) string {
	t.Helper()
	var date, code string
	if err := e.pool.QueryRow(t.Context(), `SELECT shift_date::text, shift_code FROM operator_session WHERE id = $1`, id).Scan(&date, &code); err != nil {
		t.Fatal(err)
	}
	return date + " " + code
}

// "login: shift sesi mengikuti crew operator".
func TestLoginShiftFollowsCrew(t *testing.T) {
	for _, c := range []struct {
		name, clock, operator, want string
	}{
		{"17.50 crew B: night shift", early, nina, "2026-11-07 NS"},
		{"17.50 crew A: still the day shift", early, budi, "2026-11-07 DS"},
		{"12.00 any crew: the current shift", noon, nina, "2026-11-07 DS"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.clock)
			r := e.login(t, dt101, c.operator)
			if got := sessionShift(t, e, r.SessionID); got != c.want {
				t.Errorf("session shift %s, want %s", got, c.want)
			}
		})
	}
}

func ids[T any](rows []T, id func(T) string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = id(r)
	}
	return out
}

// "rosterFor": outside the early login window only the crew of the current shift, at 17.50 both crews. The roster
// comes first, then spares; "others" is the crew on other active units (port of tablet-roster.test.ts too).
func TestRosterFor(t *testing.T) {
	e := newEnv(t, noon)
	r, err := e.svc.RosterFor(t.Context(), e.cal, dt101)
	if err != nil {
		t.Fatal(err)
	}
	if r.ShiftName != "Shift Siang" || r.Crew != "A" {
		t.Errorf("shift %q crew %q", r.ShiftName, r.Crew)
	}
	if got := ids(r.Operators, func(o RosterRow) string { return o.ID }); !slices.Equal(got, []string{budi, spare}) {
		t.Errorf("operators %v, want roster then spare", got)
	}
	if got := ids(r.Others, func(o ElsewhereRow) string { return o.ID + "@" + o.UnitID }); !slices.Equal(got, []string{"OPR-1007@DT-105", "OPR-1009@DT-102"}) {
		t.Errorf("others %v (by name: Cici, Dedi)", got)
	}

	e2 := newEnv(t, early)
	r, err = e2.svc.RosterFor(t.Context(), e2.cal, dt101)
	if err != nil {
		t.Fatal(err)
	}
	if r.Crew != "A" {
		t.Errorf("crew %q at 17.50, want A (the current shift)", r.Crew)
	}
	if got := ids(r.Operators, func(o RosterRow) string { return o.ID }); !slices.Equal(got, []string{budi, nina, spare}) {
		t.Errorf("operators at 17.50 %v, want both crews (roster by name, then spare)", got)
	}
}

// tablet-roster.test.ts: an inactive unit's roster and inactive operators are not "others".
func TestCrewOperatorsElsewhereSkipsInactive(t *testing.T) {
	e := newEnv(t, noon)
	exec(t, e.pool, `UPDATE unit SET is_active = false WHERE id = 'DT-105'`, `UPDATE operator SET is_active = false WHERE id = 'OPR-1009'`)
	r, err := e.svc.RosterFor(t.Context(), e.cal, dt101)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Others) != 0 {
		t.Errorf("others %+v, want none", r.Others)
	}
}

// "rosterPhoto": a listed operator (also one from "others") is allowed; one off the list is 404 before the photo
// is read (no photo exists at all here, so a read would also be 404, but with the other message).
func TestRosterPhoto(t *testing.T) {
	e := newEnv(t, noon)
	exec(t, e.pool, `UPDATE operator SET photo = '\x89504e47', photo_mime = 'image/png', photo_updated_at = '2026-12-01T00:00:00Z' WHERE id = 'OPR-1007'`)
	p, err := e.svc.RosterPhoto(t.Context(), e.cal, dt101, cici)
	if err != nil || p.Mime != "image/png" {
		t.Fatalf("listed: %v %v", p, err)
	}
	_, err = e.svc.RosterPhoto(t.Context(), e.cal, dt101, nina) // crew B at noon: not listed
	if ae := appErr(t, err, apperr.CodeNotFound); ae.Message != "Foto operator OPR-1002 tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("%q", ae.Message)
	}
	_, err = e.svc.RosterPhoto(t.Context(), e.cal, "LV-01", cici)
	_ = appErr(t, err, apperr.CodeNotFound)
}
