package apperr

import (
	"bytes"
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
	// Extra holds extra keys of the error object, written in order before code and message like the old
	// `{ ...extra, code, message }` (A:server/http.ts fail), e.g. PARTS_MISSING "missing", OUT_OF_REGION "suggestedEpsg".
	Extra []Field
}

// Field is one extra key of the error object. Value is encoded with encoding/json (no HTML escaping), so keep it
// to ints, strings, slices of them, or a nil pointer for null.
type Field struct {
	Key   string
	Value any
}

// New builds an Error. err may be nil.
func New(code Code, message string, err error) *Error {
	return &Error{Code: code, Message: message, Err: err}
}

// With appends an extra field and returns e, e.g. apperr.New(CodePartsMissing, msg, nil).With("missing", []int{2, 3}).
func (e *Error) With(key string, value any) *Error {
	e.Extra = append(e.Extra, Field{Key: key, Value: value})
	return e
}

func (e *Error) Error() string { return e.Message }

func (e *Error) Unwrap() error { return e.Err }

// GetStatus makes Error a huma.StatusError.
func (e *Error) GetStatus() int { return Status(e.Code) }

type body struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
}

// MarshalJSON produces the error contract {"error":{"code","message"}}. No HTML escaping: JSON.stringify writes
// "<=" as is (zod's "Terlalu besar: ... <=64 karakter").
// Writers must call MarshalJSON directly: json.Marshal(e) would compact the result with HTML escaping again.
func (e *Error) MarshalJSON() ([]byte, error) {
	// encoding/json directly: depguard keeps apperr a leaf (i18n only), so not jsjson. shortcut: U+2028/U+2029
	// stay escaped (JSON.stringify writes them raw); no message has them.
	if len(e.Extra) == 0 {
		return encode(struct {
			Error body `json:"error"`
		}{body{e.Code, e.Message}})
	}
	// {"error":{<extra...>,"code":..,"message":..}}: the body object without its "{" follows the extras
	out := []byte(`{"error":{`)
	for _, f := range e.Extra {
		k, err := encode(f.Key)
		if err != nil {
			return nil, err
		}
		v, err := encode(f.Value)
		if err != nil {
			return nil, err
		}
		out = append(append(append(append(out, k...), ':'), v...), ',')
	}
	b, err := encode(body{e.Code, e.Message})
	if err != nil {
		return nil, err
	}
	return append(append(out, b[1:]...), '}'), nil
}

// encode is json.Marshal without HTML escaping and without the encoder's trailing newline.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Internal is 500 with the fixed text in the language of the request; err is only logged.
func Internal(ctx context.Context, err error) *Error {
	return New(CodeInternal, i18n.Tr(ctx, InternalMessage), err)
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
