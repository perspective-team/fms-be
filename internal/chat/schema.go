package chat

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

const (
	// maxBodyLen is `.max(500)` of the message body; zod 4 counts code points (jsstr.CodePoints).
	maxBodyLen = 500
	// fleetTargetPattern is the fleet branch of the broadcast target (`z.string().regex(/^F\d{1,3}$/)`).
	fleetTargetPattern = `^F\d{1,3}$`
)

var (
	// conversationIDRe is conversationIdSchema (chat.schema.ts:4): `unit:` plus UNIT_ID_RE (S:domain-enums.ts:52), or
	// `broadcast:` plus `all` or a fleet id. Go's `$` matches only at the end of the text, like JS without the m flag.
	conversationIDRe = regexp.MustCompile(`^(unit:[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}|broadcast:(all|F\d{1,3}))$`)
	fleetTargetRe    = regexp.MustCompile(fleetTargetPattern)
)

// ValidConversationID reports whether id is a conversation id the old route accepted (the rest is 400 "Percakapan
// tidak dikenal").
func ValidConversationID(id string) bool { return conversationIDRe.MatchString(id) }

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

// BroadcastInput is broadcastSchema (chat.schema.ts:31): sendMessageSchema plus `target`, `all` or a fleet id like F1.
// zod reads target last, so Resolve checks it after the body rules. target is `any` for Huma, because for a value that
// is not a string zod's union says "Input tidak valid" (not "expected string"); TargetID is the accepted value.
type BroadcastInput struct {
	SendInput
	Target   any    `json:"target" required:"false" doc:"Required string: all, or a fleet id (F and 1 to 3 digits, such as F1)."`
	TargetID string `json:"-"`
}

// UnmarshalJSON decodes the message fields (SendInput) and the raw target.
func (in *BroadcastInput) UnmarshalJSON(b []byte) error {
	if err := in.SendInput.UnmarshalJSON(b); err != nil {
		return err
	}
	var t struct {
		Target any `json:"target"`
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return err
	}
	in.Target = t.Target
	return nil
}

// Resolve applies the message rules, then the target: a string that is not `all` and not F plus 1 to 3 digits gets the
// regex issue (zod's union reports the last branch's issue for a string), anything else gets invalid_union.
func (in *BroadcastInput) Resolve(ctx huma.Context) []error {
	if errs := in.SendInput.Resolve(ctx); errs != nil {
		return errs
	}
	s, isString := in.Target.(string)
	switch {
	case isString && (s == allTarget || fleetTargetRe.MatchString(s)):
		in.TargetID = s
		return nil
	case isString: // httpx words this as zod's invalid_format
		return []error{&huma.ErrorDetail{Location: "body.target", Message: "expected string to match pattern " + fleetTargetPattern, Value: s}}
	}
	msg := "Input tidak valid"
	if i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN {
		msg = "Invalid input"
	}
	return []error{&huma.ErrorDetail{Location: "body.target", Message: msg, Value: in.Target}}
}
