package road

// Handlers of the Site Editor for roads and road points (M:roads/roads.controller.ts, R:site/roads and
// R:site/road-points). Auth runs first as route middleware (requireAccess before anything is read); then the input is
// checked in the order of the old controllers: the id in the URL, then the body (Resolve of each input type). The
// bodies are read raw (no contentType tag: Huma would then check them against its own schema, whose texts differ from
// zod's) and parsed by hand.

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// The DTO names are unique across the api on purpose (Huma panics on a clash). Field order is the TS object literal of
// roadsGeo (A:modules/roads/roads.service.ts:303) and of the controllers' answers.

// EditorPointGeometry is a Point `[lon, lat]`: round7 for STA, as stored (not rounded again) for nodes.
type EditorPointGeometry struct {
	Type        string        `json:"type"`
	Coordinates [2]jsjson.Num `json:"coordinates"`
}

// EditorNodeProps is the `properties` of a node feature (roads.service.ts:376).
type EditorNodeProps struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"`
	Name   string  `json:"name"`
	Source string  `json:"source"`
	Color  *string `json:"color"`
	Degree int     `json:"degree"`
}

// EditorNodeFeature is one road node.
type EditorNodeFeature struct {
	Type       string              `json:"type"`
	ID         string              `json:"id"`
	Geometry   EditorPointGeometry `json:"geometry"`
	Properties EditorNodeProps     `json:"properties"`
}

// EditorNodeCollection is the `nodes` FeatureCollection.
type EditorNodeCollection struct {
	Type     string              `json:"type"`
	Features []EditorNodeFeature `json:"features"`
}

// EditorStaProps is the `properties` of an STA feature. An automatic one has no id and has a label angle rot (order:
// label, m, m100, road, segment_id, rot, source), a manual one has an id and no rot (id, label, m, m100, road,
// segment_id, source): one struct gives both orders.
type EditorStaProps struct {
	ID        *string     `json:"id,omitempty"`
	Label     *string     `json:"label"`
	M         jsjson.Num  `json:"m"`
	M100      bool        `json:"m100"`
	Road      string      `json:"road"`
	SegmentID string      `json:"segment_id"`
	Rot       *jsjson.Num `json:"rot,omitempty"`
	Source    string      `json:"source"`
}

// EditorStaFeature is one STA: type, then the id of a manual one, geometry, properties.
type EditorStaFeature struct {
	Type       string              `json:"type"`
	ID         *string             `json:"id,omitempty"`
	Geometry   EditorPointGeometry `json:"geometry"`
	Properties EditorStaProps      `json:"properties"`
}

// EditorStaCollection is the `sta` FeatureCollection.
type EditorStaCollection struct {
	Type     string             `json:"type"`
	Features []EditorStaFeature `json:"features"`
}

// EditorGeoDTO is `data` of GET /api/site/roads: segments, nodes, sta, signs.
type EditorGeoDTO struct {
	Segments SegmentCollection    `json:"segments"`
	Nodes    EditorNodeCollection `json:"nodes"`
	Sta      EditorStaCollection  `json:"sta"`
	Signs    SignCollection       `json:"signs"`
}

// EditorGeoOutput is `NextResponse.json({data}, no-store)` of listController.
type EditorGeoOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data EditorGeoDTO `json:"data"`
	}
}

// EditorRoadCreatedDTO is the answer of createRoad.
type EditorRoadCreatedDTO struct {
	ID       string   `json:"id"`
	RoadCode string   `json:"roadCode"`
	FromNode string   `json:"fromNode"`
	ToNode   string   `json:"toNode"`
	Split    []string `json:"split"`
}

// EditorRoadCreatedOutput is `ok(createRoad(...), 201)`.
type EditorRoadCreatedOutput struct {
	Body struct {
		Data EditorRoadCreatedDTO `json:"data"`
	}
}

// EditorIDDTO is `{ id }`, the answer of update and delete.
type EditorIDDTO struct {
	ID string `json:"id"`
}

// EditorIDOutput is `ok({ id })`.
type EditorIDOutput struct {
	Body struct {
		Data EditorIDDTO `json:"data"`
	}
}

func idOutput(id string) *EditorIDOutput {
	out := &EditorIDOutput{}
	out.Body.Data = EditorIDDTO{ID: id}
	return out
}

// EditorStaRowDTO is one row of GET /api/site/road-points (StaRow of the old repository, camelCase columns).
type EditorStaRowDTO struct {
	ID        string     `json:"id"`
	Label     *string    `json:"label"`
	SegmentID string     `json:"segmentId"`
	Road      string     `json:"road"`
	OffsetM   jsjson.Num `json:"offsetM"`
	IsActive  bool       `json:"isActive"`
	Lon       jsjson.Num `json:"lon"`
	Lat       jsjson.Num `json:"lat"`
}

// EditorStaListOutput is `NextResponse.json({data}, no-store)` of staListController.
type EditorStaListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data []EditorStaRowDTO `json:"data"`
	}
}

