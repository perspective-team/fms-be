package geofence

// Handlers of the Site Editor for geofences (M:geofences/geofences.controller.ts, R:site/geofences). Auth runs first as
// route middleware (requireAccess before anything is read); then the id in the URL, then the body (Resolve), like the
// old controllers. Bodies are read raw and parsed by hand (editor_schema.go).

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
)

const noStore = "no-store"

// The DTO names are unique across the api (Huma panics on a clash). Field order is the TS object literal of
// listController (geofences.controller.ts:14) and of the service answers.

// GeofenceEditorProps is the `properties` of a feature of the editor list.
type GeofenceEditorProps struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Type          string  `json:"type"`
	ParentID      *string `json:"parentId"`
	SpeedLimitKmh *int16  `json:"speedLimitKmh"`
	MaterialCode  *string `json:"materialCode"`
	LoaderUnitID  *string `json:"loaderUnitId"`
	// LoadMin is only on a front: props.load_min when it is a number, else null.
	LoadMin    **jsjson.Num `json:"loadMin,omitempty"`
	NodeID     *string      `json:"nodeId"`
	NodeManual bool         `json:"nodeManual"`
	Urgent     bool         `json:"urgent"`
	// The three urgent fields are only on a request material.
	UrgentTarget         **Target           `json:"urgentTarget,omitempty"`
	UrgentProgress       *urgentProgressOut `json:"urgentProgress,omitempty"`
	UrgentClosedByTarget *bool              `json:"urgentClosedByTarget,omitempty"`
	IsActive             bool               `json:"isActive"`
	Source               string             `json:"source"`
	Shape                any                `json:"shape"` // a json.RawMessage: props.shape as stored (compacted), or {"kind":"polygon"}
	UpdatedAt            jsjson.Time        `json:"updatedAt"`
}

// urgentProgressOut is mining.UrgentProgress with the volume as a JS number.
type urgentProgressOut struct {
	Rit    int64      `json:"rit"`
	Volume jsjson.Num `json:"volume"`
}

// targetOut is a stored target as the list sends it (nil when broken).
func targetOut(t *mining.UrgentTarget) *Target {
	if t == nil {
		return nil
	}
	return &Target{Unit: t.Unit, Value: jsjson.Num(t.Value)}
}

// GeofenceEditorFeature is one geofence of the editor list.
type GeofenceEditorFeature struct {
	Type       string              `json:"type"`
	ID         string              `json:"id"`
	Geometry   GeofenceGeometry    `json:"geometry"`
	Properties GeofenceEditorProps `json:"properties"`
}

// GeofenceEditorCollection is the FeatureCollection of GET /api/site/geofences.
type GeofenceEditorCollection struct {
	Type     string                  `json:"type"`
	Features []GeofenceEditorFeature `json:"features"`
}

// GeofenceEditorListOutput is `NextResponse.json({data}, no-store)`.
type GeofenceEditorListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data GeofenceEditorCollection `json:"data"`
	}
}

// GeofenceCreatedDTO is the answer of create: `{id}`, and for a work area `destinationId` (a box id or null).
type GeofenceCreatedDTO struct {
	ID            string   `json:"id"`
	DestinationID **string `json:"destinationId,omitempty"` // nil: no key; points at nil: null
}

// GeofenceCreatedOutput is `ok(create(...), 201)`.
type GeofenceCreatedOutput struct {
	Body struct {
		Data GeofenceCreatedDTO `json:"data"`
	}
}

// GeofenceRefreshFailDTO is one fleet whose route could not follow the stop point.
type GeofenceRefreshFailDTO struct {
	FleetID string `json:"fleetId"`
	Reason  string `json:"reason"`
}

// GeofenceFleetsDTO is refreshFleetRoutes' answer.
type GeofenceFleetsDTO struct {
	Updated []string                 `json:"updated"`
	Failed  []GeofenceRefreshFailDTO `json:"failed"`
}

// GeofenceUpdatedDTO is the answer of update: id, updatedAt, and fleets when fleet routes followed the stop point.
type GeofenceUpdatedDTO struct {
	ID        string             `json:"id"`
	UpdatedAt jsjson.Time        `json:"updatedAt"`
	Fleets    *GeofenceFleetsDTO `json:"fleets,omitempty"`
}

// GeofenceUpdatedOutput is `ok(update(...))`.
type GeofenceUpdatedOutput struct {
	Body struct {
		Data GeofenceUpdatedDTO `json:"data"`
	}
}

// GeofenceIDDTO is `{ id }` of delete and of the destination rebuild.
type GeofenceIDDTO struct {
	ID string `json:"id"`
}

// GeofenceIDOutput is `ok({ id })`.
type GeofenceIDOutput struct {
	Body struct {
		Data GeofenceIDDTO `json:"data"`
	}
}

func idOutput(id string) *GeofenceIDOutput {
	out := &GeofenceIDOutput{}
	out.Body.Data.ID = id
	return out
}

// EditorHandler serves the editor routes of geofences.
type EditorHandler struct{ svc *EditorService }

// NewEditorHandler returns a handler on the editor service.
func NewEditorHandler(svc *EditorService) *EditorHandler { return &EditorHandler{svc: svc} }

