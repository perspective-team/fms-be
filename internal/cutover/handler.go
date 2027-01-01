package cutover

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/shiftclose"
)

// Handler is the old cutover.controller.ts.
type Handler struct{ svc *Service }

// NewHandler builds the handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (in ShiftInput) key() shiftclose.Key {
	return shiftclose.Key{Date: in.ShiftDate, Code: in.ShiftCode}
}

// Shifts is GET /api/cutover/shifts.
func (h *Handler) Shifts(ctx context.Context, _ *struct{}) (*CutoverShiftsOutput, error) {
	shifts, err := h.svc.Shifts(ctx)
	if err != nil {
		return nil, err
	}
	out := &CutoverShiftsOutput{}
	out.Body.Data = CutoverShiftsDTO{Shifts: shifts, CanReopen: canReopen(auth.UserFrom(ctx).Role)}
	return out, nil
}

// Overview is GET /api/cutover.
func (h *Handler) Overview(ctx context.Context, in *ShiftInput) (*CutoverOutput, error) {
	d, err := h.svc.Overview(ctx, in.key())
	if err != nil {
		return nil, err
	}
	out := &CutoverOutput{}
	out.Body.Data = d
	return out, nil
}

// States is GET /api/cutover/states.
func (h *Handler) States(ctx context.Context, in *UnitShiftInput) (*CutoverStatesOutput, error) {
	d, err := h.svc.States(ctx, in.key(), in.UnitID)
	if err != nil {
		return nil, err
	}
	out := &CutoverStatesOutput{}
	out.Body.Data = d
	return out, nil
}

// Trips is GET /api/cutover/trips.
func (h *Handler) Trips(ctx context.Context, in *UnitShiftInput) (*CutoverTripsOutput, error) {
	d, err := h.svc.Trips(ctx, in.key(), in.UnitID)
	if err != nil {
		return nil, err
	}
	out := &CutoverTripsOutput{}
	out.Body.Data = d
	return out, nil
}

// Correct is POST /api/cutover/corrections.
func (h *Handler) Correct(ctx context.Context, in *CorrectionInput) (*CutoverCorrectedOutput, error) {
	d, err := h.svc.Correct(ctx, in.correction, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &CutoverCorrectedOutput{}
	out.Body.Data = d
	return out, nil
}

// Close is POST /api/cutover/close.
func (h *Handler) Close(ctx context.Context, in *CloseInput) (*CutoverClosedOutput, error) {
	d, err := h.svc.Close(ctx, in.key, auth.UserFrom(ctx).UserID)
	return closedOutput(d, err)
}

// Reopen is POST /api/cutover/reopen.
func (h *Handler) Reopen(ctx context.Context, in *ReopenInput) (*CutoverClosedOutput, error) {
	u := auth.UserFrom(ctx)
	d, err := h.svc.Reopen(ctx, in.key, in.reason, u.UserID, u.Role)
	return closedOutput(d, err)
}

func closedOutput(d CutoverClosedDTO, err error) (*CutoverClosedOutput, error) {
	if err != nil {
		return nil, err
	}
	out := &CutoverClosedOutput{}
	out.Body.Data = d
	return out, nil
}
