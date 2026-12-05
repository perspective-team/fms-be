package chat

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
)

// maxBodyLen is `.max(500)` of the message body; zod counts code points.
const maxBodyLen = 500

// SendInput is sendMessageSchema (M:chat/chat.schema.ts:16), the body of a message. quickCode and clientId are checked by
// their patterns (Huma tags). The body cannot be: zod trims first and then checks 1 to 500 characters and no braces, with
// its own message for each, so Resolve does that (Huma runs it after parsing). A resolver error is reported like the old
// first zod issue: `(body)` and the message in the request language.
type SendInput struct {
	Body string `json:"body" doc:"Message text. Trimmed; 1 to 500 characters; no { or }."`
	// QuickCode is the code of the quick message the text came from; a typed message has none.
	QuickCode *string `json:"quickCode,omitempty" nullable:"true" pattern:"^[A-Z]{1,2}\\d{2}$" doc:"Quick message code, for example Q01."`
	// ClientID makes a resend the same message: the same id is stored and published once.
	ClientID *string `json:"clientId,omitempty" pattern:"^[\\w-]{8,64}$" doc:"Idempotency key made once per message by the client."`
}

// Resolve trims the body and applies the three body rules, in the order of the zod checks (the first failure wins).
func (in *SendInput) Resolve(ctx huma.Context) []error {
	in.Body = jsTrim(in.Body)
	var msg string
	switch {
	case in.Body == "":
		msg = "Pesan masih kosong"
	case utf8.RuneCountInString(in.Body) > maxBodyLen:
		msg = "Pesan terlalu panjang, maksimal 500 karakter"
	case strings.ContainsAny(in.Body, "{}"):
		msg = "Masih ada isian template yang belum diganti, contoh {loader}"
	default:
		return nil
	}
	return []error{&huma.ErrorDetail{Location: "body.body", Message: i18n.Tr(ctx.Context(), msg), Value: in.Body}}
}

// jsTrim is String.prototype.trim: the Unicode Zs spaces, tab, vertical tab, form feed, no-break space, BOM and the line
// terminators. strings.TrimSpace differs (it trims U+0085 and not the BOM).
func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

// Characters of JS WhiteSpace and LineTerminator that are not in Zs.
const (
	byteOrderMark      rune = 0xFEFF
	lineSeparator      rune = 0x2028
	paragraphSeparator rune = 0x2029
)

func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', byteOrderMark, lineSeparator, paragraphSeparator:
		return true
	}
	return unicode.Is(unicode.Zs, r)
}
