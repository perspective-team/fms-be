package material

import (
	"context"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// list is loadMaterials (DB:materials.ts:19): every material ordered by sort, code.
func list(ctx context.Context, db dbgen.DBTX) ([]dbgen.MaterialListRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).MaterialList(ctx)
	if err != nil {
		return nil, fmt.Errorf("material: list: %w", err)
	}
	return rows, nil
}
