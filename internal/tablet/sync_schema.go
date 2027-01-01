package tablet

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// TabletSyncPayload is the content of a waiting item; the fields used depend on `kind`.
type TabletSyncPayload struct {
	Status       *string `json:"status,omitempty" doc:"kind status: the new status, not offline or breakdown."`
	ReasonCode   *string `json:"reasonCode,omitempty" nullable:"true" doc:"kind status: required, may be null."`
	CategoryCode *string `json:"categoryCode,omitempty" doc:"kind breakdown: required, for example B01."`
	Note         *string `json:"note,omitempty" doc:"kind breakdown: optional, at most 500 characters."`
	Body         *string `json:"body,omitempty" doc:"kind message: required, the text of the quick message."`
	QuickCode    *string `json:"quickCode,omitempty" doc:"kind message: required, only quick messages can wait."`
}

// TabletSyncItem is one tap that waited for the network.
type TabletSyncItem struct {
	ClientID  *string            `json:"clientId,omitempty" doc:"Required. Id made at the tap, ^[\\w-]{8,64}$; a resend with it is applied once."`
	SessionID *float64           `json:"sessionId,omitempty" doc:"Required. session.id of the state when the operator tapped."`
	UnitID    *string            `json:"unitId,omitempty" doc:"Required. Unit code."`
	At        *string            `json:"at,omitempty" doc:"Required. When the operator tapped (site clock of the tablet), ISO datetime with offset."`
	Kind      *string            `json:"kind,omitempty" doc:"Required. status, breakdown or message."`
	Payload   *TabletSyncPayload `json:"payload,omitempty" doc:"Required. The body of the direct call without clientId."`
}

// TabletSyncBody is syncSchema. Only the length of the list and each clientId fail the whole call; any other fault of an
// item is its own `rejected` result.
type TabletSyncBody struct {
	Items []TabletSyncItem `json:"items,omitempty" doc:"Required. 1 to 100 items."`
}

// SyncInput is POST /api/tablet/sync, read raw: one broken item must not refuse the others.
type SyncInput struct {
	RawBody []byte
	items   []syncRaw
}

// TabletSyncResultDTO is the outcome of one item.
type TabletSyncResultDTO struct {
	ClientID string  `json:"clientId"`
	Outcome  string  `json:"outcome" enum:"applied,recorded,rejected" doc:"applied: in force; recorded: kept as a record only; rejected: not accepted. All three are final: drop the item."`
	Code     *string `json:"code"`
	Message  *string `json:"message" doc:"What to show the operator, or null."`
}

// TabletSyncDTO holds the results. An item without a result failed on the server: keep it and send it again.
type TabletSyncDTO struct {
	Results []TabletSyncResultDTO `json:"results"`
}

// SyncOutput is `ok({ results })`.
type SyncOutput struct {
	Body struct {
		Data TabletSyncDTO `json:"data"`
	}
}

// Kinds of a waiting item.
const (
	syncStatus    = "status"
	syncBreakdown = "breakdown"
	syncMessage   = "message"
)

const (
	clientIDPattern = `^[\w-]{8,64}$`
	maxSyncItems    = 100
	maxMessageLen   = 500
)

// Patterns of syncItemSchema.
var (
	clientIDRe  = regexp.MustCompile(clientIDPattern)
	reasonRe    = regexp.MustCompile(`^[SDMFRP]\d{2}$`)
	categoryRe  = regexp.MustCompile(`^B\d{2}$`)
	quickCodeRe = regexp.MustCompile(`^[A-Z]{1,2}\d{2}$`)
)

// syncRaw is an item of a valid syncSchema body: only its clientId is checked.
type syncRaw struct {
	clientID string
	fields   map[string]any
}

// Resolve is parseJson(req, syncSchema): the list, then the clientId of every item, then the length of the list.
func (r *SyncInput) Resolve(ctx huma.Context) []error {
	c := ctx.Context()
	var v any
	if json.Unmarshal(r.RawBody, &v) != nil {
		return []error{apperr.BadRequest(i18n.Tr(c, "Body permintaan bukan JSON yang valid."))}
	}
	o, isObject := v.(map[string]any)
	if !isObject {
		return zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(c, zodx.Body, "")
	}
	raw, sent := o["items"]
	list, isList := raw.([]any)
	if !isList {
		return zodx.InvalidType("array", zodx.Received(raw, sent)).At(c, zodx.Body, "items")
	}
	for i, x := range list {
		path := "items." + strconv.Itoa(i)
		item, isObject := x.(map[string]any)
		if !isObject {
			return zodx.InvalidType(zodx.TypeObject, zodx.JSType(x)).At(c, zodx.Body, path)
		}
		id, sent := item["clientId"]
		s, isString := id.(string)
		switch {
		case !isString:
			return zodx.InvalidType(zodx.TypeString, zodx.Received(id, sent)).At(c, zodx.Body, path+".clientId")
		case !clientIDRe.MatchString(s):
			return zodx.Pattern(clientIDPattern).At(c, zodx.Body, path+".clientId")
		}
		r.items = append(r.items, syncRaw{clientID: s, fields: item})
	}
	switch {
	case len(list) == 0:
		return []error{&huma.ErrorDetail{Location: itemsPath, Message: "expected array length >= 1"}}
	case len(list) > maxSyncItems:
		return []error{&huma.ErrorDetail{Location: itemsPath, Message: "expected array length <= " + strconv.Itoa(maxSyncItems)}}
	}
	return nil
}

