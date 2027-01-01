package master

// Handlers of Master Data (M:master/master.controller.ts and R:master/*/route.ts). Auth runs first as route middleware
// (requireAccess before anything is read); then the input is checked in the order of the old controllers: the key in the
// URL, then the body (Resolve of each input type).

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// storedJSON is stored JSON (jsonb) sent as it is: the encoder only compacts it, which equals the old
// JSON.stringify(JSON.parse(text)) for the canonical text Postgres writes. Empty is null.
type storedJSON struct{ b []byte }

// MarshalJSON writes the stored JSON.
func (r storedJSON) MarshalJSON() ([]byte, error) {
	if len(r.b) == 0 {
		return []byte("null"), nil
	}
	return r.b, nil
}

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// MasterUnitDTO is a row of unitsDetail (master.repository.ts:42).
type MasterUnitDTO struct {
	ID        string      `json:"id"`
	Cls       string      `json:"cls"`
	ModelID   string      `json:"modelId"`
	Year      *int16      `json:"year"`
	HmStart   jsjson.Num  `json:"hmStart"`
	HaulGroup *string     `json:"haulGroup" enum:"internal,external"`
	Devices   storedJSON  `json:"devices" doc:"Object gps_imei, fuel_flow_meter, dashcam, tablet (text or null), and any other key the unit has."`
	FleetID   *string     `json:"fleetId"`
	IsActive  bool        `json:"isActive"`
	UpdatedAt jsjson.Time `json:"updatedAt"`
}

// MasterOperatorDTO is a row of operatorsDetail (master.repository.ts:62): inactive operators too, no PIN, no sim_profile.
type MasterOperatorDTO struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	EmployeeNo *string     `json:"employeeNo"`
	Crew       string      `json:"crew"`
	Role       string      `json:"role"`
	Title      *string     `json:"title"`
	Simper     storedJSON  `json:"simper" doc:"Object { number, permits[], expiry } or null."`
	IsActive   bool        `json:"isActive"`
	UpdatedAt  jsjson.Time `json:"updatedAt"`
}

// MasterRoadDTO is a row of roadsDetail (master.repository.ts:236).
type MasterRoadDTO struct {
	ID            string      `json:"id"`
	RoadCode      string      `json:"roadCode"`
	RoadName      string      `json:"roadName"`
	Kind          string      `json:"kind"`
	LengthM       jsjson.Num  `json:"lengthM"`
	SpeedLimitKmh int16       `json:"speedLimitKmh"`
	WidthM        *int16      `json:"widthM"`
	GradePct      *jsjson.Num `json:"gradePct"`
}

// MasterGeofenceDTO is a row of geofencesDetail (master.repository.ts:255).
type MasterGeofenceDTO struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Type          string      `json:"type"`
	SpeedLimitKmh *int16      `json:"speedLimitKmh"`
	MaterialCode  *string     `json:"materialCode"`
	LoaderUnitID  *string     `json:"loaderUnitId"`
	IsActive      bool        `json:"isActive"`
	UpdatedAt     jsjson.Time `json:"updatedAt"`
}

// MasterDelayCodeDTO is a row of delayCodesDetail (master.repository.ts:86).
type MasterDelayCodeDTO struct {
	Code     string `json:"code"`
	Category string `json:"category"`
	Name     string `json:"name"`
	Pinned   bool   `json:"pinned"`
	IsActive bool   `json:"isActive"`
}

// MasterQuickMessageDTO is a row of quickMessages (master.repository.ts:94), inactive ones too.
type MasterQuickMessageDTO struct {
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	Sort     int16  `json:"sort"`
	IsActive bool   `json:"isActive"`
}

// MasterModelDTO is a row of equipmentModels (master.repository.ts:81).
type MasterModelDTO struct {
	ID    string `json:"id"`
	Cls   string `json:"cls"`
	Brand string `json:"brand"`
	Model string `json:"model"`
}

// MasterOverviewDTO is `ok({ units, operators, roads, geofences, delayCodes, quickMessages, models })`.
type MasterOverviewDTO struct {
	Units         []MasterUnitDTO         `json:"units"`
	Operators     []MasterOperatorDTO     `json:"operators"`
	Roads         []MasterRoadDTO         `json:"roads"`
	Geofences     []MasterGeofenceDTO     `json:"geofences"`
	DelayCodes    []MasterDelayCodeDTO    `json:"delayCodes"`
	QuickMessages []MasterQuickMessageDTO `json:"quickMessages"`
	Models        []MasterModelDTO        `json:"models"`
}

