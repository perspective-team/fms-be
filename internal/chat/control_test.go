package chat

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	dispatcherID = "dispatcher"
	fleetConvID  = "broadcast:F1"
)

// seedControl adds what the control room tests need on top of newEnv: a dispatcher user, more units (DT-102 and EX-01
// with a tablet, DT-103 inactive with a tablet, DT-104 without a tablet), fleet F1 (loader EX-01; DT-102 and the
// loader assigned, DT-103's assignment ended, DT-101 not assigned) and the conversation of F1.
func seedControl(t *testing.T, e env) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('dispatcher', 'Rizky', 'dispatcher', 'x')`,
		`UPDATE unit SET devices = '{"tablet": "TAB-DT101"}' WHERE id = 'DT-101'`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M2', 'excavator', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class, devices) VALUES ('DT-102', 'M1', 'dump_truck', '{"tablet": "TAB-DT102"}')`,
		`INSERT INTO unit (id, model_id, class, devices, is_active) VALUES ('DT-103', 'M1', 'dump_truck', '{"tablet": "TAB-DT103"}', false)`,
		`INSERT INTO unit (id, model_id, class, devices) VALUES ('DT-104', 'M1', 'dump_truck', '{"gps_imei": "1"}')`,
		`INSERT INTO unit (id, model_id, class, role, devices) VALUES ('EX-01', 'M2', 'excavator', 'loader', '{"tablet": "TAB-EX01"}')`,
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste')`,
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.90 -0.70, 116.901 -0.70, 116.901 -0.701, 116.90 -0.701, 116.90 -0.70))', 4326)))`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id) VALUES ('F1', 'Fleet 1', 'EX-01', 'OB', 'GF-LZ-01')`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-102', 'F1', '2026-12-01T00:00:00Z'), ('EX-01', 'F1', '2026-12-01T00:00:00Z')`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, ended_at) VALUES ('DT-103', 'F1', '2026-12-01T00:00:00Z', '2026-12-02T00:00:00Z')`,
		`INSERT INTO conversation (id, kind, fleet_id, title) VALUES ('` + fleetConvID + `', 'broadcast', 'F1', 'Fleet 1')`,
	} {
		if _, err := e.pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// uiAll collects every ui:* message (ui:events and the ui:unit:<id> channels) in arrival order.
func uiAll(t *testing.T, rdb *redis.Client) uiListener {
	t.Helper()
	ps := rdb.PSubscribe(t.Context(), "ui:*")
	t.Cleanup(func() { _ = ps.Close() })
	if _, err := ps.Receive(t.Context()); err != nil {
		t.Fatal(err)
	}
	return uiListener{ch: ps.Channel()}
}

// split returns the channels and the payloads of "channel payload" lines.
func split(msgs []string) (chans, payloads []string) {
	for _, m := range msgs {
		c, p, _ := strings.Cut(m, " ")
		chans, payloads = append(chans, c), append(payloads, p)
	}
	return chans, payloads
}

// Port of sendFromDispatcher (chat.service.ts:37).
func TestSendFromControl(t *testing.T) {
	e := newEnv(t)
	seedControl(t, e)
	ctx := t.Context()
	ui := listenUI(t, e.rdb)
	in := SendInput{Body: "Merapat ke ROM", QuickCode: ptr("Q02"), ClientID: ptr(clientA)}

	a, err := e.svc.SendFromControl(ctx, convID, in, dispatcherID)
	if err != nil {
		t.Fatal(err)
	}
	if a.SenderKind != KindDispatcher || a.SenderUserID == nil || *a.SenderUserID != dispatcherID || a.SenderUnitID != nil ||
		a.SenderName == nil || *a.SenderName != "Rizky" || a.QuickCode == nil || *a.QuickCode != "Q02" {
		t.Errorf("message = %+v", a)
	}
	payload := fmt.Sprintf(`{"type":"message","data":{"id":%d,"conversationId":"unit:DT-101","senderKind":"dispatcher","senderUserId":"dispatcher","senderUnitId":null,"senderName":"Rizky","body":"Merapat ke ROM","quickCode":"Q02","createdAt":%q,"readAt":null}}`, a.ID, simNow)
	want := []string{realtime.ChannelUIEvents + " " + payload, realtime.ChannelUIUnit(unitID) + " " + payload}
	if got := ui.drain(t); !reflect.DeepEqual(got, want) {
		t.Errorf("published\n got %v\nwant %v", got, want)
	}
	var meta string
	if err := e.pool.QueryRow(ctx, `SELECT meta::text FROM message WHERE id = $1`, a.ID).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if meta != `{"operatorId": null}` {
		t.Errorf("meta = %s", meta)
	}
}

// The same client id: the stored message and no second publish.
func TestSendFromControlResend(t *testing.T) {
	e := newEnv(t)
	seedControl(t, e)
	in := SendInput{Body: "Merapat ke ROM", ClientID: ptr(clientA)}
	a, err := e.svc.SendFromControl(t.Context(), convID, in, dispatcherID)
	if err != nil {
		t.Fatal(err)
	}
	ui := listenUI(t, e.rdb)
	b, err := e.svc.SendFromControl(t.Context(), convID, in, dispatcherID)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Errorf("resend = %+v, %v; want %+v", b, err, a)
	}
	if got := ui.drain(t); len(got) != 0 {
		t.Errorf("resend published %v", got)
	}
}

