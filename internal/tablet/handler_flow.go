package tablet

// Handlers of the tablet work flow (M:tablet/tablet.controller.ts:53-100 and A:app/api/tablet/orders/[id]/ack/route.ts).
// Every route runs behind the tablet session middleware, then parses its body, like the old controllers.

import (
	"context"
	"net/http"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// P2HDTO is the p2h result (tablet.service.ts:539 `{ ok, failed, warnings, breakdownId }`).
type P2HDTO struct {
	OK          bool     `json:"ok"`
	Failed      []string `json:"failed"`
	Warnings    []string `json:"warnings"`
	BreakdownID *int64   `json:"breakdownId"`
}

// P2HInputBody is POST /api/tablet/p2h.
type P2HInputBody struct{ Body P2HBody }

// P2HOutput is `ok(p2h(...))`.
type P2HOutput struct {
	Body struct {
		Data P2HDTO `json:"data"`
	}
}

// P2H is POST /api/tablet/p2h.
func (h *Handler) P2H(ctx context.Context, in *P2HInputBody) (*P2HOutput, error) {
	b := in.Body
	r, err := h.svc.P2H(ctx, auth.TabletFrom(ctx), P2HInput{Items: b.Items, Reasons: b.Reasons, HM: b.HM, Note: b.Note})
	if err != nil {
		return nil, err
	}
	out := &P2HOutput{}
	out.Body.Data = P2HDTO(r)
	return out, nil
}

// FitCheckDTO is `{ fit, risks }` (tablet.service.ts:590).
type FitCheckDTO struct {
	Fit   bool     `json:"fit"`
	Risks []string `json:"risks"`
}

// FitCheckInput is POST /api/tablet/fit-check.
type FitCheckInput struct{ Body FitCheckBody }

// FitCheckOutput is `ok(fitCheck(...))`.
type FitCheckOutput struct {
	Body struct {
		Data FitCheckDTO `json:"data"`
	}
}

// FitCheck is POST /api/tablet/fit-check.
func (h *Handler) FitCheck(ctx context.Context, in *FitCheckInput) (*FitCheckOutput, error) {
	a := in.Body.Answers // Resolve has checked the four answers are set
	fit, risks, err := h.svc.FitCheck(ctx, auth.TabletFrom(ctx), FitAnswers{
		Slept6h: *a.Slept6h, Medication: *a.Medication, Problem: *a.Problem, Ready: *a.Ready,
	})
	if err != nil {
		return nil, err
	}
	out := &FitCheckOutput{}
	out.Body.Data = FitCheckDTO{Fit: fit, Risks: risks}
	return out, nil
}

// ShiftSummaryDTO is the shiftSummary result (tablet.service.ts:360-373).
type ShiftSummaryDTO struct {
	Summary       opsession.Summary     `json:"summary"`
	LoginAt       jsjson.Time           `json:"loginAt"`
	EndsAt        jsjson.Time           `json:"endsAt"`
	ShiftCode     string                `json:"shiftCode"`
	ShiftName     string                `json:"shiftName"`
	ShiftDate     string                `json:"shiftDate"`
	HmStart       *jsjson.Num           `json:"hmStart"`
	PrevHm        *jsjson.Num           `json:"prevHm"`
	LiveHm        *jsjson.Num           `json:"liveHm" doc:"The unit's last HM from telemetry (\"Pakai HM terakhir\")."`
	HmEnd         *jsjson.Num           `json:"hmEnd" doc:"HM end by the system (the largest known HM): the first value of the HM end field. Null: the unit has no HM at all."`
	MaterialNames jsjson.Object[string] `json:"materialNames" doc:"Material code to name."`
}

// ShiftSummaryOutput is `ok(shiftSummary(...))`.
type ShiftSummaryOutput struct {
	Body struct {
		Data ShiftSummaryDTO `json:"data"`
	}
}

// ShiftSummary is GET /api/tablet/shift-summary.
func (h *Handler) ShiftSummary(ctx context.Context, _ *struct{}) (*ShiftSummaryOutput, error) {
	r, err := h.svc.ShiftSummary(ctx, sitestate.From(ctx).Calendar, auth.TabletFrom(ctx))
	if err != nil {
		return nil, err
	}
	d := ShiftSummaryDTO{
		Summary: r.Summary, LoginAt: jsjson.Time(r.LoginAt), EndsAt: jsjson.Time(r.EndsAt), ShiftCode: string(r.Shift.Code),
		ShiftName: r.Shift.Name, ShiftDate: r.Shift.ShiftDate, HmStart: numPtr(r.HmStart), PrevHm: numPtr(r.PrevHm),
		LiveHm: numPtr(r.LiveHm), HmEnd: numPtr(r.HmEnd),
	}
	for _, m := range r.Materials {
		d.MaterialNames.Set(m.Code, m.Name)
	}
	out := &ShiftSummaryOutput{}
	out.Body.Data = d
	return out, nil
}

// ShiftEndDTO is `{ summary }`.
type ShiftEndDTO struct {
	Summary opsession.Summary `json:"summary"`
}

// ShiftEndOutput is `ok(shiftEnd(...))` with the delete cookie of session.destroy().
type ShiftEndOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Data ShiftEndDTO `json:"data"`
	}
}

// ShiftEnd is POST /api/tablet/shift-end.
func (h *Handler) ShiftEnd(ctx context.Context, in *ShiftEndInput) (*ShiftEndOutput, error) {
	sum, err := h.svc.ShiftEnd(ctx, auth.TabletFrom(ctx), in.in.HM, in.in.ConfirmLargeGap)
	if err != nil {
		return nil, err
	}
	out := &ShiftEndOutput{}
	hdr := http.Header{}
	h.store.ClearCookie(hdr, auth.KindTablet)
	out.SetCookie = hdr.Get("Set-Cookie")
	out.Body.Data = ShiftEndDTO{Summary: sum}
	return out, nil
}

