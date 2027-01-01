package chat

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	simNow  = "2026-12-05T02:00:00.000Z"
	unitID  = "DT-101"
	convID  = "unit:" + unitID
	opID    = "OPR-1"
	clientA = "abcdef0123456789"
)

type env struct {
	svc  *Service
	pool *pgxpool.Pool
	rdb  *redis.Client
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('` + unitID + `', 'M1', 'dump_truck')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('` + opID + `', 'Budi', 'A', 'operator')`,
		`INSERT INTO conversation (id, kind, unit_id, title) VALUES ('` + convID + `', 'unit', '` + unitID + `', '` + unitID + `')`,
		`INSERT INTO conversation (id, kind, title) VALUES ('broadcast:all', 'broadcast', 'Semua unit')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	rdb.Del(ctx, realtime.KeySimClock)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), realtime.KeySimClock) })
	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", simNow).Err(); err != nil {
		t.Fatal(err)
	}
	return env{svc: NewService(pool, rdb), pool: pool, rdb: rdb}
}

// uiListener collects what is published on ui:events and ui:unit:DT-101.
type uiListener struct{ ch <-chan *redis.Message }

func listenUI(t *testing.T, rdb *redis.Client) uiListener {
	t.Helper()
	ps := rdb.Subscribe(t.Context(), realtime.ChannelUIEvents, realtime.ChannelUIUnit(unitID))
	t.Cleanup(func() { _ = ps.Close() })
	for range 2 { // one confirmation per channel
		if _, err := ps.Receive(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	// Channel() keeps one reader goroutine; ReceiveMessage with a deadline would drop the connection when it expires.
	return uiListener{ch: ps.Channel()}
}

// drain returns "channel payload" for every message that arrives until 300 ms pass without one.
func (l uiListener) drain(t *testing.T) []string {
	t.Helper()
	var out []string
	for {
		select {
		case m := <-l.ch:
			out = append(out, m.Channel+" "+m.Payload)
		case <-time.After(300 * time.Millisecond):
			return out
		}
	}
}

func appErr(t *testing.T, err error, code apperr.Code) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want apperr %s", err, code)
	}
	return ae
}

func ptr[T any](v T) *T { return &v }

