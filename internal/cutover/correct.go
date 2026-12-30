package cutover

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/rollup"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/shiftclose"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// Trip statuses and the reason of a voided trip.
const (
	tripSuspect = "suspect"
	tripManual  = "manual"
	tripVoided  = "voided"
)

// sameLiters: a smaller difference is no change.
const sameLiters = 0.05

// applied is what one correction did: the audit row and what has to be counted again.
type applied struct {
	action, unitID string
	from, to       any
	trips, states  bool
	loaders        []*string // loaders of the trip before and after the correction
}

func apply(ctx context.Context, tx pgx.Tx, c correction, s shift.Info, now time.Time) (applied, error) {
	switch c.Type {
	case typeCycleEdit:
		return cycleEdit(ctx, tx, c)
	case typeCycleAdd:
		return cycleAdd(ctx, tx, c, s, now)
	case typeCycleVoid, typeCycleAccept:
		return cycleStatus(ctx, tx, c)
	case typeFuel:
		return fuel(ctx, tx, c, s)
	case typeSessionHM:
		return sessionHM(ctx, tx, c)
	default: // the schema has no other type
		return status(ctx, tx, c, s)
	}
}

func eq[T comparable](a, b *T) bool { return a == b || a != nil && b != nil && *a == *b }

func numPtr(f *float64) *jsjson.Num { return (*jsjson.Num)(f) }

// instant is new Date(text) of a text readInstant accepted.
func instant(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return ms(t)
}

func nothingChanged(ctx context.Context) error {
	return apperr.BadRequest(i18n.Tr(ctx, "Tidak ada yang diubah."))
}

func findTrip(ctx context.Context, tx pgx.Tx, k shiftclose.Key, id int64) (*tripRow, error) {
	t, err := tripForUpdate(ctx, tx, k, id)
	if err == nil && t == nil {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Ritase"))
	}
	return t, err
}

// auditTrip is the from and to of a trip correction.
type auditTrip struct {
	OperatorID     *string    `json:"operatorId"`
	MaterialCode   string     `json:"materialCode"`
	Payload        jsjson.Num `json:"payload"`
	LoadGeofenceID *string    `json:"loadGeofenceId"`
	DumpGeofenceID *string    `json:"dumpGeofenceId"`
}

func (t tripValues) audit() auditTrip {
	return auditTrip{t.OperatorID, t.MaterialCode, jsjson.Num(t.Payload), t.LoadGeofenceID, t.DumpGeofenceID}
}

func (t tripValues) equal(o tripValues) bool {
	return eq(t.OperatorID, o.OperatorID) && t.MaterialCode == o.MaterialCode && t.Payload == o.Payload &&
		eq(t.LoadGeofenceID, o.LoadGeofenceID) && eq(t.DumpGeofenceID, o.DumpGeofenceID)
}

func cycleEdit(ctx context.Context, tx pgx.Tx, c correction) (applied, error) {
	t, err := findTrip(ctx, tx, c.Key, c.ID)
	if err != nil {
		return applied{}, err
	}
	if t.Status == tripSuspect {
		return applied{}, apperr.Conflict(i18n.Tr(ctx, "Ritase ini belum dihitung. Tekan Hitung dulu, baru datanya diubah."))
	}
	from := tripValues{
		OperatorID: t.OperatorID, MaterialCode: t.MaterialCode, Payload: t.Payload,
		LoadGeofenceID: t.LoadGeofenceID, DumpGeofenceID: t.DumpGeofenceID,
	}
	if from.equal(c.Trip) {
		return applied{}, nothingChanged(ctx)
	}
	before, err := tripLoader(ctx, tx, c.ID)
	if err != nil {
		return applied{}, err
	}
	if err := updateTrip(ctx, tx, c.ID, c.Trip); err != nil {
		return applied{}, err
	}
	after, err := tripLoader(ctx, tx, c.ID)
	return applied{
		action: "cutover_cycle_edit", unitID: t.UnitID, from: from.audit(), to: c.Trip.audit(),
		trips: true, loaders: []*string{before, after},
	}, err
}

