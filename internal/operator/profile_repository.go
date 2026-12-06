package operator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Card is one row of the Operator menu (old OperatorCard): no sim_profile, no PIN, no photo bytes.
type Card struct {
	ID         string
	Name       string
	EmployeeNo *string
	Crew       string
	Role       string
	Title      *string
	IsActive   bool
	// Units is the default roster of the operator (unit ids joined with ", "), nil without one.
	Units          *string
	PhotoUpdatedAt *time.Time
	// UpdatedAt is the last change: photo or data (audit_log), nil when never changed since the seed.
	UpdatedAt *time.Time
}

// listSQL is the old list() text. It is hand-written pgx (not sqlc) because sqlc types the scalar sub-selects as
// not null (units) and interface{} (greatest), where both can be NULL.
const listSQL = `
    SELECT o.id, o.full_name AS name, o.employee_no, o.crew, o.role, o.title, o.is_active,
           (SELECT string_agg(r.unit_id, ', ' ORDER BY r.unit_id) FROM unit_roster r
             WHERE r.operator_id = o.id) AS units,
           o.photo_updated_at,
           greatest(o.photo_updated_at,
             (SELECT max(a.ts) FROM audit_log a WHERE a.entity = 'operator' AND a.entity_id = o.id)
           ) AS updated_at
    FROM operator o
    ORDER BY o.is_active DESC, o.crew, o.id`

// list is operators.repository.list.
func list(ctx context.Context, db DBTX) ([]Card, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := db.Query(ctx, listSQL)
	if err != nil {
		return nil, fmt.Errorf("operator: list: %w", err)
	}
	cards, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Card])
	if err != nil {
		return nil, fmt.Errorf("operator: list: %w", err)
	}
	return cards, nil
}

// updateProfile is operators.repository.updateProfile: false when the operator does not exist.
func updateProfile(ctx context.Context, db DBTX, id, name string, nik *string) (bool, error) {
	_, err := dbgen.New(db).OperatorUpdateProfile(ctx, dbgen.OperatorUpdateProfileParams{ID: id, Name: name, EmployeeNo: nik})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("operator: update profile of %s: %w", id, err)
	}
	return true, nil
}

// setPhoto is operators.repository.setPhoto: nil bytes removes the photo. found is false when the operator does not
// exist; at is the new photo_updated_at (nil after a removal).
func setPhoto(ctx context.Context, db DBTX, id string, bytes []byte, mime *string) (at *time.Time, found bool, err error) {
	at, err = dbgen.New(db).OperatorSetPhoto(ctx, dbgen.OperatorSetPhotoParams{ID: id, Photo: bytes, PhotoMime: mime})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("operator: set photo of %s: %w", id, err)
	}
	return at, true, nil
}

// audit is operators.repository.audit: one audit_log row on the operator.
func audit(ctx context.Context, db DBTX, actor, action, id string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("operator: audit data: %w", err)
	}
	if err := dbgen.New(db).OperatorAudit(ctx, dbgen.OperatorAuditParams{Actor: actor, Action: action, ID: id, Data: b}); err != nil {
		return fmt.Errorf("operator: audit %s: %w", action, err)
	}
	return nil
}
