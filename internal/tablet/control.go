package tablet

import (
	"context"
)

// What the control room needs of the tablet login (package unitcontrol): the same locks and rules, exported.

// LockLogin is lockLogin: unit first, then operator, until the transaction ends.
func LockLogin(ctx context.Context, tx DBTX, unitID, operatorID string) error {
	return lockLogin(ctx, tx, unitID, operatorID)
}

// HasTablet is unitHasTablet.
func (s *Service) HasTablet(ctx context.Context, unitID string) (bool, error) {
	return unitHasTablet(ctx, s.pool, unitID)
}

// LoginOperatorByID is operatorForLogin, nil for an unknown id.
func (s *Service) LoginOperatorByID(ctx context.Context, id string) (*LoginOperator, error) {
	return operatorForLogin(ctx, s.pool, id)
}

// P2HDone reports whether the session sent its P2H.
func (s *Service) P2HDone(ctx context.Context, sessionID int64, unitID string) (bool, error) {
	info, err := p2hInfo(ctx, s.pool, sessionID, unitID)
	return info.Done, err
}