func cycleAdd(ctx context.Context, tx pgx.Tx, c correction, s shift.Info, now time.Time) (applied, error) {
	cls, err := unitClass(ctx, tx, c.UnitID)
	if err != nil {
		return applied{}, err
	}
	if !mining.IsHauler(cls) {
		return applied{}, apperr.BadRequest(i18n.Tr(ctx, "Ritase hanya untuk unit pengangkut."))
	}
	at := instant(c.DumpEndAt)
	if at.Before(s.Start) || !at.Before(s.End) || at.After(now) {
		return applied{}, apperr.BadRequest(i18n.Tr(ctx, "Jam buang harus di dalam shift ini dan sudah lewat."))
	}
	near, err := shiftclose.TripNear(ctx, tx, c.UnitID, at, false)
	if err != nil {
		return applied{}, err
	}
	if near {
		return applied{}, apperr.Conflict(i18n.Tr(ctx, "Unit ini sudah punya ritase di sekitar jam itu. Periksa daftarnya dulu."))
	}
	id, err := insertTrip(ctx, tx, c, at)
	if err != nil {
		return applied{}, err
	}
	loader, err := tripLoader(ctx, tx, id)
	return applied{
		action: "cutover_cycle_add", unitID: c.UnitID,
		to: struct {
			ID        int64  `json:"id"`
			DumpEndAt string `json:"dumpEndAt"`
			auditTrip
		}{id, c.DumpEndAt, c.Trip.audit()},
		trips: true, loaders: []*string{loader},
	}, err
}

// cycleStatus voids a trip that counts, or counts a suspect or voided one.
func cycleStatus(ctx context.Context, tx pgx.Tx, c correction) (applied, error) {
	t, err := findTrip(ctx, tx, c.Key, c.ID)
	if err != nil {
		return applied{}, err
	}
	accept := c.Type == typeCycleAccept
	if (t.Status == tripSuspect) != accept {
		return applied{}, apperr.Conflict(i18n.Tr(ctx, "Ritase ini baru saja diubah orang lain. Muat ulang daftarnya."))
	}
	voided := tripVoided
	to, reason := tripSuspect, &voided
	if accept {
		to, reason = tripManual, nil
	}
	if err := setTripStatus(ctx, tx, c.ID, to, reason); err != nil {
		return applied{}, err
	}
	type row struct {
		ID        int64       `json:"id"`
		DumpEndAt jsjson.Time `json:"dumpEndAt"`
		Status    string      `json:"status"`
	}
	loader, err := tripLoader(ctx, tx, c.ID)
	return applied{
		action: "cutover_" + c.Type, unitID: t.UnitID,
		from: struct {
			row
			SuspectReason *string `json:"suspectReason"`
		}{row{c.ID, jsjson.Time(t.DumpEndAt), t.Status}, t.SuspectReason},
		to:    row{c.ID, jsjson.Time(t.DumpEndAt), to},
		trips: true, loaders: []*string{loader},
	}, err
}

