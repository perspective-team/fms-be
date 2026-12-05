package operator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// photo is A:modules/operators/operators.repository.ts photo: the stored image, nil when the operator does not exist
// or has no photo.
func photo(ctx context.Context, db dbgen.DBTX, id string) (*Photo, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).OperatorPhoto(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no row is the caller's 404
	}
	if err != nil {
		return nil, fmt.Errorf("operator: photo of %s: %w", id, err)
	}
	p := &Photo{Data: r.Photo}
	if r.PhotoMime != nil {
		p.Mime = *r.PhotoMime
	}
	if r.PhotoUpdatedAt != nil {
		p.UpdatedAt = *r.PhotoUpdatedAt
	}
	return p, nil
}
