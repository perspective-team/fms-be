package unitcontrol

import (
	"context"
	"regexp"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// unit-control.schema.ts, read field by field: the unit code first, then the body; the first issue is the answer.

const (
	keyStatus     = "status"
	keyReasonCode = "reasonCode"
	keyReason     = "reason"

	reasonMax     = 200
	operatorIDMax = 20
	hmMax         = 999_999.9
)

var (
	reasonCodeRe = regexp.MustCompile(`^[A-Z][0-9]{2}$`)
	badStatus    = zodx.Issue{
		ID: "Input tidak valid",
		EN: "Invalid discriminator value. Expected 'operating' | 'standby' | 'delay'",
	}
)

// statusSet is the old SetStatusInput; ReasonCode is nil for operating.
type statusSet struct {
	Status     mining.UnitStatus
	ReasonCode *string
	Note       *string
}

// read checks the unit code of the path, then opens the body.
func read(ctx context.Context, id string, raw []byte) (*zodx.Reader, []error) {
	if !dispatch.UnitIDRe.MatchString(id) {
		return nil, zodx.Custom(ctx, "Kode unit tidak valid").At(ctx, zodx.Body, "")
	}
	return zodx.ReadBody(ctx, raw), nil
}

func readStatus(r *zodx.Reader) statusSet {
	var s statusSet
	for _, st := range []mining.UnitStatus{mining.StatusOperating, mining.StatusStandby, mining.StatusDelay} {
		if r.Is(keyStatus, string(st)) {
			s.Status = st
		}
	}
	if s.Status == "" { // zod looks at the discriminator before any field
		r.Fail(badStatus, keyStatus)
	}
	if s.Status != mining.StatusOperating {
		code := r.Text(keyReasonCode)
		if !reasonCodeRe.MatchString(code) {
			r.Custom("Pilih alasannya dulu", keyReasonCode)
		}
		s.ReasonCode = &code
	}
	s.Note = r.Note("note", reasonMax)
	return s
}

func readOperator(r *zodx.Reader) (id string, reason *string) {
	id = r.Text("operatorId")
	r.Length("operatorId", id, 1, operatorIDMax)
	return id, r.Note(keyReason, reasonMax)
}

func readHM(r *zodx.Reader) (hm float64, reason *string) {
	return r.Between("hm", 0, hmMax), r.Note(keyReason, reasonMax)
}

// Resolve is idSchema of the path, then setStatusSchema.
func (in *UnitStatusInput) Resolve(ctx huma.Context) []error {
	r, errs := read(ctx.Context(), in.ID, in.RawBody)
	if errs != nil {
		return errs
	}
	in.set = readStatus(r)
	return r.Errs
}

// Resolve is idSchema of the path, then setOperatorSchema.
func (in *OperatorInput) Resolve(ctx huma.Context) []error {
	r, errs := read(ctx.Context(), in.ID, in.RawBody)
	if errs != nil {
		return errs
	}
	in.operatorID, in.reason = readOperator(r)
	return r.Errs
}

// Resolve is idSchema of the path, then setHmSchema.
func (in *HMInput) Resolve(ctx huma.Context) []error {
	r, errs := read(ctx.Context(), in.ID, in.RawBody)
	if errs != nil {
		return errs
	}
	in.hm, in.reason = readHM(r)
	return r.Errs
}
