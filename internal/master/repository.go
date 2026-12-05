package master

import (
	"context"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// activeQuickMessages are the active quick messages ordered by kind, sort, code (quickMessages(sql, true),
// master.repository.ts:84).
func activeQuickMessages(ctx context.Context, db dbgen.DBTX) ([]dbgen.QuickMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).MasterActiveQuickMessages(ctx)
	if err != nil {
		return nil, fmt.Errorf("master: quick messages: %w", err)
	}
	return rows, nil
}
