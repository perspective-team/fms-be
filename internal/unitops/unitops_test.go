package unitops

// Cases ported from M:tablet/tablet-session.test.ts (holdUnit). The old test mocked publishOps and sendSim; here the
// real client writes to the slot Redis and a recorder keeps the XADD and PUBLISH lines in send order, so the payload
// bytes and the order across channels are asserted, which is what the parity harness compares.

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	dt    = "DT-101"
	actor = "OPR-1001"
	ts    = "2020-03-02T10:00:00.000Z"
)

var at = time.Date(2020, 3, 2, 10, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

func setup(t *testing.T) (*redis.Client, *redisrec.Recorder) {
	t.Helper()
	rdb := testenv.Redis(t)
	rdb.Del(t.Context(), "evt:ops")
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(t.Context()), "evt:ops") })
	return rdb, redisrec.Attach(rdb)
}

func lookup(id *int64, err error) OpenBreakdown {
	return func(context.Context, string) (*int64, error) { return id, err }
}

func checkLines(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

const (
	uiAssignment = `{"type":"order_updated","data":{"kind":"assignment","unitId":"DT-101"}}`
	uiOperator   = `{"type":"operator_changed","data":{"unitId":"DT-101","operatorId":null,"operatorName":null,"sessionId":null,"at":"` + ts + `"}}`
	opsHold      = `XADD evt:ops {"ts":"` + ts + `","actor":"OPR-1001","type":"operator_session","unitId":"DT-101","operatorId":null,"sessionId":null,"hold":true}`
	simHold      = `PUBLISH cmd:sim {"cmd":"tablet","unitId":"DT-101","attached":false,"hold":true}`
)

func TestHoldUnitWithoutBreakdown(t *testing.T) {
	rdb, rec := setup(t)
	err := HoldUnit(t.Context(), rdb, lookup(nil, nil), HoldParams{UnitID: dt, Actor: actor, At: at})
	if err != nil {
		t.Fatal(err)
	}
	// operator released first, then Standby S07, then the two notifications
	checkLines(t, rec.Lines(), []string{
		opsHold,
		simHold,
		`XADD evt:ops {"ts":"` + ts + `","actor":"OPR-1001","type":"status_set","unitId":"DT-101","status":"standby","reasonCode":"S07","source":"tablet"}`,
		`PUBLISH cmd:sim {"cmd":"set_status","unitId":"DT-101","status":"standby","reasonCode":"S07"}`,
		"PUBLISH ui:events " + uiAssignment,
		"PUBLISH ui:unit:DT-101 " + uiAssignment,
		"PUBLISH ui:events " + uiOperator,
	})
}

func TestHoldUnitKeepsStatusInBreakdown(t *testing.T) {
	rdb, rec := setup(t)
	err := HoldUnit(t.Context(), rdb, lookup(ptr(int64(9)), nil), HoldParams{UnitID: dt, Actor: actor, At: at})
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, rec.Lines(), []string{
		opsHold,
		simHold,
		"PUBLISH ui:events " + uiAssignment,
		"PUBLISH ui:unit:DT-101 " + uiAssignment,
		"PUBLISH ui:events " + uiOperator,
	})
}

func TestHoldUnitBreakdownLookupFails(t *testing.T) {
	rdb, rec := setup(t)
	boom := errors.New("db down")
	err := HoldUnit(t.Context(), rdb, lookup(nil, boom), HoldParams{UnitID: dt, Actor: actor, At: at})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the lookup error", err)
	}
	// like the old await: the first two publishes are out, nothing after the failed lookup
	checkLines(t, rec.Lines(), []string{opsHold, simHold})
}

func TestPublishTabletStatus(t *testing.T) {
	rdb, rec := setup(t)
	err := PublishTabletStatus(t.Context(), rdb, StatusChange{
		UnitID: dt, Actor: actor, At: at, StatusPair: mining.StatusPair{Status: mining.StatusOperating},
	})
	if err != nil {
		t.Fatal(err)
	}
	checkLines(t, rec.Lines(), []string{
		`XADD evt:ops {"ts":"` + ts + `","actor":"OPR-1001","type":"status_set","unitId":"DT-101","status":"operating","reasonCode":null,"source":"tablet"}`,
		`PUBLISH cmd:sim {"cmd":"set_status","unitId":"DT-101","status":"operating","reasonCode":null}`,
	})
}

