package tablet

import (
	"context"
)

// stateP2hTemplate is p2hTemplateForUnit (repository.go) in the shape the tablet state sends; nil when the unit is
// unknown or its class has no form (a machine that does not drive).
func stateP2hTemplate(ctx context.Context, db DBTX, unitID string) (*P2hTemplate, error) {
	r, err := p2hTemplateForUnit(ctx, db, unitID)
	if err != nil || r == nil {
		return nil, err
	}
	return &P2hTemplate{
		ID: r.ID, DocNo: r.DocNo, Revision: r.Revision, Title: r.Title, UnitClasses: r.UnitClasses, Notes: r.Notes,
		DangerCodes: r.DangerCodes, Items: r.Items,
	}, nil
}
