package operator

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// The unique index of the NIK (employee_no where it is not NULL) and the Postgres code of a unique violation.
const (
	nikIndex        = "operator_employee_no_key"
	uniqueViolation = "23505"
)

// IsNikViolation is the test of nikTaken(e) (A:modules/operators/operators.service.ts:14): err is the unique violation
// of the NIK index, which the caller turns into 409 NIK_TAKEN. This is the parity path: the old code only mapped the
// error of the write, so every other answer of the old service (404, MASTER_STALE, MASTER_EXISTS, OPERATOR_IN_SESSION)
// comes before NIK_TAKEN. Run the write, then map its error with this function; do not pre-check with NikTaken.
func IsNikViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == uniqueViolation && pg.ConstraintName == nikIndex
}
