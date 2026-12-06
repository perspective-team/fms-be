package operator

import (
	"context"
	"fmt"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// DBTX is a pool, connection or transaction.
type DBTX = dbgen.DBTX

// NikTaken asks whether an operator other than exceptID (nil: any operator) already has this NIK; true means the caller
// answers 409 NIK_TAKEN ("NIK {0} sudah dipakai operator lain. Cek lagi NIK-nya."). The old code never asked: it mapped
// the error of the write (IsNikViolation, the parity path), so 404, MASTER_STALE, MASTER_EXISTS and OPERATOR_IN_SESSION
// come before NIK_TAKEN. Use NikTaken only at the exact point of the write, inside the same transaction, and only for
// a non-empty NIK (an empty NIK is stored as NULL and must skip the check). Two saves can still pass it together, so
// map the write error with IsNikViolation as well.
func NikTaken(ctx context.Context, db DBTX, nik string, exceptID *string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	taken, err := dbgen.New(db).OperatorNikTaken(ctx, dbgen.OperatorNikTakenParams{Nik: nik, ExceptID: exceptID})
	if err != nil {
		return false, fmt.Errorf("operator: NIK check: %w", err)
	}
	return taken, nil
}
