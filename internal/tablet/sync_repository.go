package tablet

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Port of M:tablet/tablet-sync.repository.ts, SQL in db/queries/tablet_sync.sql.

// syncOutcome is what became of an item. A nil Message is nothing to show: it applies, or a newer item of the operator
// replaced it.
type syncOutcome = dbgen.TabletSyncOutcomeRow

// Outcomes: in force, kept as a record only, not accepted.
const (
	outcomeApplied  = "applied"
	outcomeRecorded = "recorded"
	outcomeRejected = "rejected"
)

// savedOutcome is the outcome of an item that arrived before, nil when it is new.
func savedOutcome(ctx context.Context, db DBTX, sessionID int64, clientID string) (*syncOutcome, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletSyncOutcome(ctx, dbgen.TabletSyncOutcomeParams{SessionID: sessionID, ClientID: clientID}))
	return r, wrap("sync outcome", err)
}

// syncRecord is one row of tablet_sync.
type syncRecord struct {
	SessionID      int64
	ClientID, Kind string
	Payload        any
	At, ReceivedAt time.Time
	syncOutcome
}

// saveOutcome stores the outcome once: of two requests with the same item the first one counts. The alert a is written in
// the same transaction and only by that first one, so it is neither lost nor doubled; nil when none was written.
func saveOutcome(ctx context.Context, pool *pgxpool.Pool, r syncRecord, a *alert.New) (raised *alert.Lite, err error) {
	payload, err := json.Marshal(r.Payload)
	if err != nil {
		return nil, wrap("sync payload", err)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		n, err := dbgen.New(tx).TabletSyncSave(ctx, dbgen.TabletSyncSaveParams{
			SessionID: r.SessionID, ClientID: r.ClientID, Kind: r.Kind, Payload: payload, At: r.At, ReceivedAt: r.ReceivedAt,
			Outcome: r.Outcome, Code: r.Code, Message: r.Message,
		})
		if err != nil || n == 0 || a == nil {
			return err
		}
		lite, err := alert.Insert(ctx, tx, *a)
		raised = &lite
		return err
	})
	if err != nil {
		return nil, wrap("save sync outcome", err)
	}
	return raised, nil
}

func breakdownKnown(ctx context.Context, db DBTX, unitID string, at time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	known, err := dbgen.New(db).TabletSyncBreakdownKnown(ctx, dbgen.TabletSyncBreakdownKnownParams{UnitID: unitID, At: at})
	return known, wrap("breakdown known of "+unitID, err)
}

func breakdownCategory(ctx context.Context, db DBTX, code string) (*dbgen.TabletSyncBreakdownCategoryRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := one(dbgen.New(db).TabletSyncBreakdownCategory(ctx, code))
	return r, wrap("breakdown category "+code, err)
}

func newerOwnStatus(ctx context.Context, db DBTX, sessionID int64, at time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	newer, err := dbgen.New(db).TabletSyncNewerOwn(ctx, dbgen.TabletSyncNewerOwnParams{SessionID: sessionID, At: at})
	return newer, wrap("newer own status", err)
}

// statusChangedAfter: the unit status changed from outside this item after at. For a breakdown only the control room can
// do that, and the operator's own report is the item itself.
func statusChangedAfter(ctx context.Context, db DBTX, unitID, operatorID string, it syncItem, at time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	p := dbgen.TabletSyncStatusChangedAfterParams{
		UnitID: unitID, At: at, Sources: []string{dispatcher, "tablet"}, Status: it.status.Status, ReasonCode: it.status.ReasonCode,
	}
	if it.kind == syncBreakdown {
		p.OwnOperator, p.Sources, p.Status = &operatorID, []string{dispatcher}, "breakdown"
	}
	changed, err := dbgen.New(db).TabletSyncStatusChangedAfter(ctx, p)
	return changed, wrap("status changed of "+unitID, err)
}
