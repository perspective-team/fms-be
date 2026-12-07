package route

// Handlers of the custom routes (M:routes/routes.controller.ts, R:site/routes/**). Auth runs first as route middleware
// (requireAccess before anything is read, routes.go); then the input is checked in the order of the old controllers:
// the id in the URL (send, delete), then the body (Resolve of each input type).

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// RouteJSON is a stored jsonb value (edges, waypoints, geometry) sent as it is: the encoder only compacts it, which
// equals the old JSON.parse and JSON.stringify of the same text (same decision as dispatch.OrderTarget). The key order
// is the one of jsonb (short keys first: {"dir", "edge"}), like the old driver gave it.
type RouteJSON struct{ raw []byte }

// MarshalJSON writes the stored value, null when the column was NULL.
func (j RouteJSON) MarshalJSON() ([]byte, error) {
	if len(j.raw) == 0 {
		return []byte("null"), nil
	}
	return j.raw, nil
}

// RouteDTO is a row of the list (old RouteRow after `{ ...r, createdAt: ISO }`): the key order of the old query.
type RouteDTO struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Kind      string      `json:"kind"`
	FleetID   *string     `json:"fleetId"`
	FromNode  *string     `json:"fromNode"`
	ToNode    *string     `json:"toNode"`
	NodeIDs   []string    `json:"nodeIds"`
	Edges     RouteJSON   `json:"edges"`
	Waypoints RouteJSON   `json:"waypoints"`
	LengthM   *jsjson.Num `json:"lengthM"`
	Geometry  RouteJSON   `json:"geometry"`
	CreatedAt jsjson.Time `json:"createdAt"`
	Used      bool        `json:"used"`
}

// RouteEdgeDTO is an EdgeRef of a computed route (`{ edge, dir }`, the order of the old object literal).
type RouteEdgeDTO struct {
	Edge string `json:"edge"`
	Dir  string `json:"dir"`
}

// RouteGeometryDTO is the GeoJSON line of a computed route.
type RouteGeometryDTO struct {
	Type        string          `json:"type"`
	Coordinates [][2]jsjson.Num `json:"coordinates"`
}

// RoutePreviewDTO is the answer of compute(): edges, node ids, length in metres, trip minutes and the line.
type RoutePreviewDTO struct {
	Edges    []RouteEdgeDTO   `json:"edges"`
	NodeIDs  []string         `json:"nodeIds"`
	LengthM  jsjson.Num       `json:"lengthM"`
	EtaMin   jsjson.Num       `json:"etaMin"`
	Geometry RouteGeometryDTO `json:"geometry"`
}

// RouteCreatedDTO is `{ id, ...compute() }`, the answer of create.
type RouteCreatedDTO struct {
	ID string `json:"id"`
	RoutePreviewDTO
}

// RouteIDDTO is `{ id }`, the answer of delete.
type RouteIDDTO struct {
	ID string `json:"id"`
}

// RouteSkippedDTO is a unit that got no order and why.
type RouteSkippedDTO struct {
	UnitID string `json:"unitId"`
	Reason string `json:"reason"`
}

// RouteSendDTO is `{ sent, skipped }`, the answer of send.
type RouteSendDTO struct {
	Sent    []string          `json:"sent"`
	Skipped []RouteSkippedDTO `json:"skipped"`
}

// Handler serves the five route editor routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RouteListOutput is `ok(list())`.
type RouteListOutput struct {
	Body struct {
		Data []RouteDTO `json:"data"`
	}
}

// List is GET /api/site/routes: any logged-in user (requireAccess() without a key).
func (h *Handler) List(ctx context.Context, _ *struct{}) (*RouteListOutput, error) {
	r, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &RouteListOutput{}
	out.Body.Data = r
	return out, nil
}

// PreviewRequest is POST /api/site/routes/preview. The body is read raw (no Huma schema, whose texts differ from zod's)
// and checked by Resolve, like parseJson(req, routeStopsSchema).
type PreviewRequest struct {
	RawBody []byte
	stops   Stops
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *PreviewRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.stops, errs = newZod(ctx.Context()).stops(r.RawBody)
	return errs
}

// RoutePreviewOutput is `ok(preview(...))`.
type RoutePreviewOutput struct {
	Body struct {
		Data RoutePreviewDTO `json:"data"`
	}
}

// Preview is POST /api/site/routes/preview: access `site_editor`.
func (h *Handler) Preview(ctx context.Context, in *PreviewRequest) (*RoutePreviewOutput, error) {
	r, err := h.svc.Preview(ctx, in.stops)
	if err != nil {
		return nil, err
	}
	out := &RoutePreviewOutput{}
	out.Body.Data = r
	return out, nil
}

// CreateRequest is POST /api/site/routes.
type CreateRequest struct {
	RawBody []byte
	in      CreateInput
}

// Resolve parses the body.
func (r *CreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).create(r.RawBody)
	return errs
}

// RouteCreateOutput is `ok(create(...), 201)`.
type RouteCreateOutput struct {
	Body struct {
		Data RouteCreatedDTO `json:"data"`
	}
}

// Create is POST /api/site/routes: access `site_editor`, answer 201.
func (h *Handler) Create(ctx context.Context, in *CreateRequest) (*RouteCreateOutput, error) {
	r, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &RouteCreateOutput{}
	out.Body.Data = r
	return out, nil
}

// DeleteRequest is DELETE /api/site/routes/{id}.
type DeleteRequest struct {
	ID string `path:"id" doc:"Route id, for example R-C-01 (^R-[A-Z0-9-]+$)."`
}

// Resolve checks the id (routeIdSchema.parse).
func (r *DeleteRequest) Resolve(ctx huma.Context) []error {
	return newZod(ctx.Context()).routeID(r.ID)
}

// RouteDeleteOutput is `ok({ id })`.
type RouteDeleteOutput struct {
	Body struct {
		Data RouteIDDTO `json:"data"`
	}
}

// Delete is DELETE /api/site/routes/{id}: access `site_editor`.
func (h *Handler) Delete(ctx context.Context, in *DeleteRequest) (*RouteDeleteOutput, error) {
	id, err := h.svc.Remove(ctx, in.ID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &RouteDeleteOutput{}
	out.Body.Data = RouteIDDTO{ID: id}
	return out, nil
}

// SendRequest is POST /api/site/routes/{id}/send.
type SendRequest struct {
	ID      string `path:"id" doc:"Route id, for example R-C-01 (^R-[A-Z0-9-]+$)."`
	RawBody []byte
	target  SendTarget
}

// Resolve checks the id first (routeIdSchema.parse), then the body (sendRouteSchema).
func (r *SendRequest) Resolve(ctx huma.Context) []error {
	z := newZod(ctx.Context())
	if errs := z.routeID(r.ID); errs != nil {
		return errs
	}
	var errs []error
	r.target, errs = z.send(r.RawBody)
	return errs
}

// RouteSendOutput is `ok(send(...))`.
type RouteSendOutput struct {
	Body struct {
		Data RouteSendDTO `json:"data"`
	}
}

// Send is POST /api/site/routes/{id}/send: access `dispatch`, answer 200.
func (h *Handler) Send(ctx context.Context, in *SendRequest) (*RouteSendOutput, error) {
	r, err := h.svc.Send(ctx, in.ID, in.target, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	skipped := make([]RouteSkippedDTO, len(r.Skipped))
	for i, s := range r.Skipped {
		skipped[i] = RouteSkippedDTO(s)
	}
	out := &RouteSendOutput{}
	out.Body.Data = RouteSendDTO{Sent: r.Sent, Skipped: skipped}
	return out, nil
}