func TestPublishTabletStatusRejectsBadEventWithValidation(t *testing.T) {
	rdb, rec := setup(t)
	for name, p := range map[string]StatusChange{
		"unknown status": {UnitID: dt, Actor: actor, At: at, StatusPair: mining.StatusPair{Status: "flying"}},
		"empty actor":    {UnitID: dt, Actor: "", At: at, StatusPair: mining.StatusPair{Status: mining.StatusStandby}},
	} {
		err := PublishTabletStatus(t.Context(), rdb, p)
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Code != apperr.CodeValidation {
			t.Errorf("%s: err = %v, want a VALIDATION apperr (400), not a plain error (500)", name, err)
		}
	}
	// nothing written: not the ops event, not the simulator command
	checkLines(t, rec.Lines(), nil)
}

func TestSendSimTabletLeavesHoldOutWhenNil(t *testing.T) {
	rdb, rec := setup(t)
	if err := SendSimTablet(t.Context(), rdb, dt, true, nil); err != nil {
		t.Fatal(err)
	}
	checkLines(t, rec.Lines(), []string{`PUBLISH cmd:sim {"cmd":"tablet","unitId":"DT-101","attached":true}`})
}

// SendSim is the old sendSim(cmd) for the control-room services (M:*, A:server/ops.ts:30): one PUBLISH on cmd:sim with
// the JSON of JS JSON.stringify (a NaN number is null, -0 is 0, the key order is the struct's).
func TestSendSimPayload(t *testing.T) {
	rdb, rec := setup(t)
	cmd := struct {
		Cmd    string      `json:"cmd"`
		UnitID string      `json:"unitId"`
		Speed  jsjson.Num  `json:"speed"`
		Gap    jsjson.Num  `json:"gap"`
		Node   *string     `json:"nodeId"`
		Extra  []string    `json:"extra"`
		When   jsjson.Time `json:"when"`
	}{Cmd: "go_to", UnitID: dt, Speed: jsjson.Num(math.Copysign(0, -1)), Gap: jsjson.Num(math.NaN()), Extra: []string{"a"}, When: jsjson.Time(at)}
	if err := SendSim(t.Context(), rdb, cmd); err != nil {
		t.Fatal(err)
	}
	checkLines(t, rec.Lines(), []string{
		`PUBLISH cmd:sim {"cmd":"go_to","unitId":"DT-101","speed":0,"gap":null,"nodeId":null,"extra":["a"],"when":"` + ts + `"}`,
	})
}

// Old cancelAssign (M:dispatch/dispatch.service.ts): sendSim({cmd:'cancel_order', unitId, orderId}).
func TestSendSimCancelOrder(t *testing.T) {
	rdb, rec := setup(t)
	if err := SendSimCancelOrder(t.Context(), rdb, dt, 42); err != nil {
		t.Fatal(err)
	}
	checkLines(t, rec.Lines(), []string{`PUBLISH cmd:sim {"cmd":"cancel_order","unitId":"DT-101","orderId":42}`})
}

func TestSendSimUnencodable(t *testing.T) {
	rdb, rec := setup(t)
	if err := SendSim(t.Context(), rdb, make(chan int)); err == nil {
		t.Fatal("a command that cannot be encoded was sent")
	}
	checkLines(t, rec.Lines(), nil)
}

func TestNotifyOperatorChangedWithOperator(t *testing.T) {
	rdb, rec := setup(t)
	err := NotifyOperatorChanged(t.Context(), rdb, OperatorChange{
		UnitID: dt, At: at, OperatorID: ptr(actor), OperatorName: ptr("Agus Setiawan"), SessionID: ptr(int64(5)),
	})
	if err != nil {
		t.Fatal(err)
	}
	// ui:events only, no unit channel
	checkLines(t, rec.Lines(), []string{
		`PUBLISH ui:events {"type":"operator_changed","data":{"unitId":"DT-101","operatorId":"OPR-1001","operatorName":"Agus Setiawan","sessionId":5,"at":"` + ts + `"}}`,
	})
}

func TestNotifyAssignmentChangedBothChannels(t *testing.T) {
	rdb, rec := setup(t)
	if err := NotifyAssignmentChanged(t.Context(), rdb, dt); err != nil {
		t.Fatal(err)
	}
	checkLines(t, rec.Lines(), []string{"PUBLISH ui:events " + uiAssignment, "PUBLISH ui:unit:DT-101 " + uiAssignment})
}

func TestPayloadTypes(t *testing.T) {
	t.Parallel()
	jsjson.CheckType(t, reflect.TypeFor[simSetStatusCmd]())
	jsjson.CheckType(t, reflect.TypeFor[simTabletCmd]())
}