func TestSendFromControlRefusals(t *testing.T) {
	e := newEnv(t)
	seedControl(t, e)
	ui := listenUI(t, e.rdb)
	enCtx := i18n.WithLocale(t.Context(), i18n.LocaleEN)
	in := SendInput{Body: "x"}

	// A broadcast conversation goes through Broadcast: 400, before the existence check (F99 does not exist).
	for _, id := range []string{"broadcast:all", fleetConvID, "broadcast:F99"} {
		_, err := e.svc.SendFromControl(t.Context(), id, in, dispatcherID)
		if ae := appErr(t, err, apperr.CodeBadRequest); ae.Message != "Untuk semua unit atau satu fleet, pakai Broadcast." {
			t.Errorf("%s: message = %q", id, ae.Message)
		}
	}
	_, err := e.svc.SendFromControl(enCtx, "broadcast:all", in, dispatcherID)
	if ae := appErr(t, err, apperr.CodeBadRequest); ae.Message != "For all units or one fleet, use Broadcast." {
		t.Errorf("English message = %q", ae.Message)
	}

	_, err = e.svc.SendFromControl(t.Context(), "unit:ZZ-999", in, dispatcherID)
	if ae := appErr(t, err, apperr.CodeNotFound); ae.Message != "Percakapan tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("message = %q", ae.Message)
	}
	_, err = e.svc.SendFromControl(enCtx, "unit:ZZ-999", in, dispatcherID)
	if ae := appErr(t, err, apperr.CodeNotFound); ae.Message != "Conversation not found. Reload the page, then try again." {
		t.Errorf("English message = %q", ae.Message)
	}
	if got := ui.drain(t); len(got) != 0 {
		t.Errorf("published %v", got)
	}
}

// Broadcast to all: every active unit with a tablet, and what is published (ui:events first, then one channel per unit).
func TestBroadcastAll(t *testing.T) {
	e := newEnv(t)
	seedControl(t, e)
	ctx := t.Context()
	ui := uiAll(t, e.rdb)

	all, err := e.svc.Broadcast(ctx, BroadcastInput{SendInput: SendInput{Body: "Hujan, kurangi kecepatan"}, TargetID: "all"}, dispatcherID)
	if err != nil {
		t.Fatal(err)
	}
	// DT-101, DT-102 and EX-01 have a tablet and are active; DT-103 is inactive, DT-104 has no tablet.
	if all.Recipients != 3 || all.Message.ConversationID != "broadcast:all" || all.Message.SenderKind != KindDispatcher {
		t.Errorf("all = %+v", all)
	}
	chans, payloads := split(ui.drain(t))
	if len(chans) != 4 || chans[0] != realtime.ChannelUIEvents {
		t.Fatalf("channels %v, want ui:events then 3 unit channels", chans)
	}
	for _, p := range payloads { // the same bytes everywhere
		if p != payloads[0] {
			t.Errorf("payload differs: %s", p)
		}
	}
	units := chans[1:]
	slices.Sort(units) // the old queries have no ORDER BY
	if want := []string{"ui:unit:DT-101", "ui:unit:DT-102", "ui:unit:EX-01"}; !reflect.DeepEqual(units, want) {
		t.Errorf("unit channels %v, want %v", units, want)
	}
}

