package chat

import (
	"encoding/json"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// maxBodyLen is `.max(500)` of the message body; zod 4 counts code points (jsstr.CodePoints).
const maxBodyLen = 500

// SendInput is sendMessageSchema (M:chat/chat.schema.ts:16), the body of a message. quickCode and clientId are checked by
// their patterns (Huma tags). The body cannot be: zod trims first and then checks 1 to 500 characters and no braces, with
// its own message for each, so Resolve does that (Huma runs it after parsing). A resolver error is reported like the old
// first zod issue: `(body)` and the message in the request language.
type SendInput struct {
	// Body is required, but not to Huma: a missing key is zod's invalid_type ("diharapkan string"), which Resolve says.
	Body string `json:"body" required:"false" doc:"Required. Message text. Trimmed; 1 to 500 characters; no { or }."`
	// QuickCode is the code of the quick message the text came from; a typed message has none.
	QuickCode *string `json:"quickCode,omitempty" nullable:"true" pattern:"^[A-Z]{1,2}\\d{2}$" doc:"Quick message code, for example Q01."`
	// ClientID makes a resend the same message: the same id is stored and published once.
	ClientID *string `json:"clientId,omitempty" pattern:"^[\\w-]{8,64}$" doc:"Idempotency key made once per message by the client."`

	bodyMissing bool
}

// UnmarshalJSON decodes the fields and notes a missing body key (zod tells it from an empty body).
func (in *SendInput) UnmarshalJSON(b []byte) error {
	type fields SendInput // no methods, so no recursion
	var f struct {
		fields
		Body *string `json:"body"` // shallower, so it wins over fields.Body
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	*in = SendInput(f.fields)
	in.bodyMissing = f.Body == nil
	if f.Body != nil {
		in.Body = *f.Body
	}
	return nil
}

// Resolve trims the body and applies the three body rules, in the order of the zod checks (the first failure wins).
func (in *SendInput) Resolve(ctx huma.Context) []error {
	if in.bodyMissing {
		return []error{&huma.ErrorDetail{Location: "body.body", Message: i18n.Tr(ctx.Context(), "Input tidak valid: diharapkan string, diterima undefined")}}
	}
	in.Body = jsstr.Trim(in.Body)
	var msg string
	switch {
	case in.Body == "":
		msg = "Pesan masih kosong"
	case jsstr.CodePoints(in.Body) > maxBodyLen:
		msg = "Pesan terlalu panjang, maksimal 500 karakter"
	case strings.ContainsAny(in.Body, "{}"):
		msg = "Masih ada isian template yang belum diganti, contoh {loader}"
	default:
		return nil
	}
	return []error{&huma.ErrorDetail{Location: "body.body", Message: i18n.Tr(ctx.Context(), msg), Value: in.Body}}
}