// StatusDTO is the setStatus result: `{ status, reasonCode }`, or the startWork result with `acknowledgedAt`.
type StatusDTO struct {
	Status         string        `json:"status"`
	ReasonCode     *string       `json:"reasonCode"`
	AcknowledgedAt **jsjson.Time `json:"acknowledgedAt,omitempty" doc:"Only when the status became Mulai kerja: the accept time, or null."`
}

// StatusOutput is `ok(setStatus(...))`.
type StatusOutput struct {
	Body struct {
		Data StatusDTO `json:"data"`
	}
}

// Status is POST /api/tablet/status.
func (h *Handler) Status(ctx context.Context, in *StatusInput) (*StatusOutput, error) {
	r, err := h.svc.SetStatusOnce(ctx, auth.TabletFrom(ctx), in.Body.ClientID, *in.Body.Status, in.Body.ReasonCode)
	if err != nil {
		return nil, err
	}
	out := &StatusOutput{}
	out.Body.Data = StatusDTO{Status: r.Status, ReasonCode: r.ReasonCode}
	if r.AcknowledgedAt != nil {
		ack := timePtr(*r.AcknowledgedAt)
		out.Body.Data.AcknowledgedAt = &ack
	}
	return out, nil
}

// StartWorkDTO is `{ status: 'operating', reasonCode: null, acknowledgedAt }`.
type StartWorkDTO struct {
	Status         string       `json:"status"`
	ReasonCode     *string      `json:"reasonCode"`
	AcknowledgedAt *jsjson.Time `json:"acknowledgedAt"`
}

// StartWorkOutput is `ok(startWork(...))`.
type StartWorkOutput struct {
	Body struct {
		Data StartWorkDTO `json:"data"`
	}
}

// StartWork is POST /api/tablet/start-work (no body).
func (h *Handler) StartWork(ctx context.Context, _ *struct{}) (*StartWorkOutput, error) {
	r, err := h.svc.StartWork(ctx, auth.TabletFrom(ctx), nil)
	if err != nil {
		return nil, err
	}
	out := &StartWorkOutput{}
	out.Body.Data = StartWorkDTO{Status: r.Status, AcknowledgedAt: timePtr(r.AcknowledgedAt)}
	return out, nil
}

// BreakdownInput is POST /api/tablet/breakdown.
type BreakdownInput struct{ Body TabletBreakdownBody }

// BreakdownOutput is `ok(reportBreakdown(...), 201)`.
type BreakdownOutput struct {
	Body struct {
		Data *breakdown.BreakdownDTO `json:"data" doc:"The breakdown of the unit. Null: a resend of a report whose breakdown is resolved by now."`
	}
}

// Breakdown is POST /api/tablet/breakdown (201).
func (h *Handler) Breakdown(ctx context.Context, in *BreakdownInput) (*BreakdownOutput, error) {
	b, err := h.svc.ReportBreakdownOnce(ctx, auth.TabletFrom(ctx), in.Body.ClientID, *in.Body.CategoryCode, in.Body.Note)
	if err != nil {
		return nil, err
	}
	out := &BreakdownOutput{}
	out.Body.Data = b
	return out, nil
}

// MessageInput is POST /api/tablet/messages (sendMessageSchema).
type MessageInput struct{ Body chat.SendInput }

// MessageOutput is `ok(sendMessage(...), 201)`.
type MessageOutput struct {
	Body struct {
		Data chat.MessageDTO `json:"data"`
	}
}

// Sync is POST /api/tablet/sync.
func (h *Handler) Sync(ctx context.Context, in *SyncInput) (*SyncOutput, error) {
	results, err := h.svc.Sync(ctx, sitestate.From(ctx).Calendar, auth.TabletFrom(ctx), in.items)
	if err != nil {
		return nil, err
	}
	out := &SyncOutput{}
	out.Body.Data = TabletSyncDTO{Results: results}
	return out, nil
}

// Message is POST /api/tablet/messages (201).
func (h *Handler) Message(ctx context.Context, in *MessageInput) (*MessageOutput, error) {
	m, err := h.svc.SendMessage(ctx, auth.TabletFrom(ctx), in.Body)
	if err != nil {
		return nil, err
	}
	out := &MessageOutput{}
	out.Body.Data = m
	return out, nil
}

// ReadOutput is `ok(readMessages(...))`.
type ReadOutput struct {
	Body struct {
		Data chat.ReadResult `json:"data"`
	}
}

// ReadMessages is POST /api/tablet/messages/read.
func (h *Handler) ReadMessages(ctx context.Context, _ *struct{}) (*ReadOutput, error) {
	r, err := h.svc.ReadMessages(ctx, auth.TabletFrom(ctx))
	if err != nil {
		return nil, err
	}
	out := &ReadOutput{}
	out.Body.Data = r
	return out, nil
}

// AckOutput is `ok(ackFromTablet(id, t))`.
type AckOutput struct {
	Body struct {
		Data dispatch.AckResult `json:"data"`
	}
}

// AckOrder is POST /api/tablet/orders/{id}/ack.
func (h *Handler) AckOrder(ctx context.Context, in *OrderAckInput) (*AckOutput, error) {
	r, err := h.svc.AckOrder(ctx, auth.TabletFrom(ctx), in.id)
	if err != nil {
		return nil, err
	}
	out := &AckOutput{}
	out.Body.Data = r
	return out, nil
}
