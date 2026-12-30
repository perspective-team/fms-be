package corrective

import (
	"context"
	"errors"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// Ports of corrective-actions.service.test.ts and corrective-actions.repository.test.ts (M:corrective-actions). The old
// service test mocked the report repository and an in-memory table; here the table is the real one and only the report
// repository (the problem hours and names) is a fake, which records its calls.

// 08.00 WITA; the shift DS starts 06.00 WITA (22.00 UTC the day before).
var testNow = time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)

const (
	testUser = "manager1"
	problem  = "dc:D01"
)

type problemCall struct {
	Key      string
	From, To time.Time
}

// fakeProblems answers 3 hours for any problem and knows the name of `dc:D01` only (like the old mock).
type fakeProblems struct {
	hours float64
	calls []problemCall
}

func (f *fakeProblems) ProblemHours(_ context.Context, key string, from, to time.Time) (float64, error) {
	f.calls = append(f.calls, problemCall{key, from, to})
	return f.hours, nil
}

func (f *fakeProblems) ProblemName(_ context.Context, key string) (string, bool, error) {
	if key == problem {
		return "Antri muat", true, nil
	}
	return "", false, nil
}

type svcEnv struct {
	pool *pgxpool.Pool
	svc  *Service
	fake *fakeProblems
	ctx  context.Context
}