// Overview is the seven reads of masterOverviewController, one after another (the old Promise.all).
func (s *AdminService) Overview(ctx context.Context) (MasterOverviewDTO, error) {
	var d MasterOverviewDTO
	units, err := unitsDetail(ctx, s.pool)
	if err != nil {
		return d, err
	}
	ops, err := operatorsDetail(ctx, s.pool)
	if err != nil {
		return d, err
	}
	roads, err := roadsDetail(ctx, s.pool)
	if err != nil {
		return d, err
	}
	geofences, err := geofencesDetail(ctx, s.pool)
	if err != nil {
		return d, err
	}
	codes, err := delayCodesDetail(ctx, s.pool)
	if err != nil {
		return d, err
	}
	quick, err := quickMessages(ctx, s.pool)
	if err != nil {
		return d, err
	}
	models, err := equipmentModels(ctx, s.pool)
	if err != nil {
		return d, err
	}
	d.Units = make([]MasterUnitDTO, len(units))
	for i, u := range units {
		d.Units[i] = MasterUnitDTO{
			ID: u.ID, Cls: u.Cls, ModelID: u.ModelID, Year: u.Year, HmStart: jsjson.Num(u.HmStart), HaulGroup: u.HaulGroup,
			Devices: storedJSON{u.Devices}, FleetID: u.FleetID, IsActive: u.IsActive, UpdatedAt: jsjson.Time(u.UpdatedAt),
		}
	}
	d.Operators = make([]MasterOperatorDTO, len(ops))
	for i, o := range ops {
		d.Operators[i] = MasterOperatorDTO{
			ID: o.ID, Name: o.Name, EmployeeNo: o.EmployeeNo, Crew: o.Crew, Role: o.Role, Title: o.Title, Simper: storedJSON{o.Simper},
			IsActive: o.IsActive, UpdatedAt: jsjson.Time(o.UpdatedAt),
		}
	}
	d.Roads = make([]MasterRoadDTO, len(roads))
	for i, r := range roads {
		d.Roads[i] = MasterRoadDTO{
			ID: r.ID, RoadCode: r.RoadCode, RoadName: r.RoadName, Kind: r.Kind, LengthM: jsjson.Num(r.LengthM),
			SpeedLimitKmh: r.SpeedLimitKmh, WidthM: r.WidthM, GradePct: numPtr(r.GradePct),
		}
	}
	d.Geofences = make([]MasterGeofenceDTO, len(geofences))
	for i, g := range geofences {
		d.Geofences[i] = MasterGeofenceDTO{
			ID: g.ID, Name: g.Name, Type: g.Type, SpeedLimitKmh: g.SpeedLimitKmh, MaterialCode: g.MaterialCode,
			LoaderUnitID: g.LoaderUnitID, IsActive: g.IsActive, UpdatedAt: jsjson.Time(g.UpdatedAt),
		}
	}
	d.DelayCodes = make([]MasterDelayCodeDTO, len(codes))
	for i, c := range codes {
		d.DelayCodes[i] = MasterDelayCodeDTO{Code: c.Code, Category: c.Category, Name: c.Name, Pinned: c.Pinned, IsActive: c.IsActive}
	}
	d.QuickMessages = make([]MasterQuickMessageDTO, len(quick))
	for i, q := range quick {
		d.QuickMessages[i] = MasterQuickMessageDTO{Code: q.Code, Kind: q.Kind, Text: q.Text, Sort: q.Sort, IsActive: q.IsActive}
	}
	d.Models = make([]MasterModelDTO, len(models))
	for i, m := range models {
		d.Models[i] = MasterModelDTO{ID: m.ID, Cls: m.Cls, Brand: m.Brand, Model: m.Model}
	}
	return d, nil
}

// Handler serves the 16 Master Data routes.
type Handler struct {
	read  *Service
	admin *AdminService
}

