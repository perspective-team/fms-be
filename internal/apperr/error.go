package apperr

import (
	"context"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
)

// InternalMessage is sent for every unexpected failure. It is never translated, like the old backend.
const InternalMessage = "Terjadi kesalahan di server. Coba lagi sebentar lagi, kalau masih gagal hubungi admin."

// Error is a business error with a code and a ready-to-show message. It is also a Huma StatusError,
// so a handler can return it directly. Err is the internal cause and never reaches the client.
type Error struct {
	Code    Code
	Message string
	Err     error
}

// New builds an Error. err may be nil.
func New(code Code, message string, err error) *Error {
	return &Error{Code: code, Message: message, Err: err}
}

func (e *Error) Error() string { return e.Message }

func (e *Error) Unwrap() error { return e.Err }

// GetStatus makes Error a huma.StatusError.
func (e *Error) GetStatus() int { return Status(e.Code) }

type body struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
}

// MarshalJSON produces the error contract {"error":{"code","message"}}.
func (e *Error) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Error body `json:"error"`
	}{body{e.Code, e.Message}})
}

// Schema describes the wire format in OpenAPI (Huma reads it instead of the Go struct).
func (*Error) Schema(_ huma.Registry) *huma.Schema {
	return &huma.Schema{
		Type: huma.TypeObject,
		Properties: map[string]*huma.Schema{"error": {
			Type: huma.TypeObject,
			Properties: map[string]*huma.Schema{
				"code":    {Type: huma.TypeString},
				"message": {Type: huma.TypeString},
			},
			Required: []string{"code", "message"},
		}},
		Required: []string{"error"},
	}
}

// Unauthorized is the 401 for a missing or expired session.
func Unauthorized(ctx context.Context) *Error {
	return New(CodeUnauthorized, i18n.Tr(ctx, "Sesi berakhir. Silakan masuk lagi."), nil)
}

// Forbidden is the 403 for a role without access.
func Forbidden(ctx context.Context) *Error {
	return New(CodeForbidden, i18n.Tr(ctx, "Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."), nil)
}

// NotFound is the 404 for a missing record; what names it (for example "Unit").
func NotFound(ctx context.Context, what string) *Error {
	return New(CodeNotFound, i18n.Tr(ctx, "{0} tidak ditemukan. Muat ulang halaman lalu coba lagi.", what), nil)
}

// BadRequest is the 400 with a caller-supplied (already translated) message.
func BadRequest(msg string) *Error { return New(CodeBadRequest, msg, nil) }

// Conflict is the 409 with a caller-supplied (already translated) message.
func Conflict(msg string) *Error { return New(CodeConflict, msg, nil) }
