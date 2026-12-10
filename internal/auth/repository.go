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
)

const queryTimeout = 5 * time.Second

// roles is ROLES (S:domain-enums.ts:56): loadAccessMap gives each of them an entry.
var roles = []string{"dispatcher", "safety", "manager", "maintenance", "admin", "developer"}

// newSession is one auth_session row to insert; the fields of the other kind stay nil.
type newSession struct {
	kind                       Kind
	userID, unitID, operatorID *string
	operatorSessionID          *int64
}

func insertSession(ctx context.Context, db dbgen.DBTX, hash []byte, s newSession, ttl time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).AuthInsertSession(ctx, dbgen.AuthInsertSessionParams{
		TokenHash: hash, Kind: string(s.kind), UserID: s.userID, UnitID: s.unitID, OperatorID: s.operatorID,
		OperatorSessionID: s.operatorSessionID, TtlSeconds: ttl.Seconds(),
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

// controlUser is the live control session's user, nil when the token is not one (inactive users included).
func controlUser(ctx context.Context, db dbgen.DBTX, hash []byte) (*dbgen.AuthControlUserRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).AuthControlUser(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: baca sesi control room: %w", err)
	}
	return &r, nil
}

// sessionUserID is the user of a live control token whatever the user's state, "" when none.
func sessionUserID(ctx context.Context, db dbgen.DBTX, hash []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).AuthSessionUserID(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("auth: baca user sesi: %w", err)
	}
	return id, nil
}

// tabletSession is the live tablet session with its operator_session still open, nil when none.
func tabletSession(ctx context.Context, db dbgen.DBTX, hash []byte) (*dbgen.AuthTabletSessionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).AuthTabletSession(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: baca sesi tablet: %w", err)
	}
	return &r, nil
}

// liveSession reports whether hash is a live token of kind (not revoked, not expired).
func liveSession(ctx context.Context, db dbgen.DBTX, hash []byte, kind Kind) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	live, err := dbgen.New(db).AuthLiveSession(ctx, dbgen.AuthLiveSessionParams{TokenHash: hash, Kind: string(kind)})
	if err != nil {
		return false, fmt.Errorf("auth: baca sesi: %w", err)
	}
	return live, nil
}

// findUser is findUserById, nil when there is no such user.
func findUser(ctx context.Context, db dbgen.DBTX, id string) (*dbgen.AuthFindUserRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).AuthFindUser(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: baca user: %w", err)
	}
	return &r, nil
}

// insertAudit is insertAudit: one audit_log row on app_user; actor nil for an unknown user.
func insertAudit(ctx context.Context, db dbgen.DBTX, actor *string, action string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).AuthInsertAudit(ctx, dbgen.AuthInsertAuditParams{Actor: actor, Action: action, Data: data}); err != nil {
		return fmt.Errorf("auth: tulis audit %s: %w", action, err)
	}
	return nil
}

// LoadAccessMap is loadAccessMap for the access admin screen, which reads the map inside its save transaction (db is a
// pool or a pgx.Tx).
func LoadAccessMap(ctx context.Context, db dbgen.DBTX) (access.Map, error) {
	return loadAccessMap(ctx, db)
}

// loadAccessMap is DB:repo/access.ts loadAccessMap: every role of ROLES; keys outside the catalog are dropped and
// the rest kept in catalog order; a role without a row has no access and home 'live'; an unknown home key is 'live'.
func loadAccessMap(ctx context.Context, db dbgen.DBTX) (access.Map, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	rows, err := q.AuthRoles(ctx)
	if err != nil {
		return nil, fmt.Errorf("auth: baca role: %w", err)
	}
	keys, err := q.AuthRoleAccess(ctx)
	if err != nil {
		return nil, fmt.Errorf("auth: baca role_access: %w", err)
	}
	out := access.Map{}
	for _, role := range roles {
		e := access.Entry{HomeKey: access.KeyLive, Keys: []string{}}
		if i := slices.IndexFunc(rows, func(r dbgen.AuthRolesRow) bool { return r.ID == role }); i >= 0 {
			e.FullAccess = rows[i].FullAccess
			if slices.Contains(access.Catalog, rows[i].HomeKey) {
				e.HomeKey = rows[i].HomeKey
			}
		}
		for _, k := range access.Catalog {
			if slices.ContainsFunc(keys, func(r dbgen.RoleAccess) bool { return r.RoleID == role && r.AccessKey == k }) {
				e.Keys = append(e.Keys, k)
			}
		}
		out[role] = e
	}
	return out, nil
}