// NewHandler returns a Handler on the read service (lists) and the admin service.
func NewHandler(read *Service, admin *AdminService) *Handler {
	return &Handler{read: read, admin: admin}
}

// ---- reads ----

// MasterOverviewOutput is `ok(overview)`.
type MasterOverviewOutput struct {
	Body struct {
		Data MasterOverviewDTO `json:"data"`
	}
}

// Overview is GET /api/master/overview: access `master`.
func (h *Handler) Overview(ctx context.Context, _ *struct{}) (*MasterOverviewOutput, error) {
	d, err := h.admin.Overview(ctx)
	if err != nil {
		return nil, err
	}
	out := &MasterOverviewOutput{}
	out.Body.Data = d
	return out, nil
}

// MasterDelayCodesOutput is `ok(delayCodes())`.
type MasterDelayCodesOutput struct {
	Body struct {
		Data []DelayCode `json:"data"`
	}
}

// DelayCodes is GET /api/master/delay-codes: any logged-in user (requireAccess() without a key).
func (h *Handler) DelayCodes(ctx context.Context, _ *struct{}) (*MasterDelayCodesOutput, error) {
	rows, err := h.read.DelayCodes(ctx)
	if err != nil {
		return nil, err
	}
	out := &MasterDelayCodesOutput{}
	out.Body.Data = rows
	return out, nil
}

// MasterOperatorsOutput is `ok(operators())`.
type MasterOperatorsOutput struct {
	Body struct {
		Data []OperatorRow `json:"data"`
	}
}

// Operators is GET /api/master/operators: any logged-in user.
func (h *Handler) Operators(ctx context.Context, _ *struct{}) (*MasterOperatorsOutput, error) {
	rows, err := h.read.Operators(ctx)
	if err != nil {
		return nil, err
	}
	out := &MasterOperatorsOutput{}
	out.Body.Data = rows
	return out, nil
}

// MasterQuickMessagesOutput is `ok(quickMessagesByKind())`. Data is an ordered object (jsjson.Object), so it is typed any.
type MasterQuickMessagesOutput struct {
	Body struct {
		Data any `json:"data" doc:"Object per direction (operator_to_dispatcher, dispatcher_to_operator, broadcast) with the active messages { code, text }, ordered by sort and code; a direction without an active message is left out."`
	}
}

// QuickMessages is GET /api/master/quick-messages: any logged-in user.
func (h *Handler) QuickMessages(ctx context.Context, _ *struct{}) (*MasterQuickMessagesOutput, error) {
	r, err := h.read.QuickMessagesByKind(ctx)
	if err != nil {
		return nil, err
	}
	out := &MasterQuickMessagesOutput{}
	out.Body.Data = r
	return out, nil
}

// ---- writes ----

// MasterIDDTO is `{ id }`.
type MasterIDDTO struct {
	ID string `json:"id"`
}

// MasterIDOutput is `ok({ id })`, the answer of a unit or operator write.
type MasterIDOutput struct {
	Body struct {
		Data MasterIDDTO `json:"data"`
	}
}

func idOutput(id string) *MasterIDOutput {
	out := &MasterIDOutput{}
	out.Body.Data = MasterIDDTO{ID: id}
	return out
}

// MasterCodeDTO is `{ code }`.
type MasterCodeDTO struct {
	Code string `json:"code"`
}

// MasterCodeOutput is `ok({ code })`, the answer of a delay code or quick message write.
type MasterCodeOutput struct {
	Body struct {
		Data MasterCodeDTO `json:"data"`
	}
}

func codeOutput(code string) *MasterCodeOutput {
	out := &MasterCodeOutput{}
	out.Body.Data = MasterCodeDTO{Code: code}
	return out
}

// The request types. A body is read raw (no contentType tag: Huma would then check it against its own schema, whose texts
// differ from zod's) and checked by Resolve, like parseJson(req, schema). An update checks the key in the URL first.

// checkKey checks the URL key of a request (masterKeyParam, upper case) and stores it.
func checkKey(ctx huma.Context, raw string, into *string) []error {
	k, errs := newZod(ctx.Context()).keyParam(raw)
	*into = k
	return errs
}

// MasterCreateUnitRequest is POST /api/master/units.
type MasterCreateUnitRequest struct {
	RawBody []byte
	in      UnitInput
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *MasterCreateUnitRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).unit(r.RawBody, true)
	return errs
}

