package tablet

import (
	"context"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// p2hTemplateForUnit is the P2H form of the unit (the first active one for its class, by sort and id); nil when the
// unit is unknown or its class has no form (a machine that does not drive). SQL in db/queries/tablet_state.sql.
func p2hTemplateForUnit(ctx context.Context, db DBTX, unitID string) (*P2hTemplate, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	cls, err := one(q.TabletUnitClass(ctx, unitID))
	if err != nil || cls == nil {
		return nil, wrap("class of "+unitID, err)
	}
	rows, err := q.TabletP2hTemplatesForClass(ctx, *cls)
	if err != nil || len(rows) == 0 {
		return nil, wrap("p2h templates of "+*cls, err)
	}
	r := rows[0]
	return &P2hTemplate{
		ID: r.ID, DocNo: r.DocNo, Revision: r.Revision, Title: r.Title, UnitClasses: r.UnitClasses, Notes: r.Notes,
		DangerCodes: r.DangerCodes, Items: r.Items,
	}, nil
}
