// Package unitops holds what the tablet and dispatch code publish when a unit's status, operator or assignment
// changes: the old tablet-hold.ts and the notify half of tablet-assignment.ts (A:server/modules/tablet). Every
// function publishes in the order of the old code; the parity harness compares the Redis side effects byte for byte.
//
// The accept of an assignment (old recordAssignmentAck) lives in package dispatch, next to the SQL it runs:
// dispatch.AckFromTablet needs the helpers of this package, so this package cannot import dispatch.
package unitops

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// publishTimeout bounds the Redis writes of one helper call.
const publishTimeout = 5 * time.Second

// Event, command and source names written to Redis.
const (
	opsStatusSet       = "status_set"
	opsOperatorSession = "operator_session"
	simSetStatus       = "set_status"
	simTablet          = "tablet"
	sourceTablet       = "tablet"
	kindAssignment     = "assignment"
	eventOrderUpdated  = "order_updated"
	eventOperatorChg   = "operator_changed"
)

// OpenBreakdown returns the id of the unit's open breakdown, nil when there is none (breakdown.OpenForUnit).
// It is a parameter because breakdown is a sibling slice.
type OpenBreakdown func(ctx context.Context, unitID string) (*int64, error)

// PublishOps is realtime.PublishOps with the old error contract: an event the schema rejects (nothing is sent) is
// the 400 VALIDATION the old zod error gave, not a 500. Every ops event of the tablet and dispatch code goes
// through it.
func PublishOps(ctx context.Context, rdb redis.Cmdable, ev any) error {
	err := realtime.PublishOps(ctx, rdb, ev)
	if errors.Is(err, realtime.ErrBadMessage) {
		return apperr.New(apperr.CodeValidation,
			i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", "", i18n.Tr(ctx, "cek isian")), err)
	}
	return err
}

// simSetStatusCmd is `{cmd:'set_status'}` of simCommandSchema (S:events.ts:111): key order of the schema.
type simSetStatusCmd struct {
	Cmd        string  `json:"cmd"`
	UnitID     string  `json:"unitId"`
	Status     string  `json:"status"`
	ReasonCode *string `json:"reasonCode"`
}

// simTabletCmd is `{cmd:'tablet'}`; Hold is optional in the schema, so it is left out when nil.
type simTabletCmd struct {
	Cmd      string `json:"cmd"`
	UnitID   string `json:"unitId"`
	Attached bool   `json:"attached"`
	Hold     *bool  `json:"hold,omitempty"`
}

// StatusChange is a status the tablet or an accepted order sets on a unit (old publishTabletStatus parameters).
type StatusChange struct {
	UnitID string
	Actor  string
	At     time.Time
	// Queued marks a tap that waited for the network: the worker drops it when the control room changed the status after At.
	Queued bool
	mining.StatusPair
}

// PublishTabletStatus tells the worker a unit's status changed from the tablet, then asks the simulator to follow.
// No validation of the transition (old publishTabletStatus).
func PublishTabletStatus(ctx context.Context, rdb redis.Cmdable, p StatusChange) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	ev := realtime.OpsStatusSet{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(p.At), Actor: p.Actor, Type: opsStatusSet},
		UnitID:  p.UnitID, Status: string(p.Status), ReasonCode: p.ReasonCode, Source: sourceTablet,
	}
	if p.Queued {
		ev.Queued = &p.Queued
	}
	err := PublishOps(ctx, rdb, ev)
	if err != nil {
		return fmt.Errorf("unitops: status_set of %s: %w", p.UnitID, err)
	}
	return sendSim(ctx, rdb, simSetStatusCmd{
		Cmd: simSetStatus, UnitID: p.UnitID, Status: string(p.Status), ReasonCode: p.ReasonCode,
	})
}

// SendSimStatus asks the simulator to follow a status set outside the tablet (`{cmd:'set_status'}`).
func SendSimStatus(ctx context.Context, rdb redis.Cmdable, unitID, status string, reasonCode *string) error {
	return SendSim(ctx, rdb, simSetStatusCmd{Cmd: simSetStatus, UnitID: unitID, Status: status, ReasonCode: reasonCode})
}

func sendSim(ctx context.Context, rdb redis.Cmdable, cmd any) error {
	if err := realtime.PublishSim(ctx, rdb, cmd); err != nil {
		return fmt.Errorf("unitops: cmd:sim: %w", err)
	}
	return nil
}

// SendSim is the old sendSim(cmd) (A:server/ops.ts:30): one PUBLISH of cmd on cmd:sim, for the control-room services
// that command the simulator (dispatch, fleets, breakdowns, weather, demo, roads, shifts). cmd is a struct (or
// jsjson value) that lists its fields in the key order of simCommandSchema (S:events.ts); like the tablet commands it
// is not validated here (the old zod parse could not fail on a command the Go types build).
func SendSim(ctx context.Context, rdb redis.Cmdable, cmd any) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	return sendSim(ctx, rdb, cmd)
}

