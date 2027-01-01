package cutover

import (
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/shiftclose"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// cutover.schema.ts field by field, in schema order: the first issue is the answer. testdata/zod.json holds what the old
// schemas say.

// Correction types.
const (
	typeCycleEdit   = "cycle_edit"
	typeCycleAdd    = "cycle_add"
	typeCycleVoid   = "cycle_void"
	typeCycleAccept = "cycle_accept"
	typeFuel        = "fuel"
	typeSessionHM   = "session_hm"
	typeStatus      = "status"
)

const (
	keyUnitID  = "unitId"
	keyPayload = "payload"

	reasonMax  = 200
	payloadMax = 1000
	litersMax  = 50_000
	hmMax      = 999_999.9
)

var (
	shiftCodes = []string{string(shift.DS), string(shift.NS)}
	statuses   = []string{
		string(mining.StatusOperating), string(mining.StatusDelay), string(mining.StatusStandby), string(mining.StatusBreakdown),
	}
	badType = zodx.Issue{
		ID: "Input tidak valid",
		EN: "Invalid discriminator value. Expected 'cycle_edit' | 'cycle_add' | 'cycle_void' | 'cycle_accept' | 'fuel' | 'session_hm' | 'status'",
	}
)

// tripValues are the fields of a trip that can be corrected.
type tripValues struct {
	OperatorID, LoadGeofenceID, DumpGeofenceID *string
	MaterialCode                               string
	Payload                                    float64
}

// correction is the old Correction union: Type says which fields are set.
type correction struct {
	shiftclose.Key
	Reason *string
	Type   string

	ID     int64
	UnitID string
	Trip   tripValues
	Liters float64

	HmLogin, HmLogout *float64

	DumpEndAt, From, To string // ISO texts as sent: the audit row keeps them
	Status              string
	ReasonCode          *string
}

func readShift(r *zodx.Reader) shiftclose.Key {
	k := shiftclose.Key{Date: r.Text("shiftDate")}
	if _, err := time.Parse(time.DateOnly, k.Date); err != nil {
		r.Fail(zodx.ISODate, "shiftDate")
	}
	k.Code = r.Enum("shiftCode", shiftCodes)
	return k
}

func readUnitID(r *zodx.Reader) string {
	id := r.Text(keyUnitID)
	if !dispatch.UnitIDRe.MatchString(id) {
		r.Custom("Kode unit tidak valid", keyUnitID)
	}
	return id
}

func readInstant(r *zodx.Reader, key string) string {
	s := r.Text(key)
	if !report.IsDateTime(s) {
		r.Fail(zodx.ISODateTime, key)
	}
	return s
}

func readTrip(r *zodx.Reader) tripValues {
	t := tripValues{OperatorID: r.FilledOrNull("operatorId"), MaterialCode: r.Filled("materialCode")}
	t.Payload = r.Number(keyPayload)
	if t.Payload <= 0 {
		r.Custom("Isi payload lebih dari 0", keyPayload)
	}
	r.Between(keyPayload, 0, payloadMax)
	t.LoadGeofenceID, t.DumpGeofenceID = r.FilledOrNull("loadGeofenceId"), r.FilledOrNull("dumpGeofenceId")
	return t
}

// readFields reads the fields of the type.
func (c *correction) readFields(r *zodx.Reader) {
	switch c.Type {
	case typeCycleEdit:
		c.ID, c.Trip = r.ID("id"), readTrip(r)
	case typeCycleAdd:
		c.UnitID, c.DumpEndAt, c.Trip = readUnitID(r), readInstant(r, "dumpEndAt"), readTrip(r)
	case typeCycleVoid, typeCycleAccept:
		c.ID = r.ID("id")
	case typeFuel:
		c.UnitID, c.Liters = readUnitID(r), r.Between("liters", 0, litersMax)
	case typeSessionHM:
		c.ID, c.HmLogin, c.HmLogout = r.ID("id"), r.BetweenOrNull("hmLogin", 0, hmMax), r.BetweenOrNull("hmLogout", 0, hmMax)
	case typeStatus:
		c.UnitID, c.From, c.To = readUnitID(r), readInstant(r, "from"), readInstant(r, "to")
		c.Status, c.ReasonCode = r.Enum("status", statuses), r.FilledOrNull("reasonCode")
	}
}

func readCorrection(r *zodx.Reader) correction {
	var c correction
	for _, t := range []string{typeCycleEdit, typeCycleAdd, typeCycleVoid, typeCycleAccept, typeFuel, typeSessionHM, typeStatus} {
		if r.Is("type", t) {
			c.Type = t
		}
	}
	if c.Type == "" { // zod looks at the discriminator before any field
		r.Fail(badType, "type")
	}
	c.Key, c.Reason = readShift(r), r.Note("reason", reasonMax)
	c.readFields(r)
	return c
}

// Resolve is shiftSchema.
func (in *ShiftInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	r := zodx.ReadQuery(ctx.Context(), u.Query())
	k := readShift(r)
	in.ShiftDate, in.ShiftCode = k.Date, k.Code // the last value of a repeated key, Huma took the first
	return r.Errs
}

// Resolve is unitShiftSchema.
func (in *UnitShiftInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	r := zodx.ReadQuery(ctx.Context(), u.Query())
	k := readShift(r)
	in.ShiftDate, in.ShiftCode, in.UnitID = k.Date, k.Code, readUnitID(r)
	return r.Errs
}

// Resolve is shiftSchema of the body.
func (in *CloseInput) Resolve(ctx huma.Context) []error {
	r := zodx.ReadBody(ctx.Context(), in.RawBody)
	in.key = readShift(r)
	return r.Errs
}

// Resolve is reopenSchema.
func (in *ReopenInput) Resolve(ctx huma.Context) []error {
	r := zodx.ReadBody(ctx.Context(), in.RawBody)
	in.key, in.reason = readShift(r), r.Note("reason", reasonMax)
	return r.Errs
}

// Resolve is correctionSchema.
func (in *CorrectionInput) Resolve(ctx huma.Context) []error {
	r := zodx.ReadBody(ctx.Context(), in.RawBody)
	in.correction = readCorrection(r)
	return r.Errs
}