// Broadcast to one fleet: its open assignments plus its loader (the loader is both, counted once), not the ended DT-103,
// not DT-101.
func TestBroadcastFleet(t *testing.T) {
	e := newEnv(t)
	seedControl(t, e)
	ctx := t.Context()
	ui := uiAll(t, e.rdb)
	fl, err := e.svc.Broadcast(ctx, BroadcastInput{SendInput: SendInput{Body: "Fleet 1 pindah"}, TargetID: "F1"}, dispatcherID)
	if err != nil {
		t.Fatal(err)
	}
	if fl.Recipients != 2 || fl.Message.ConversationID != fleetConvID {
		t.Errorf("fleet = %+v", fl)
	}
	chans, _ := split(ui.drain(t))
	if len(chans) != 3 || chans[0] != realtime.ChannelUIEvents {
		t.Fatalf("fleet channels %v, want ui:events then 2 unit channels", chans)
	}
	units := chans[1:]
	slices.Sort(units)
	if want := []string{"ui:unit:DT-102", "ui:unit:EX-01"}; !reflect.DeepEqual(units, want) {
		t.Errorf("fleet unit channels %v, want %v", units, want)
	}

	// last_message_at of the channel moves to the clock.
	var last time.Time
	if err := e.pool.QueryRow(ctx, `SELECT last_message_at FROM conversation WHERE id = $1`, fleetConvID).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if !last.Equal(time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)) {
		t.Errorf("last_message_at = %v", last)
	}
}

func TestBroadcastIdempotentAndUnknownChannel(t *testing.T) {
	e := newEnv(t)
	seedControl(t, e)
	ui := uiAll(t, e.rdb)
	in := BroadcastInput{SendInput: SendInput{Body: "Istirahat", ClientID: ptr(clientA)}, TargetID: "all"}

	a, err := e.svc.Broadcast(t.Context(), in, dispatcherID)
	if err != nil {
		t.Fatal(err)
	}
	ui.drain(t)
	b, err := e.svc.Broadcast(t.Context(), in, dispatcherID)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Errorf("resend = %+v, %v; want %+v", b, err, a)
	}
	if got := ui.drain(t); len(got) != 0 {
		t.Errorf("resend published %v", got)
	}

	// F9 has no conversation: 404 before anything is stored or sent.
	_, err = e.svc.Broadcast(t.Context(), BroadcastInput{SendInput: SendInput{Body: "x"}, TargetID: "F9"}, dispatcherID)
	if ae := appErr(t, err, apperr.CodeNotFound); ae.Message != "Kanal broadcast tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("message = %q", ae.Message)
	}
	_, err = e.svc.Broadcast(i18n.WithLocale(t.Context(), i18n.LocaleEN), BroadcastInput{SendInput: SendInput{Body: "x"}, TargetID: "F9"}, dispatcherID)
	if ae := appErr(t, err, apperr.CodeNotFound); ae.Message != "Broadcast channel not found. Reload the page, then try again." {
		t.Errorf("English message = %q", ae.Message)
	}
	if got := ui.drain(t); len(got) != 0 {
		t.Errorf("published %v", got)
	}
}