// SendSimCancelOrder tells the simulator the dispatcher cancelled an order: its simulated operator forgets a
// next_dump/next_load not yet run (old cancelAssign: sendSim({cmd:'cancel_order', unitId, orderId})).
func SendSimCancelOrder(ctx context.Context, rdb redis.Cmdable, unitID string, orderID int64) error {
	return SendSim(ctx, rdb, realtime.SimCancelOrder{Cmd: realtime.SimCmdCancelOrder, UnitID: unitID, OrderID: orderID})
}

// SendSimTablet tells the simulator that a real tablet holds (attached) or released the unit; hold keeps a released
// unit without a simulated operator (nil leaves the field out, like the old call without `hold`).
func SendSimTablet(ctx context.Context, rdb redis.Cmdable, unitID string, attached bool, hold *bool) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	return sendSim(ctx, rdb, simTabletCmd{Cmd: simTablet, UnitID: unitID, Attached: attached, Hold: hold})
}

// HoldParams is the old holdUnit parameter object.
type HoldParams struct {
	UnitID string
	Actor  string
	At     time.Time
}

// HoldUnit handles a unit left without an operator (its session closed and no other tablet holds it): the worker
// stops using the session's operator first, then Standby S07 unless the unit is in breakdown, and the simulator holds
// the unit. The order matters: the worker opens the S07 row when it processes `status_set`, so the operator must be
// released before it, or the parking time would be booked on the operator who pressed Shift end.
func HoldUnit(ctx context.Context, rdb redis.Cmdable, openBreakdown OpenBreakdown, p HoldParams) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	hold := true
	err := PublishOps(ctx, rdb, realtime.OpsOperatorSession{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(p.At), Actor: p.Actor, Type: opsOperatorSession},
		UnitID:  p.UnitID, Hold: &hold, // operatorId and sessionId stay nil: the operator is released
	})
	if err != nil {
		return fmt.Errorf("unitops: operator_session of %s: %w", p.UnitID, err)
	}
	if err := sendSim(ctx, rdb, simTabletCmd{Cmd: simTablet, UnitID: p.UnitID, Attached: false, Hold: &hold}); err != nil {
		return err
	}
	open, err := openBreakdown(ctx, p.UnitID)
	if err != nil {
		return fmt.Errorf("unitops: open breakdown of %s: %w", p.UnitID, err)
	}
	if open == nil {
		noOperator := mining.NoOperatorReason
		err := PublishTabletStatus(ctx, rdb, StatusChange{
			UnitID: p.UnitID, Actor: p.Actor, At: p.At,
			StatusPair: mining.StatusPair{Status: mining.StatusStandby, ReasonCode: &noOperator},
		})
		if err != nil {
			return err
		}
	}
	// the session is closed: the Dispatch board badge and the loader card (operator name) change with it
	if err := NotifyAssignmentChanged(ctx, rdb, p.UnitID); err != nil {
		return err
	}
	return NotifyOperatorChanged(ctx, rdb, OperatorChange{UnitID: p.UnitID, At: p.At})
}

// NotifyAssignmentChanged tells the Dispatch board and the unit's tablet that the unit's assignment changed or was
// accepted: they fetch it again.
func NotifyAssignmentChanged(ctx context.Context, rdb redis.Cmdable, unitID string) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	data := struct {
		Kind   string `json:"kind"`
		UnitID string `json:"unitId"`
	}{kindAssignment, unitID}
	if err := realtime.Publish(ctx, rdb, realtime.Event{Type: eventOrderUpdated, Data: data}, unitID); err != nil {
		return fmt.Errorf("unitops: order_updated of %s: %w", unitID, err)
	}
	return nil
}

// OperatorChange is the old notifyOperatorChanged parameter object; nil fields mean "no operator".
type OperatorChange struct {
	UnitID       string
	At           time.Time
	OperatorID   *string
	OperatorName *string
	SessionID    *int64
}

// NotifyOperatorChanged tells the control room (Attendance, unit detail, Dispatch card) that the operator logged in
// on a unit changed. The event goes to ui:events only.
func NotifyOperatorChanged(ctx context.Context, rdb redis.Cmdable, p OperatorChange) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	ev := realtime.Event{Type: eventOperatorChg, Data: opsession.OperatorChanged{
		UnitID: p.UnitID, OperatorID: p.OperatorID, OperatorName: p.OperatorName, SessionID: p.SessionID,
		At: jsjson.ISO(p.At),
	}}
	if err := realtime.Publish(ctx, rdb, ev, ""); err != nil {
		return fmt.Errorf("unitops: operator_changed of %s: %w", p.UnitID, err)
	}
	return nil
}