func fuel(ctx context.Context, tx pgx.Tx, c correction, s shift.Info) (applied, error) {
	cls, err := unitClass(ctx, tx, c.UnitID)
	if err != nil {
		return applied{}, err
	}
	if cls == "" {
		return applied{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Unit {0}", c.UnitID))
	}
	from, err := fuelTotal(ctx, tx, c.UnitID, s)
	if err != nil {
		return applied{}, err
	}
	if math.Abs(from-c.Liters) < sameLiters {
		return applied{}, nothingChanged(ctx)
	}
	type liters struct {
		Liters jsjson.Num `json:"liters"`
	}
	return applied{
		action: "cutover_fuel", unitID: c.UnitID, from: liters{jsjson.Num(from)}, to: liters{jsjson.Num(c.Liters)},
	}, scaleFuel(ctx, tx, c.UnitID, s, from, c.Liters)
}

func sessionHM(ctx context.Context, tx pgx.Tx, c correction) (applied, error) {
	s, err := sessionForUpdate(ctx, tx, c.Key, c.ID)
	if err != nil {
		return applied{}, err
	}
	switch {
	case s == nil:
		return applied{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Sesi operator"))
	case c.HmLogout != nil && s.LogoutAt == nil:
		return applied{}, apperr.Conflict(i18n.Tr(ctx, "Sesi ini masih berjalan. HM akhir diisi setelah operator selesai shift."))
	case c.HmLogin != nil && c.HmLogout != nil && *c.HmLogout < *c.HmLogin:
		return applied{}, apperr.BadRequest(i18n.Tr(ctx, "HM akhir tidak boleh lebih kecil dari HM awal."))
	case eq(s.HmLogin, c.HmLogin) && eq(s.HmLogout, c.HmLogout):
		return applied{}, nothingChanged(ctx)
	}
	type hm struct {
		HmLogin  *jsjson.Num `json:"hmLogin"`
		HmLogout *jsjson.Num `json:"hmLogout"`
	}
	return applied{
		action: "cutover_session_hm", unitID: s.UnitID,
		from: hm{numPtr(s.HmLogin), numPtr(s.HmLogout)}, to: hm{numPtr(c.HmLogin), numPtr(c.HmLogout)},
	}, updateSessionHM(ctx, tx, c.ID, c.HmLogin, c.HmLogout)
}

// auditState is one status interval in the audit row.
type auditState struct {
	Status     string  `json:"status"`
	ReasonCode *string `json:"reasonCode"`
	From       string  `json:"from"`
	To         string  `json:"to"`
}

// status replaces the status of a unit in [from, to).
func status(ctx context.Context, tx pgx.Tx, c correction, s shift.Info) (applied, error) {
	from, to := instant(c.From), instant(c.To)
	if !from.Before(to) || from.Before(s.Start) || to.After(s.End) {
		return applied{}, apperr.BadRequest(i18n.Tr(ctx, "Jam mulai harus sebelum jam selesai, dan keduanya di dalam shift ini."))
	}
	if err := checkReason(ctx, tx, c); err != nil {
		return applied{}, err
	}
	rows, err := statesInRange(ctx, tx, c.UnitID, from, to)
	if err != nil {
		return applied{}, err
	}
	if len(rows) == 0 {
		return applied{}, apperr.Conflict(i18n.Tr(ctx, "Unit ini tidak punya catatan status di jam itu."))
	}
	old := make([]auditState, len(rows))
	for i, r := range rows {
		if r.EndedAt == nil {
			return applied{}, apperr.Conflict(i18n.Tr(ctx, "Rentang ini menyentuh status yang sedang berjalan. Ubah status sekarang dari Site Monitor."))
		}
		old[i] = auditState{r.Status, r.ReasonCode, jsjson.ISO(r.StartedAt), jsjson.ISO(*r.EndedAt)}
	}
	if err := replaceStates(ctx, tx, c, rows, from, to); err != nil {
		return applied{}, err
	}
	return applied{
		action: "cutover_status", unitID: c.UnitID, from: old, to: auditState{c.Status, c.ReasonCode, c.From, c.To}, states: true,
	}, rollup.RebuildStateDay(ctx, tx, sitestate.From(ctx).Calendar, c.UnitID, c.Date)
}

// checkReason: standby and delay need an active delay code of their own category, the others none.
func checkReason(ctx context.Context, tx pgx.Tx, c correction) error {
	needsCode := c.Status == string(mining.StatusStandby) || c.Status == string(mining.StatusDelay)
	if needsCode != (c.ReasonCode != nil) {
		return apperr.BadRequest(i18n.Tr(ctx, "Pilih alasan standby atau delay dulu."))
	}
	if c.ReasonCode == nil {
		return nil
	}
	category, err := delayCategory(ctx, tx, *c.ReasonCode)
	if err == nil && category != c.Status {
		return apperr.BadRequest(i18n.Tr(ctx, "Alasan tidak cocok dengan status yang dipilih."))
	}
	return err
}

// replaceStates puts the new status in [from, to), one row per operator turn, so the hours stay with who drove.
func replaceStates(ctx context.Context, tx pgx.Tx, c correction, rows []stateRow, from, to time.Time) error {
	if err := clearStates(ctx, tx, rows, from, to); err != nil {
		return err
	}
	for i := 0; i < len(rows); {
		next := i + 1
		for next < len(rows) && eq(rows[next].OperatorID, rows[i].OperatorID) {
			next++
		}
		start, end := rows[i].StartedAt, to
		if i == 0 {
			start = from
		}
		if next < len(rows) {
			end = rows[next].StartedAt
		}
		if err := insertState(ctx, tx, c, rows[i].OperatorID, start, end); err != nil {
			return err
		}
		i = next
	}
	return nil
}