// List is GET /api/site/geofences: any logged-in user (requireAccess() without a key).
func (h *EditorHandler) List(ctx context.Context, _ *struct{}) (*GeofenceEditorListOutput, error) {
	rows, progress, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &GeofenceEditorListOutput{CacheControl: noStore}
	out.Body.Data = GeofenceEditorCollection{Type: "FeatureCollection", Features: make([]GeofenceEditorFeature, len(rows))}
	for i, r := range rows {
		var g GeofenceGeometry
		if err := json.Unmarshal(r.Geometry, &g); err != nil {
			return nil, fmt.Errorf("geofence: geometry of %s: %w", r.ID, err)
		}
		props := propsOf(r.Props)
		source := "site"
		if string(props["source"]) == `"editor"` {
			source = sourceEditor
		}
		sh := props[keyShape]
		if len(sh) == 0 || string(sh) == jsonNull { // `props.shape ?? { kind: 'polygon' }`
			sh = json.RawMessage(`{"kind":"polygon"}`)
		}
		p := GeofenceEditorProps{
			ID: r.ID, Name: r.Name, Type: r.Type, ParentID: r.ParentID, SpeedLimitKmh: r.SpeedLimitKmh,
			MaterialCode: r.MaterialCode, LoaderUnitID: r.LoaderUnitID, NodeID: r.NodeID,
			NodeManual: string(props[nodeManualKey]) == jsonTrue, Urgent: isUrgent(props), IsActive: r.IsActive,
			Source: source, Shape: sh, UpdatedAt: jsjson.Time(r.UpdatedAt),
		}
		if r.Type == typeLoading {
			p.LoadMin = new(loadMinOf(props))
		}
		if p.Urgent {
			done := urgentProgressOut{Rit: progress[r.ID].Rit, Volume: jsjson.Num(progress[r.ID].Volume)}
			closed := string(props[keyClosedBy]) == `"target"`
			p.UrgentTarget, p.UrgentProgress, p.UrgentClosedByTarget = new(targetOut(mining.ParseUrgentTarget(props[keyPropTarget]))), &done, &closed
		}
		out.Body.Data.Features[i] = GeofenceEditorFeature{Type: "Feature", ID: r.ID, Geometry: g, Properties: p}
	}
	return out, nil
}

// GeofenceCreateRequest is POST /api/site/geofences.
type GeofenceCreateRequest struct {
	RawBody []byte
	in      CreateInput
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *GeofenceCreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = zod{ctx: ctx.Context()}.createGeofence(r.RawBody)
	return errs
}

// Create is POST /api/site/geofences: access `site_editor` or `master`, answer 201.
func (h *EditorHandler) Create(ctx context.Context, in *GeofenceCreateRequest) (*GeofenceCreatedOutput, error) {
	r, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &GeofenceCreatedOutput{}
	out.Body.Data.ID = r.ID
	if r.DestinationID != nil {
		var dest *string
		if err := json.Unmarshal(r.DestinationID, &dest); err != nil {
			return nil, err
		}
		out.Body.Data.DestinationID = &dest
	}
	return out, nil
}

// GeofenceUpdateRequest is PATCH /api/site/geofences/{id}.
type GeofenceUpdateRequest struct {
	ID      string `path:"id" doc:"Geofence id: ^GF-[A-Z0-9-]+$."`
	RawBody []byte
	in      UpdateInput
}

// Resolve checks the id first (geofenceIdSchema.parse), then the body.
func (r *GeofenceUpdateRequest) Resolve(ctx huma.Context) []error {
	z := zod{ctx: ctx.Context()}
	if errs := z.geofenceID(r.ID); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = z.updateGeofence(r.RawBody)
	return errs
}

// Update is PATCH /api/site/geofences/{id}: access `site_editor` or `master`.
func (h *EditorHandler) Update(ctx context.Context, in *GeofenceUpdateRequest) (*GeofenceUpdatedOutput, error) {
	r, err := h.svc.Update(ctx, in.ID, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &GeofenceUpdatedOutput{}
	out.Body.Data = GeofenceUpdatedDTO{ID: r.ID, UpdatedAt: jsjson.Time(r.UpdatedAt)}
	if r.Fleets != nil {
		f := &GeofenceFleetsDTO{Updated: r.Fleets.Updated, Failed: make([]GeofenceRefreshFailDTO, len(r.Fleets.Failed))}
		for i, x := range r.Fleets.Failed {
			f.Failed[i] = GeofenceRefreshFailDTO(x)
		}
		out.Body.Data.Fleets = f
	}
	return out, nil
}

// GeofenceIDRequest is a route with only the geofence id (DELETE, destination rebuild).
type GeofenceIDRequest struct {
	ID string `path:"id" doc:"Geofence id: ^GF-[A-Z0-9-]+$."`
}

// Resolve checks the id (geofenceIdSchema.parse).
func (r *GeofenceIDRequest) Resolve(ctx huma.Context) []error {
	return zod{ctx: ctx.Context()}.geofenceID(r.ID)
}

// Delete is DELETE /api/site/geofences/{id}: access `site_editor` or `master`.
func (h *EditorHandler) Delete(ctx context.Context, in *GeofenceIDRequest) (*GeofenceIDOutput, error) {
	if err := h.svc.Remove(ctx, in.ID, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return idOutput(in.ID), nil
}

// Rebuild is POST /api/site/geofences/{id}/destination: access `site_editor` or `master`.
func (h *EditorHandler) Rebuild(ctx context.Context, in *GeofenceIDRequest) (*GeofenceIDOutput, error) {
	id, err := h.svc.RebuildDestination(ctx, in.ID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}