// CreateUnit is POST /api/master/units: access `master`, answer 201 `{ data: { id } }`.
func (h *Handler) CreateUnit(ctx context.Context, in *MasterCreateUnitRequest) (*MasterIDOutput, error) {
	id, err := h.admin.CreateUnit(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// MasterUpdateUnitRequest is PATCH /api/master/units/{id}.
type MasterUpdateUnitRequest struct {
	ID      string `path:"id" doc:"Unit id, for example DT-101 or ADT 108 (letters, digits, hyphens, single spaces; 2 to 20 characters); upper-cased."`
	RawBody []byte
	key     string
	in      UnitInput
}

// Resolve checks the key first (masterKeyParam.parse), then the body.
func (r *MasterUpdateUnitRequest) Resolve(ctx huma.Context) []error {
	if errs := checkKey(ctx, r.ID, &r.key); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = newZod(ctx.Context()).unit(r.RawBody, false)
	return errs
}

// UpdateUnit is PATCH /api/master/units/{id}: access `master`.
func (h *Handler) UpdateUnit(ctx context.Context, in *MasterUpdateUnitRequest) (*MasterIDOutput, error) {
	id, err := h.admin.UpdateUnit(ctx, in.key, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// MasterDeleteByIDRequest is DELETE /api/master/units/{id} and /api/master/operators/{id}.
type MasterDeleteByIDRequest struct {
	ID  string `path:"id" doc:"Record id (letters, digits, hyphens, single spaces; 2 to 20 characters); upper-cased."`
	key string
}

// Resolve checks the key (masterKeyParam.parse).
func (r *MasterDeleteByIDRequest) Resolve(ctx huma.Context) []error {
	return checkKey(ctx, r.ID, &r.key)
}

// DeleteUnit is DELETE /api/master/units/{id}: access `master`.
func (h *Handler) DeleteUnit(ctx context.Context, in *MasterDeleteByIDRequest) (*MasterIDOutput, error) {
	id, err := h.admin.RemoveUnit(ctx, sitestate.From(ctx).Profile, in.key, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// MasterCreateOperatorRequest is POST /api/master/operators.
type MasterCreateOperatorRequest struct {
	RawBody []byte
	in      OperatorInput
}

// Resolve parses the body.
func (r *MasterCreateOperatorRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).operator(r.RawBody, true)
	return errs
}

// CreateOperator is POST /api/master/operators: access `master`, answer 201 `{ data: { id } }`.
func (h *Handler) CreateOperator(ctx context.Context, in *MasterCreateOperatorRequest) (*MasterIDOutput, error) {
	id, err := h.admin.CreateOperator(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// MasterUpdateOperatorRequest is PATCH /api/master/operators/{id}.
type MasterUpdateOperatorRequest struct {
	ID      string `path:"id" doc:"Operator id, for example OPR-1001 (letters, digits, hyphens; 2 to 20 characters); upper-cased."`
	RawBody []byte
	key     string
	in      OperatorInput
}

// Resolve checks the key first, then the body.
func (r *MasterUpdateOperatorRequest) Resolve(ctx huma.Context) []error {
	if errs := checkKey(ctx, r.ID, &r.key); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = newZod(ctx.Context()).operator(r.RawBody, false)
	return errs
}

// UpdateOperator is PATCH /api/master/operators/{id}: access `master`.
func (h *Handler) UpdateOperator(ctx context.Context, in *MasterUpdateOperatorRequest) (*MasterIDOutput, error) {
	id, err := h.admin.UpdateOperator(ctx, in.key, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// DeleteOperator is DELETE /api/master/operators/{id}: access `master`.
func (h *Handler) DeleteOperator(ctx context.Context, in *MasterDeleteByIDRequest) (*MasterIDOutput, error) {
	id, err := h.admin.RemoveOperator(ctx, sitestate.From(ctx).Profile, in.key, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return idOutput(id), nil
}

// MasterCreateDelayCodeRequest is POST /api/master/delay-codes.
type MasterCreateDelayCodeRequest struct {
	RawBody []byte
	in      DelayCodeInput
}

// Resolve parses the body.
func (r *MasterCreateDelayCodeRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).delayCode(r.RawBody, true)
	return errs
}

// CreateDelayCode is POST /api/master/delay-codes: access `master`, answer 201 `{ data: { code } }`.
func (h *Handler) CreateDelayCode(ctx context.Context, in *MasterCreateDelayCodeRequest) (*MasterCodeOutput, error) {
	code, err := h.admin.CreateDelayCode(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}

// MasterUpdateDelayCodeRequest is PATCH /api/master/delay-codes/{code}.
type MasterUpdateDelayCodeRequest struct {
	Code    string `path:"code" doc:"Delay code, for example S14 (letters, digits, hyphens; 2 to 20 characters); upper-cased."`
	RawBody []byte
	key     string
	in      DelayCodeInput
}

// Resolve checks the key first, then the body.
func (r *MasterUpdateDelayCodeRequest) Resolve(ctx huma.Context) []error {
	if errs := checkKey(ctx, r.Code, &r.key); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = newZod(ctx.Context()).delayCode(r.RawBody, false)
	return errs
}

// UpdateDelayCode is PATCH /api/master/delay-codes/{code}: access `master`.
func (h *Handler) UpdateDelayCode(ctx context.Context, in *MasterUpdateDelayCodeRequest) (*MasterCodeOutput, error) {
	code, err := h.admin.UpdateDelayCode(ctx, in.key, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}

// MasterDeleteByCodeRequest is DELETE /api/master/delay-codes/{code} and /api/master/quick-messages/{code}.
type MasterDeleteByCodeRequest struct {
	Code string `path:"code" doc:"Record code (letters, digits, hyphens; 2 to 20 characters); upper-cased."`
	key  string
}

// Resolve checks the key (masterKeyParam.parse).
func (r *MasterDeleteByCodeRequest) Resolve(ctx huma.Context) []error {
	return checkKey(ctx, r.Code, &r.key)
}

// DeleteDelayCode is DELETE /api/master/delay-codes/{code}: access `master`.
func (h *Handler) DeleteDelayCode(ctx context.Context, in *MasterDeleteByCodeRequest) (*MasterCodeOutput, error) {
	code, err := h.admin.RemoveDelayCode(ctx, sitestate.From(ctx).Profile, in.key, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}

// MasterCreateQuickMessageRequest is POST /api/master/quick-messages.
type MasterCreateQuickMessageRequest struct {
	RawBody []byte
	in      QuickMessageInput
}

// Resolve parses the body.
func (r *MasterCreateQuickMessageRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).quickMessage(r.RawBody, true)
	return errs
}

// CreateQuickMessage is POST /api/master/quick-messages: access `master`, answer 201 `{ data: { code } }`.
func (h *Handler) CreateQuickMessage(ctx context.Context, in *MasterCreateQuickMessageRequest) (*MasterCodeOutput, error) {
	code, err := h.admin.CreateQuickMessage(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}

// MasterUpdateQuickMessageRequest is PATCH /api/master/quick-messages/{code}.
type MasterUpdateQuickMessageRequest struct {
	Code    string `path:"code" doc:"Quick message code, for example Q10 (letters, digits, hyphens; 2 to 20 characters); upper-cased."`
	RawBody []byte
	key     string
	in      QuickMessageInput
}

// Resolve checks the key first, then the body.
func (r *MasterUpdateQuickMessageRequest) Resolve(ctx huma.Context) []error {
	if errs := checkKey(ctx, r.Code, &r.key); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = newZod(ctx.Context()).quickMessage(r.RawBody, false)
	return errs
}

// UpdateQuickMessage is PATCH /api/master/quick-messages/{code}: access `master`.
func (h *Handler) UpdateQuickMessage(ctx context.Context, in *MasterUpdateQuickMessageRequest) (*MasterCodeOutput, error) {
	code, err := h.admin.UpdateQuickMessage(ctx, in.key, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}

// DeleteQuickMessage is DELETE /api/master/quick-messages/{code}: access `master`.
func (h *Handler) DeleteQuickMessage(ctx context.Context, in *MasterDeleteByCodeRequest) (*MasterCodeOutput, error) {
	code, err := h.admin.RemoveQuickMessage(ctx, sitestate.From(ctx).Profile, in.key, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}
