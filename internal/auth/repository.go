package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

const queryTimeout = 5 * time.Second

func insertCoreSession(ctx context.Context, db dbgen.DBTX, hash []byte, accountID, stamp string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	// here instead of in a job: logins are rare and the table only grows by them
	if err := q.CoreDeleteOldSessions(ctx); err != nil {
		return fmt.Errorf("auth: hapus sesi lama: %w", err)
	}
	err := q.CoreInsertSession(ctx, dbgen.CoreInsertSessionParams{
		TokenHash: hash, AccountID: accountID, PasswordStamp: stamp, TtlSeconds: sessionTTL.Seconds(),
	})
	if err != nil {
		return fmt.Errorf("auth: simpan sesi: %w", err)
	}
	return nil
}

func revokeCoreSession(ctx context.Context, db dbgen.DBTX, hash []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).CoreRevokeSession(ctx, hash); err != nil {
		return fmt.Errorf("auth: cabut sesi: %w", err)
	}
	return nil
}

func extendCoreSession(ctx context.Context, db dbgen.DBTX, hash []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).CoreExtendSession(ctx, dbgen.CoreExtendSessionParams{TokenHash: hash, TtlSeconds: sessionTTL.Seconds()}); err != nil {
		return fmt.Errorf("auth: perpanjang sesi: %w", err)
	}
	return nil
}

// coreSession is the live control room session of a token hash, nil when there is none.
func coreSession(ctx context.Context, db dbgen.DBTX, hash []byte) (*dbgen.CoreSessionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).CoreSession(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: baca sesi control room: %w", err)
	}
	return &r, nil
}

// findAccount is findAccount with the state of the quick login switch, nil when there is no such account.
func findAccount(ctx context.Context, db dbgen.DBTX, id string) (*dbgen.CoreAccountRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).CoreAccount(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: baca akun: %w", err)
	}
	return &r, nil
}

func accountGrants(ctx context.Context, db dbgen.DBTX, id string) ([]dbgen.CoreGrantsRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CoreGrants(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("auth: baca akses akun: %w", err)
	}
	return rows, nil
}

// replacePassword reports false when the hash is not oldHash any more (just reset by someone else).
func replacePassword(ctx context.Context, db dbgen.DBTX, id, oldHash, newHash string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).CoreReplacePassword(ctx, dbgen.CoreReplacePasswordParams{ID: id, OldHash: oldHash, NewHash: newHash})
	if err != nil {
		return false, fmt.Errorf("auth: ganti password: %w", err)
	}
	return n == 1, nil
}

func insertTabletSession(ctx context.Context, db dbgen.DBTX, hash []byte, unitID, operatorID string, operatorSessionID int64) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).AuthInsertSession(ctx, dbgen.AuthInsertSessionParams{
		TokenHash: hash, UnitID: unitID, OperatorID: operatorID, OperatorSessionID: operatorSessionID, TtlSeconds: sessionTTL.Seconds(),
	})
	if err != nil {
		return fmt.Errorf("auth: simpan sesi: %w", err)
	}
	return nil
}

func revokeSession(ctx context.Context, db dbgen.DBTX, hash []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).AuthRevokeSession(ctx, hash); err != nil {
		return fmt.Errorf("auth: cabut sesi: %w", err)
	}
	return nil
}

// ownerRow is what a tablet token names.
type ownerRow struct{ dbgen.AuthTabletOwnerRow }

func (o ownerRow) session(token string) *TabletSession {
	return &TabletSession{UnitID: o.UnitID, OperatorID: o.OperatorID, SessionID: o.SessionID, Token: token}
}

// tabletOwner is the operator session of a valid token, open or closed; nil when the token is not valid on this site.
func tabletOwner(ctx context.Context, db dbgen.DBTX, hash []byte) (*ownerRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).AuthTabletOwner(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: baca sesi tablet: %w", err)
	}
	return &ownerRow{r}, nil
}

