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
// of the NIK index, which the caller turns into 409 NIK_TAKEN.
func IsNikViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == uniqueViolation && pg.ConstraintName == nikIndex
}