// syncItem is one valid item. The JSON of the payload struct of its kind is what tablet_sync keeps.
type syncItem struct {
	clientID  string
	kind      string
	sessionID int64
	unitID    string
	at        time.Time

	status    syncStatusPayload
	breakdown syncBreakdownPayload
	message   syncMessagePayload
}

type syncStatusPayload struct {
	Status     string  `json:"status"`
	ReasonCode *string `json:"reasonCode"`
}

type syncBreakdownPayload struct {
	CategoryCode string  `json:"categoryCode"`
	Note         *string `json:"note,omitempty"`
}

type syncMessagePayload struct {
	Body      string `json:"body"`
	QuickCode string `json:"quickCode"`
}

func (it syncItem) payload() any {
	switch it.kind {
	case syncStatus:
		return it.status
	case syncBreakdown:
		return it.breakdown
	}
	return it.message
}

// parseSyncItem is syncItemSchema.safeParse. ok false: the item is refused as a whole, so no issue text is made.
func parseSyncItem(r syncRaw) (it syncItem, ok bool) {
	it.clientID = r.clientID
	sid, _ := r.fields["sessionId"].(float64)
	if sid <= 0 || sid != math.Trunc(sid) || sid > zodx.MaxSafeInt {
		return it, false
	}
	it.sessionID = int64(sid)
	it.unitID, _ = r.fields["unitId"].(string)
	if !unitIDRe.MatchString(it.unitID) {
		return it, false
	}
	at, _ := r.fields["at"].(string)
	if it.at, ok = breakdown.ParseDateTime(at); !ok {
		return it, false
	}
	it.at = it.at.Truncate(time.Millisecond) // JS Date
	p, isObject := r.fields["payload"].(map[string]any)
	if !isObject {
		return it, false
	}
	it.kind, _ = r.fields["kind"].(string)
	switch it.kind {
	case syncStatus:
		it.status, ok = parseSyncStatus(p)
	case syncBreakdown:
		it.breakdown, ok = parseSyncBreakdown(p)
	case syncMessage:
		it.message, ok = parseSyncMessage(p)
	default:
		return it, false
	}
	return it, ok
}

// parseSyncStatus is statusSchema: reasonCode may be null but must be there.
func parseSyncStatus(p map[string]any) (out syncStatusPayload, ok bool) {
	out.Status, _ = p["status"].(string)
	if out.Status == string(mining.StatusOffline) || out.Status == string(mining.StatusBreakdown) ||
		!slices.Contains(strings.Split(unitStatusEnum, ","), out.Status) {
		return out, false
	}
	raw, sent := p["reasonCode"]
	if !sent || raw == nil {
		return out, sent
	}
	code, _ := raw.(string)
	out.ReasonCode = &code
	return out, reasonRe.MatchString(code)
}

func parseSyncBreakdown(p map[string]any) (out syncBreakdownPayload, ok bool) {
	out.CategoryCode, _ = p["categoryCode"].(string)
	if !categoryRe.MatchString(out.CategoryCode) {
		return out, false
	}
	raw, sent := p["note"]
	if !sent {
		return out, true
	}
	note, isString := raw.(string)
	return syncBreakdownPayload{out.CategoryCode, &note}, isString && trimMax(&note, "note", maxBdNoteLen) == nil
}

// parseSyncMessage is sendMessageSchema with a required quick code: typed text needs a speed the server is sure of.
func parseSyncMessage(p map[string]any) (out syncMessagePayload, ok bool) {
	out.Body, _ = p["body"].(string)
	out.Body = jsstr.Trim(out.Body)
	out.QuickCode, _ = p["quickCode"].(string)
	return out, out.Body != "" && jsstr.CodePoints(out.Body) <= maxMessageLen && !strings.ContainsAny(out.Body, "{}") &&
		quickCodeRe.MatchString(out.QuickCode)
}
