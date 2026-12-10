package operator

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// uploadMaxBytes is the body limit of the photo route (8 MiB). It is far above the 200 KiB photo rule on purpose: the
// old check answers 400 with its own text, where Huma's default limit would answer 413.
// shortcut: a body over 8 MiB still gets Huma's 413 (as BAD_REQUEST), where the old controller answered 400 "Foto lebih
// dari 200 KB" from the declared length; no browser sends that (the photo is shrunk to 256 px first).
const uploadMaxBytes = 8 << 20

const (
	photoPath = "/api/operators/{id}/photo"
	binary    = "binary"
)

// RegisterRoutes adds the Operator menu routes (A:app/api/operators). Each runs its auth middleware before the input is
// read, like the old requireAccess: list needs `operators` or `master`, a change needs `master`, the photo image any
// session.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"operators"}
	master := huma.Middlewares{auth.RequireAccess(store, access.KeyMaster)}
	huma.Register(api, huma.Operation{
		OperationID: "operators-list", Method: http.MethodGet, Path: "/api/operators", Tags: tags,
		Summary:     "Operator menu list",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyOperators, access.KeyMaster)},
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "operators-update", Method: http.MethodPatch, Path: "/api/operators/{id}", Tags: tags,
		Summary: "Change the name and NIK of an operator", Middlewares: master,
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "operators-photo", Method: http.MethodGet, Path: photoPath, Tags: tags,
		Summary:     "Operator photo (image, cached for a day)",
		Middlewares: huma.Middlewares{auth.RequireAccess(store)},
	}, h.Photo)
	image := &huma.Schema{Type: "string", Format: binary}
	huma.Register(api, huma.Operation{
		OperationID: "operators-photo-put", Method: http.MethodPut, Path: photoPath, Tags: tags,
		Summary: "Upload the operator photo (raw image body, JPEG, PNG or WebP up to 200 KB)", Middlewares: master,
		MaxBodyBytes: uploadMaxBytes,
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{
			"image/jpeg": {Schema: image},
			"image/png":  {Schema: image},
			"image/webp": {Schema: image},
		}},
	}, h.PutPhoto)
	// Huma marks every RawBody required and then answers an empty body with its own 400. The old controller read the
	// empty file and answered "File foto kosong", so the flag is cleared (the operation is shared with the handler).
	api.OpenAPI().Paths[photoPath].Put.RequestBody.Required = false
	huma.Register(api, huma.Operation{
		OperationID: "operators-photo-delete", Method: http.MethodDelete, Path: photoPath, Tags: tags,
		Summary: "Remove the operator photo (back to the initials)", Middlewares: master,
	}, h.DeletePhoto)
}