// The dispatcher reads the operator's messages: only the other side's unread ones, and the event names the reader.
func TestReadMarksForControl(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.pool.Exec(ctx, `INSERT INTO message (conversation_id, sender_kind, body, created_at) VALUES
		($1, 'operator', 'Siap', '2026-12-05T01:00:00Z'), ($1, 'dispatcher', 'Merapat', '2026-12-05T01:01:00Z')`, convID); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM message WHERE sender_kind = 'operator'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	ui := listenUI(t, e.rdb)

	res, err := e.svc.Read(ctx, convID, KindDispatcher)
	if err != nil || res.Read != 1 {
		t.Fatalf("read = %+v, %v; want 1", res, err)
	}
	payload := fmt.Sprintf(`{"type":"message","data":{"kind":"read","conversationId":"unit:DT-101","ids":[%d],"readAt":%q,"reader":"dispatcher"}}`, id, simNow)
	want := []string{realtime.ChannelUIEvents + " " + payload, realtime.ChannelUIUnit(unitID) + " " + payload}
	if got := ui.drain(t); !reflect.DeepEqual(got, want) {
		t.Errorf("published\n got %v\nwant %v", got, want)
	}
	// The dispatcher's own message stays unread (for the tablet).
	var unread int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM message WHERE sender_kind = 'dispatcher' AND read_at IS NULL`).Scan(&unread); err != nil || unread != 1 {
		t.Errorf("dispatcher messages unread = %d, %v; want 1", unread, err)
	}
	if res, err = e.svc.Read(ctx, convID, KindDispatcher); err != nil || res.Read != 0 {
		t.Errorf("second read = %+v, %v; want 0", res, err)
	}
	// An unknown conversation is not an error in the old read: {read: 0}.
	if res, err = e.svc.Read(ctx, "unit:ZZ-999", KindDispatcher); err != nil || res.Read != 0 {
		t.Errorf("unknown read = %+v, %v; want 0", res, err)
	}
}

// conversationRows seeds conversations with messages and returns what Conversations gives.
func conversationRows(t *testing.T) []ConversationDTO {
	t.Helper()
	e := newEnv(t)
	seedControl(t, e)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO conversation (id, kind, unit_id, title) VALUES ('unit:DT-102', 'unit', 'DT-102', 'DT-102'), ('unit:DT-104', 'unit', 'DT-104', 'DT-104'), ('unit:EX-01', 'unit', 'EX-01', 'EX-01')`,
		// unit:DT-101 (older, its operator message read), unit:DT-102 (newer, two unread operator messages, the last from the dispatcher)
		`INSERT INTO message (conversation_id, sender_kind, body, created_at) VALUES
		  ('unit:DT-101', 'operator', 'a', '2026-12-05T01:00:00Z'),
		  ('unit:DT-102', 'operator', 'b', '2026-12-05T01:10:00Z'), ('unit:DT-102', 'operator', 'c', '2026-12-05T01:11:00Z'),
		  ('unit:DT-102', 'dispatcher', 'd', '2026-12-05T01:12:00Z'),
		  ('broadcast:F1', 'dispatcher', 'e', '2026-12-05T00:30:00Z')`,
		`UPDATE message SET read_at = '2026-12-05T01:20:00Z' WHERE body = 'a'`,
		`UPDATE conversation SET last_message_at = '2026-12-05T01:00:00Z' WHERE id = 'unit:DT-101'`,
		`UPDATE conversation SET last_message_at = '2026-12-05T01:12:00Z' WHERE id = 'unit:DT-102'`,
		`UPDATE conversation SET last_message_at = '2026-12-05T00:30:00Z' WHERE id = 'broadcast:F1'`,
	} {
		if _, err := e.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	rows, err := e.svc.Conversations(ctx, auth.ControlUser{UserID: dispatcherID, Role: "dispatcher"})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// Broadcast channels first, then the latest message first (no message last), then the id.
func TestConversationsOrder(t *testing.T) {
	rows := conversationRows(t)
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	// Broadcast first (F1 has a message, all has none: nulls last), then units by last message, then no message by id.
	if want := []string{"broadcast:F1", "broadcast:all", "unit:DT-102", "unit:DT-101", "unit:DT-104", "unit:EX-01"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("order %v, want %v", ids, want)
	}
}

// The last message, the unread count (operator messages only) and the null columns of a conversation without messages.
func TestConversationsFields(t *testing.T) {
	at := func(h, m int) *jsjson.Time {
		v := jsjson.Time(time.Date(2026, 12, 5, h, m, 0, 0, time.UTC))
		return &v
	}
	want := map[string]ConversationDTO{
		// two unread operator messages, the last message is the dispatcher's
		"unit:DT-102": {ID: "unit:DT-102", Kind: "unit", UnitID: ptr("DT-102"), Title: "DT-102", LastMessageAt: at(1, 12), LastBody: ptr("d"), LastSenderKind: ptr(KindDispatcher), Unread: 2},
		// its only operator message is read
		"unit:DT-101": {ID: "unit:DT-101", Kind: "unit", UnitID: ptr("DT-101"), Title: "DT-101", LastMessageAt: at(1, 0), LastBody: ptr("a"), LastSenderKind: ptr(KindOperator)},
		// no message: null last message columns
		"unit:DT-104":  {ID: "unit:DT-104", Kind: "unit", UnitID: ptr("DT-104"), Title: "DT-104"},
		"broadcast:F1": {ID: "broadcast:F1", Kind: "broadcast", FleetID: ptr("F1"), Title: "Fleet 1", LastMessageAt: at(0, 30), LastBody: ptr("e"), LastSenderKind: ptr(KindDispatcher)},
	}
	for _, r := range conversationRows(t) {
		if w, ok := want[r.ID]; ok && !sameJSON(t, r, w) { // JSON: the DB time carries its own location
			t.Errorf("%s = %+v\nwant %+v", r.ID, r, w)
		}
	}
}

func TestMessagesControl(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for i := range 105 {
		if _, err := e.pool.Exec(ctx, `INSERT INTO message (conversation_id, sender_kind, body, created_at) VALUES ($1, 'dispatcher', $2, $3)`,
			convID, fmt.Sprintf("m%d", i), time.Date(2026, 12, 5, 0, 0, i, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.svc.Messages(ctx, convID)
	if err != nil || len(got) != 100 || got[0].Body != "m5" || got[99].Body != "m104" {
		t.Errorf("messages = %d rows, %v; want the latest 100, oldest first (m5..m104)", len(got), err)
	}
	if empty, err := e.svc.Messages(ctx, "broadcast:all"); err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty = %#v, %v; want []", empty, err)
	}
	_, err = e.svc.Messages(ctx, "unit:ZZ-999")
	_ = appErr(t, err, apperr.CodeNotFound)
}

func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	x, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(x) == string(y)
}
