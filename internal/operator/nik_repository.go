package operator

import (
	"context"
	"fmt"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// DBTX is a pool, connection or transaction.
type DBTX = dbgen.DBTX

// NikTaken is the question behind nikTaken of A:modules/operators/operators.service.ts:14, asked before the write: does
// an operator other than exceptID (nil: any operator) already have this NIK? The caller answers 409 NIK_TAKEN
// ("NIK {0} sudah dipakai operator lain. Cek lagi NIK-nya.") when it is true. The old code only looked at the error of
// the write; keep IsNikViolation on that error too, because two saves can pass this check together.
func NikTaken(ctx context.Context, db DBTX, nik string, exceptID *string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	taken, err := dbgen.New(db).OperatorNikTaken(ctx, dbgen.OperatorNikTakenParams{Nik: nik, ExceptID: exceptID})
	if err != nil {
		return false, fmt.Errorf("operator: NIK check: %w", err)
	}
	return taken, nil
}