// newSvcEnv is a migrated database with one app user, a service on the fake problems, and a request context with the
// initial shift schedule in Asia/Makassar.
func newSvcEnv(t *testing.T) *svcEnv {
	t.Helper()
	pool := migratetest.Migrated(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('`+testUser+`', 'Manager', 'manager', 'x')`); err != nil {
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
	fake := &fakeProblems{hours: 3}
	ctx := sitestate.WithState(t.Context(), sitestate.State{Calendar: cal, Profile: sitestate.DefaultProfile})
	return &svcEnv{pool: pool, svc: NewService(pool, fake), fake: fake, ctx: ctx}
}

func (e *svcEnv) create(t *testing.T) CorrectiveActionDTO {
	t.Helper()
	a, err := e.svc.Create(e.ctx, CreateInput{
		Period: report.PeriodQuery{Period: report.PresetShift}, ProblemKey: problem, Title: "Tambah loader cadangan", PIC: "Budi", DueDate: "2026-11-20",
	}, testUser, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func wantStatus(t *testing.T, err error, status int) {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.GetStatus() != status {
		t.Errorf("error = %v, want status %d", err, status)
	}
}

func ptr[T any](v T) *T { return &v }

// baseline = the problem hours of the period that was looked at when the action was made.
func TestBaselineIsThePeriodViewed(t *testing.T) {
	e := newSvcEnv(t)
	a := e.create(t)
	if len(e.fake.calls) != 1 {
		t.Fatalf("calls = %v", e.fake.calls)
	}
	c := e.fake.calls[0]
	if c.Key != problem || !c.To.Equal(testNow) {
		t.Errorf("call = %+v", c)
	}
	if want := time.Date(2026, 11, 13, 22, 0, 0, 0, time.UTC); !c.From.Equal(want) {
		t.Errorf("from = %v, want %v (shift start)", c.From, want)
	}
	if a.BaselineHours != 3 || math.Abs(float64(a.BaselineWindowH)-float64(testNow.Sub(c.From))/float64(time.Hour)) > 1e-9 {
		t.Errorf("baseline = %v in %v h", a.BaselineHours, a.BaselineWindowH)
	}
	if a.ProblemLabel != "Antri muat" || a.Status != "open" || a.Improvement.AfterPerDay != nil { // the window after is not 1 h yet
		t.Errorf("action = %+v", a)
	}
}

// A problem the pareto does not have (ISHOMA and the other not-a-problem codes included) is a 400.
func TestUnknownProblemRefused(t *testing.T) {
	e := newSvcEnv(t)
	_, err := e.svc.Create(e.ctx, CreateInput{
		Period: report.PeriodQuery{Period: report.PresetShift}, ProblemKey: "dc:S03", Title: "Judul", PIC: "Budi", DueDate: "2026-11-20",
	}, testUser, testNow)
	wantStatus(t, err, http.StatusBadRequest)
	if len(e.fake.calls) != 0 {
		t.Errorf("hours asked for an unknown problem: %v", e.fake.calls)
	}
}

// Done fills done_at once, reopening clears it; a title edit after done keeps the done time.
func TestDoneAtOnce(t *testing.T) {
	e := newSvcEnv(t)
	a := e.create(t)
	later := testNow.Add(48 * time.Hour)
	done, err := e.svc.Update(e.ctx, a.ID, Patch{Status: ptr("done")}, later)
	if err != nil {
		t.Fatal(err)
	}
	if done.DoneAt == nil || !time.Time(*done.DoneAt).Equal(later) {
		t.Errorf("doneAt = %v, want %v", done.DoneAt, later)
	}
	again, err := e.svc.Update(e.ctx, a.ID, Patch{Title: ptr("Judul baru")}, later.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if again.DoneAt == nil || !time.Time(*again.DoneAt).Equal(later) || again.Title != "Judul baru" {
		t.Errorf("after a title edit = %+v", again)
	}
	reopened, err := e.svc.Update(e.ctx, a.ID, Patch{Status: ptr("in_progress")}, later)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.DoneAt != nil {
		t.Errorf("reopened doneAt = %v, want nil", reopened.DoneAt)
	}
}

// The improvement: the window after runs from the creation to the done time, per 24 hours against the baseline.
func TestImprovementWindowCreatedToDone(t *testing.T) {
	e := newSvcEnv(t)
	a := e.create(t)
	later := testNow.Add(24 * time.Hour)
	e.fake.calls = nil
	done, err := e.svc.Update(e.ctx, a.ID, Patch{Status: ptr("done")}, later)
	if err != nil {
		t.Fatal(err)
	}
	if done.AfterWindowH != 24 || done.AfterHours != 3 {
		t.Errorf("after = %v h in %v h", done.AfterHours, done.AfterWindowH)
	}
	if len(e.fake.calls) != 1 || e.fake.calls[0] != (problemCall{problem, testNow, later}) {
		t.Errorf("calls = %v", e.fake.calls)
	}
	if done.Improvement.AfterPerDay == nil || *done.Improvement.AfterPerDay != 3 {
		t.Errorf("improvement = %+v", done.Improvement)
	}
}

// An id that does not exist is a 404, on update.
func TestUpdateUnknownIs404(t *testing.T) {
	e := newSvcEnv(t)
	_, err := e.svc.Update(e.ctx, 99, Patch{Status: ptr("done")}, testNow)
	wantStatus(t, err, http.StatusNotFound)
}

// The old repository test: only the sent columns change (two people editing different fields keep both), done_at is written
// once, an empty description clears it, an unknown id is false.
func TestUpdateWritesOnlySentColumns(t *testing.T) { //nolint:cyclop // the old repository test, one scenario
	e := newSvcEnv(t)
	t0, t1, t2 := testNow, testNow.Add(time.Hour), testNow.Add(2*time.Hour)
	repo := repository{e.pool}
	id, err := repo.insert(e.ctx, newAction{
		ProblemKey: problem, ProblemLabel: "Tes", Title: "Judul awal", Description: ptr("Deskripsi"), Pic: "Budi", DueDate: "2026-11-20",
		BaselineHours: 1, BaselineWindowH: 24, CreatedBy: testUser, At: t0,
	})
	if err != nil {
		t.Fatal(err)
	}
	// A changes the PIC, B marks it done: both stay
	for _, step := range []struct {
		p  Patch
		at time.Time
	}{
		{Patch{Pic: ptr("Sari")}, t1},
		{Patch{Status: ptr("done")}, t1},
		{Patch{Title: ptr("Judul baru"), Description: ptr(""), SetDescription: true}, t2},
	} {
		if ok, err := repo.update(e.ctx, id, step.p, step.at); err != nil || !ok {
			t.Fatalf("update %+v = %v, %v", step.p, ok, err)
		}
	}
	r, err := repo.find(e.ctx, id)
	if err != nil || r == nil {
		t.Fatalf("find = %v, %v", r, err)
	}
	if r.Pic != "Sari" || r.Status != "done" || r.Title != "Judul baru" || r.Description != nil {
		t.Errorf("row = %+v", r)
	}
	if r.DoneAt == nil || !r.DoneAt.Equal(t1) {
		t.Errorf("done_at = %v, want %v (the first time)", r.DoneAt, t1)
	}
	if r.DueDate != "2026-11-20" || r.CreatedByName == nil || *r.CreatedByName != "Manager" {
		t.Errorf("untouched columns changed: %+v", r)
	}
	if _, err := repo.update(e.ctx, id, Patch{Status: ptr("in_progress")}, t2); err != nil {
		t.Fatal(err)
	}
	if r, _ = repo.find(e.ctx, id); r.DoneAt != nil {
		t.Errorf("done_at = %v after reopening, want nil", r.DoneAt)
	}
	// the due date is a date column: a new one replaces it, nothing else moves
	if _, err := repo.update(e.ctx, id, Patch{DueDate: ptr("2026-12-01")}, t2); err != nil {
		t.Fatal(err)
	}
	if r, _ = repo.find(e.ctx, id); r.DueDate != "2026-12-01" || r.Pic != "Sari" {
		t.Errorf("due date update = %+v", r)
	}
	if ok, err := repo.update(e.ctx, 999_999_999, Patch{Pic: ptr("X")}, t2); err != nil || ok {
		t.Errorf("update of a missing id = %v, %v, want false", ok, err)
	}
}

// The list: open actions first by nearest due date, then the finished ones, the latest done first.
func TestListOrder(t *testing.T) {
	e := newSvcEnv(t)
	repo := repository{e.pool}
	make1 := func(title, due string) int64 {
		id, err := repo.insert(e.ctx, newAction{
			ProblemKey: problem, ProblemLabel: "Tes", Title: title, Pic: "Budi", DueDate: due, BaselineHours: 1, BaselineWindowH: 24,
			CreatedBy: testUser, At: testNow,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	late, soon, doneOld, doneNew := make1("late", "2026-12-30"), make1("soon", "2026-11-20"), make1("done old", "2026-11-01"), make1("done new", "2026-11-02")
	for id, at := range map[int64]time.Time{doneOld: testNow.Add(time.Hour), doneNew: testNow.Add(2 * time.Hour)} {
		if _, err := repo.update(e.ctx, id, Patch{Status: ptr("done")}, at); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.svc.List(e.ctx, testNow.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, a := range got {
		ids = append(ids, a.ID)
	}
	want := []int64{soon, late, doneNew, doneOld}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids = %v, want %v", ids, want)
		}
	}
	empty := newSvcEnv(t)
	if none, err := empty.svc.List(empty.ctx, testNow); err != nil || none == nil || len(none) != 0 {
		t.Errorf("empty list = %v, %v, want []", none, err)
	}
}