// Port of chat.repository.test.ts (the same client id is the same message) plus the publish rule of sendFromOperator:
// only a created message goes to ui:events and ui:unit:<id>, with the same bytes.
func TestSendFromOperatorIdempotentClientID(t *testing.T) {
	e := newEnv(t)
	ui := listenUI(t, e.rdb)
	in := SendInput{Body: "Hujan, kurangi kecepatan", ClientID: ptr(clientA)}

	a, err := e.svc.SendFromOperator(t.Context(), unitID, opID, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.SendFromOperator(t.Context(), unitID, opID, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("same client id gave two messages: %+v and %+v", a, b)
	}

	payload := fmt.Sprintf(`{"type":"message","data":{"id":%d,"conversationId":"unit:DT-101","senderKind":"operator","senderUserId":null,"senderUnitId":"DT-101","senderName":"Budi","body":"Hujan, kurangi kecepatan","quickCode":null,"createdAt":%q,"readAt":null}}`, a.ID, simNow)
	want := []string{realtime.ChannelUIEvents + " " + payload, realtime.ChannelUIUnit(unitID) + " " + payload}
	if got := ui.drain(t); !reflect.DeepEqual(got, want) {
		t.Errorf("published\n got %v\nwant %v", got, want)
	}

	// Without a client id every call is a new message and is published.
	c, err := e.svc.SendFromOperator(t.Context(), unitID, opID, SendInput{Body: "x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.svc.SendFromOperator(t.Context(), unitID, opID, SendInput{Body: "x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == d.ID || c.ID == a.ID {
		t.Errorf("ids %d %d %d, want three different messages", a.ID, c.ID, d.ID)
	}
	if got := ui.drain(t); len(got) != 4 {
		t.Errorf("%d publishes for two new messages, want 4", len(got))
	}

	var last time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT last_message_at FROM conversation WHERE id = $1`, convID).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if got := jsjson.ISO(last); got != simNow {
		t.Errorf("last_message_at = %s, want %s", got, simNow)
	}
}

// A late message (the queue of a tablet) does not move the conversation back in the list.
func TestLastMessageAtNeverGoesBack(t *testing.T) {
	e := newEnv(t)
	const later = "2030-01-01T00:00:00.000Z"
	if _, err := e.pool.Exec(t.Context(), `UPDATE conversation SET last_message_at = $1::timestamptz WHERE id = $2`, later, convID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SendFromOperator(t.Context(), unitID, opID, SendInput{Body: "x"}, nil); err != nil {
		t.Fatal(err)
	}
	var last time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT last_message_at FROM conversation WHERE id = $1`, convID).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if got := jsjson.ISO(last); got != later {
		t.Errorf("last_message_at = %s, want %s", got, later)
	}
}

func TestSendFromOperatorStoresQuickCodeAndOperator(t *testing.T) {
	e := newEnv(t)
	m, err := e.svc.SendFromOperator(t.Context(), unitID, opID, SendInput{Body: "Siap, laksanakan", QuickCode: ptr("Q01")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.QuickCode == nil || *m.QuickCode != "Q01" || m.SenderName == nil || *m.SenderName != "Budi" || m.SenderKind != "operator" {
		t.Errorf("message = %+v", m)
	}
	var meta string
	if err := e.pool.QueryRow(t.Context(), `SELECT meta::text FROM message WHERE id = $1`, m.ID).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if meta != `{"operatorId": "OPR-1"}` {
		t.Errorf("meta = %s", meta)
	}
}

func TestSendFromOperatorUnknownConversation(t *testing.T) {
	e := newEnv(t)
	ui := listenUI(t, e.rdb)
	_, err := e.svc.SendFromOperator(t.Context(), "DT-999", opID, SendInput{Body: "x"}, nil)
	if ae := appErr(t, err, apperr.CodeNotFound); ae.Message != "Percakapan unit tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("message = %q", ae.Message)
	}
	_, err = e.svc.SendFromOperator(i18n.WithLocale(t.Context(), i18n.LocaleEN), "DT-999", opID, SendInput{Body: "x"}, nil)
	if ae := appErr(t, err, apperr.CodeNotFound); ae.Message != "Unit conversation not found. Reload the page, then try again." {
		t.Errorf("English message = %q", ae.Message)
	}
	if got := ui.drain(t); len(got) != 0 {
		t.Errorf("published %v", got)
	}
}

func TestReadPublishesOnlyWhenChanged(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.pool.Exec(ctx, `INSERT INTO message (conversation_id, sender_kind, body, created_at) VALUES ($1, 'dispatcher', 'Merapat', '2026-12-05T01:00:00Z'), ($1, 'operator', 'Siap', '2026-12-05T01:01:00Z')`, convID); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM message WHERE sender_kind = 'dispatcher'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	ui := listenUI(t, e.rdb)

	// The operator reads the dispatcher's message only; the operator's own message stays unread.
	res, err := e.svc.Read(ctx, convID, "operator")
	if err != nil {
		t.Fatal(err)
	}
	if res.Read != 1 {
		t.Errorf("read = %d, want 1", res.Read)
	}
	payload := fmt.Sprintf(`{"type":"message","data":{"kind":"read","conversationId":"unit:DT-101","ids":[%d],"readAt":%q,"reader":"operator"}}`, id, simNow)
	want := []string{realtime.ChannelUIEvents + " " + payload, realtime.ChannelUIUnit(unitID) + " " + payload}
	if got := ui.drain(t); !reflect.DeepEqual(got, want) {
		t.Errorf("published\n got %v\nwant %v", got, want)
	}

	// Nothing left to mark: {read:0} and no event.
	res, err = e.svc.Read(ctx, convID, "operator")
	if err != nil {
		t.Fatal(err)
	}
	if res.Read != 0 {
		t.Errorf("second read = %d, want 0", res.Read)
	}
	if got := ui.drain(t); len(got) != 0 {
		t.Errorf("published %v", got)
	}

	// The dispatcher side reads the operator's message.
	if res, err = e.svc.Read(ctx, convID, "dispatcher"); err != nil || res.Read != 1 {
		t.Errorf("dispatcher read = %+v, %v; want 1", res, err)
	}
}

// A broadcast conversation has no unit channel: the read event goes to ui:events only.
func TestReadBroadcastPublishesToUIEventsOnly(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.pool.Exec(ctx, `INSERT INTO message (conversation_id, sender_kind, body) VALUES ('broadcast:all', 'operator', 'halo')`); err != nil {
		t.Fatal(err)
	}
	ui := listenUI(t, e.rdb)
	if res, err := e.svc.Read(ctx, "broadcast:all", "dispatcher"); err != nil || res.Read != 1 {
		t.Fatalf("broadcast read = %+v, %v; want 1", res, err)
	}
	if got := ui.drain(t); len(got) != 1 || !strings.HasPrefix(got[0], realtime.ChannelUIEvents+" ") {
		t.Errorf("broadcast read published %v, want ui:events only", got)
	}
}

func TestListMessagesLatestAscending(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for i := range 5 {
		if _, err := e.pool.Exec(ctx, `INSERT INTO message (conversation_id, sender_kind, body, created_at) VALUES ($1, 'dispatcher', $2, $3)`,
			convID, fmt.Sprintf("m%d", i), time.Date(2026, 12, 5, 1, i, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.svc.ListMessages(ctx, convID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Body != "m2" || got[2].Body != "m4" {
		t.Errorf("messages = %+v, want m2..m4 ascending", got)
	}
	if empty, err := e.svc.ListMessages(ctx, "broadcast:all", 5); err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty list = %#v, %v; want a non-nil empty slice (JSON [])", empty, err)
	}
}

func TestMessageTypesCheckType(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[MessageDTO](), reflect.TypeFor[ReadResult](), reflect.TypeFor[readEvent]()} {
		jsjson.CheckType(t, typ)
	}
}