// EditorStaCreatedDTO is the answer of createSta.
type EditorStaCreatedDTO struct {
	ID        string     `json:"id"`
	SegmentID string     `json:"segmentId"`
	OffsetM   jsjson.Num `json:"offsetM"`
	Label     string     `json:"label"`
}

// EditorStaCreatedOutput is `ok(createSta(...), 201)`.
type EditorStaCreatedOutput struct {
	Body struct {
		Data EditorStaCreatedDTO `json:"data"`
	}
}

// EditorHandler serves the editor routes of roads and road points.
type EditorHandler struct{ svc *EditorService }

// NewEditorHandler returns a handler on the editor service.
func NewEditorHandler(svc *EditorService) *EditorHandler { return &EditorHandler{svc: svc} }

// pointGeometry is a Point of roadsGeo; the caller rounds (round7 for STA, nothing for nodes).
func pointGeometry(lon, lat jsjson.Num) EditorPointGeometry {
	return EditorPointGeometry{Type: "Point", Coordinates: [2]jsjson.Num{lon, lat}}
}

// List is GET /api/site/roads: any logged-in user (requireAccess() without a key).
func (h *EditorHandler) List(ctx context.Context, _ *struct{}) (*EditorGeoOutput, error) {
	g, err := h.svc.Geo(ctx)
	if err != nil {
		return nil, err
	}
	out := &EditorGeoOutput{CacheControl: noStore}
	d := &out.Body.Data
	d.Segments, d.Signs = segmentCollection(g.Segments), signCollection(g.Signs)
	d.Nodes = EditorNodeCollection{Type: collection, Features: make([]EditorNodeFeature, len(g.Nodes))}
	for i, n := range g.Nodes {
		d.Nodes.Features[i] = EditorNodeFeature{
			Type: featureType, ID: n.ID, Geometry: pointGeometry(jsjson.Num(n.Lon), jsjson.Num(n.Lat)),
			Properties: EditorNodeProps{ID: n.ID, Kind: n.Kind, Name: n.Name, Source: n.Source, Color: n.Color, Degree: n.Degree},
		}
	}
	d.Sta = EditorStaCollection{Type: collection, Features: make([]EditorStaFeature, len(g.Sta))}
	for i, p := range g.Sta {
		props := EditorStaProps{
			Label: p.Label, M: jsjson.Num(p.M), M100: p.M100, Road: p.Road, SegmentID: p.SegmentID, Source: p.Source,
		}
		f := EditorStaFeature{Type: featureType, Geometry: pointGeometry(round7(p.Lon), round7(p.Lat))}
		if p.ID != "" {
			id := p.ID
			props.ID, f.ID = &id, &id
		}
		if p.Rot != nil {
			rot := jsjson.Num(*p.Rot)
			props.Rot = &rot
		}
		f.Properties = props
		d.Sta.Features[i] = f
	}
	return out, nil
}

// EditorRoadCreateRequest is POST /api/site/roads.
type EditorRoadCreateRequest struct {
	RawBody []byte
	in      CreateRoadInput
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *EditorRoadCreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newEditorZod(ctx.Context()).createRoad(r.RawBody)
	return errs
}

// Create is POST /api/site/roads: access `site_editor`, answer 201.
func (h *EditorHandler) Create(ctx context.Context, in *EditorRoadCreateRequest) (*EditorRoadCreatedOutput, error) {
	r, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &EditorRoadCreatedOutput{}
	out.Body.Data = EditorRoadCreatedDTO(r)
	return out, nil
}

// EditorRoadUpdateRequest is PATCH /api/site/roads/{id}.
type EditorRoadUpdateRequest struct {
	ID      string `path:"id" doc:"Segment id: ^E[\\w-]{1,10}$."`
	RawBody []byte
	in      UpdateRoadInput
}

// Resolve checks the id first (roadIdSchema.parse), then the body.
func (r *EditorRoadUpdateRequest) Resolve(ctx huma.Context) []error {
	z := newEditorZod(ctx.Context())
	if errs := z.roadID(r.ID); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = z.updateRoad(r.RawBody)
	return errs
}