// openSessionShift is the shift of an operator session, "" when the session is closed or unknown.
func openSessionShift(ctx context.Context, db dbgen.DBTX, sessionID int64) (date, code string, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).AuthOpenSessionShift(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("auth: baca shift sesi: %w", err)
	}
	return string(r.ShiftDate), r.ShiftCode, nil
}

// renewTablet gives the token a full lifetime again, false when that happened less than tabletRenewAfter ago.
func renewTablet(ctx context.Context, db dbgen.DBTX, hash []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).AuthRenewTablet(ctx, dbgen.AuthRenewTabletParams{
		TokenHash: hash, TtlSeconds: sessionTTL.Seconds(), RenewAfterSeconds: tabletRenewAfter.Seconds(),
	})
	if err != nil {
		return false, fmt.Errorf("auth: perpanjang sesi tablet: %w", err)
	}
	return n > 0, nil
}

func liveTablet(ctx context.Context, db dbgen.DBTX, hash []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	live, err := dbgen.New(db).AuthLiveTablet(ctx, hash)
	if err != nil {
		return false, fmt.Errorf("auth: baca sesi: %w", err)
	}
	return live, nil
}

// CoreAudit is one row of core.audit_log (insertCoreAudit). An empty SiteID, Actor, Entity or EntityID is NULL; no site
// means the change counts for every site.
type CoreAudit struct {
	SiteID, Actor, Action, Entity, EntityID string
	Data                                    any
}

// InsertCoreAudit writes a; db is the pool of the core account or a transaction on it.
func InsertCoreAudit(ctx context.Context, db dbgen.DBTX, a CoreAudit) error {
	data, err := jsjson.Marshal(a.Data)
	if err != nil {
		return fmt.Errorf("audit %s: %w", a.Action, err)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	null := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	if err := dbgen.New(db).CoreInsertAudit(ctx, dbgen.CoreInsertAuditParams{
		SiteID: null(a.SiteID), Actor: null(a.Actor), Action: a.Action, Entity: null(a.Entity), EntityID: null(a.EntityID), Data: data,
	}); err != nil {
		return fmt.Errorf("audit %s: %w", a.Action, err)
	}
	return nil
}

// Role is a row of core.role (old RoleInfo). BaseRole is a built-in role and decides which alerts the role gets.
type Role struct {
	ID, Name, BaseRole string
	IsBuiltin          bool
	Sort               int16
}

// LoadRoles is loadAccessMap and loadRoles (DB:repo/access.ts): every role, built-in and custom, in `sort` order, and
// what each may open. Keys outside the catalog are dropped, the rest keep the catalog order; an unknown home key is
// 'live'. db is the pool of the core account or a transaction on it.
func LoadRoles(ctx context.Context, db dbgen.DBTX) (access.Map, []Role, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	rows, err := q.CoreRoles(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: baca role: %w", err)
	}
	keys, err := q.CoreRoleAccess(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: baca role_access: %w", err)
	}
	m, roles := make(access.Map, len(rows)), make([]Role, len(rows))
	for i, r := range rows {
		roles[i] = Role{ID: r.ID, Name: r.Name, BaseRole: r.BaseRole, IsBuiltin: r.IsBuiltin, Sort: r.Sort}
		e := access.Entry{FullAccess: r.FullAccess, HomeKey: access.KeyLive, Keys: []string{}}
		if slices.Contains(access.Catalog, r.HomeKey) {
			e.HomeKey = r.HomeKey
		}
		for _, k := range access.Catalog {
			if slices.ContainsFunc(keys, func(x dbgen.CoreRoleAccess) bool { return x.RoleID == r.ID && x.AccessKey == k }) {
				e.Keys = append(e.Keys, k)
			}
		}
		m[r.ID] = e
	}
	return m, roles, nil
}

// audit writes a row on the account itself; an account counts for every site, so without a site.
func (s *Service) audit(ctx context.Context, db dbgen.DBTX, actor, action string, data any) error {
	return InsertCoreAudit(context.WithoutCancel(ctx), db, CoreAudit{
		Actor: actor, Action: action, Entity: entityAccount, EntityID: actor, Data: data,
	})
}