// Update is PATCH /api/site/roads/{id}: access `site_editor`.
func (h *EditorHandler) Update(ctx context.Context, in *EditorRoadUpdateRequest) (*EditorIDOutput, error) {
	id, err := h.svc.Update(ctx, in.ID, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// EditorRoadDeleteRequest is DELETE /api/site/roads/{id}.
type EditorRoadDeleteRequest struct {
	ID string `path:"id" doc:"Segment id: ^E[\\w-]{1,10}$."`
}

// Resolve checks the id (roadIdSchema.parse).
func (r *EditorRoadDeleteRequest) Resolve(ctx huma.Context) []error {
	return newEditorZod(ctx.Context()).roadID(r.ID)
}

// Delete is DELETE /api/site/roads/{id}: access `site_editor`.
func (h *EditorHandler) Delete(ctx context.Context, in *EditorRoadDeleteRequest) (*EditorIDOutput, error) {
	id, err := h.svc.Remove(ctx, in.ID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// EditorNodeMoveRequest is PATCH /api/site/road-nodes/{id}.
type EditorNodeMoveRequest struct {
	ID      string `path:"id" doc:"Node id: ^[A-Z0-9_-]{1,20}$."`
	RawBody []byte
	in      MoveNodeInput
}

// Resolve checks the id first (nodeIdSchema.parse), then the body.
func (r *EditorNodeMoveRequest) Resolve(ctx huma.Context) []error {
	z := newEditorZod(ctx.Context())
	if errs := z.nodeID(r.ID); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = z.moveNode(r.RawBody)
	return errs
}

// NodeMove is PATCH /api/site/road-nodes/{id}: access `site_editor`.
func (h *EditorHandler) NodeMove(ctx context.Context, in *EditorNodeMoveRequest) (*EditorIDOutput, error) {
	id, err := h.svc.MoveNode(ctx, in.ID, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// EditorNodeCreateRequest is POST /api/site/road-nodes.
type EditorNodeCreateRequest struct {
	RawBody []byte
	in      CreateNodeInput
}

// Resolve parses the body.
func (r *EditorNodeCreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newEditorZod(ctx.Context()).createNode(r.RawBody)
	return errs
}

// NodeCreate is POST /api/site/road-nodes: access `site_editor`, answer 201.
func (h *EditorHandler) NodeCreate(ctx context.Context, in *EditorNodeCreateRequest) (*EditorIDOutput, error) {
	id, err := h.svc.CreateNode(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// StaList is GET /api/site/road-points: any logged-in user.
func (h *EditorHandler) StaList(ctx context.Context, _ *struct{}) (*EditorStaListOutput, error) {
	rows, err := h.svc.ListSta(ctx)
	if err != nil {
		return nil, err
	}
	out := &EditorStaListOutput{CacheControl: noStore}
	out.Body.Data = make([]EditorStaRowDTO, len(rows))
	for i, r := range rows {
		out.Body.Data[i] = EditorStaRowDTO{
			ID: r.ID, Label: r.Label, SegmentID: r.SegmentID, Road: r.Road, OffsetM: jsjson.Num(r.OffsetM), IsActive: r.IsActive,
			Lon: jsjson.Num(r.Lon), Lat: jsjson.Num(r.Lat),
		}
	}
	return out, nil
}

// EditorStaCreateRequest is POST /api/site/road-points.
type EditorStaCreateRequest struct {
	RawBody []byte
	in      CreateStaInput
}

// Resolve parses the body.
func (r *EditorStaCreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newEditorZod(ctx.Context()).createSta(r.RawBody)
	return errs
}

// StaCreate is POST /api/site/road-points: access `site_editor`, answer 201.
func (h *EditorHandler) StaCreate(ctx context.Context, in *EditorStaCreateRequest) (*EditorStaCreatedOutput, error) {
	r, err := h.svc.CreateSta(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &EditorStaCreatedOutput{}
	out.Body.Data = EditorStaCreatedDTO{ID: r.ID, SegmentID: r.SegmentID, OffsetM: jsjson.Num(r.OffsetM), Label: r.Label}
	return out, nil
}

// EditorStaUpdateRequest is PATCH /api/site/road-points/{id}.
type EditorStaUpdateRequest struct {
	ID      string `path:"id" doc:"STA id: ^STA-\\d{4}$."`
	RawBody []byte
	in      UpdateStaInput
}

// Resolve checks the id first (staIdSchema.parse), then the body.
func (r *EditorStaUpdateRequest) Resolve(ctx huma.Context) []error {
	z := newEditorZod(ctx.Context())
	if errs := z.staID(r.ID); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = z.updateSta(r.RawBody)
	return errs
}

// StaUpdate is PATCH /api/site/road-points/{id}: access `site_editor`.
func (h *EditorHandler) StaUpdate(ctx context.Context, in *EditorStaUpdateRequest) (*EditorIDOutput, error) {
	id, err := h.svc.UpdateSta(ctx, in.ID, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// EditorStaDeleteRequest is DELETE /api/site/road-points/{id}.
type EditorStaDeleteRequest struct {
	ID string `path:"id" doc:"STA id: ^STA-\\d{4}$."`
}

// Resolve checks the id (staIdSchema.parse).
func (r *EditorStaDeleteRequest) Resolve(ctx huma.Context) []error {
	return newEditorZod(ctx.Context()).staID(r.ID)
}

// StaDelete is DELETE /api/site/road-points/{id}: access `site_editor`.
func (h *EditorHandler) StaDelete(ctx context.Context, in *EditorStaDeleteRequest) (*EditorIDOutput, error) {
	id, err := h.svc.RemoveSta(ctx, in.ID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}
