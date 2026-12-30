package useradmin

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// DBTX is the pool of the core account or a transaction on it.
type DBTX = dbgen.DBTX

// listAccounts reads one account (id not empty), the accounts with a row on one of siteIDs (not nil), or all.
func listAccounts(ctx context.Context, db DBTX, id string, siteIDs []string) ([]account, error) {
	arg := dbgen.UserListParams{SiteIds: siteIDs}
	if id != "" {
		arg.ID = &id
	}
	rows, err := dbgen.New(db).UserList(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("useradmin: baca akun: %w", err)
	}
	out := make([]account, len(rows))
	for i, r := range rows {
		out[i] = account{
			ID: r.ID, FullName: r.FullName, Title: r.Title, IsActive: r.IsActive, GlobalRole: r.GlobalRole, IsDemo: r.IsDemo,
			MustChangePassword: r.MustChangePassword,
		}
		if err := json.Unmarshal(r.Grants, &out[i].Grants); err != nil {
			return nil, fmt.Errorf("useradmin: akses akun: %w", err)
		}
	}
	return out, nil
}

// readAccount is one account, nil when there is none.
func readAccount(ctx context.Context, db DBTX, id string) (*account, error) {
	if id == "" {
		return nil, nil
	}
	rows, err := listAccounts(ctx, db, id, nil)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func lockAccounts(ctx context.Context, db DBTX) error {
	return wrap("kunci akun", dbgen.New(db).UserLockAll(ctx))
}

// lockAccount locks the row and reads it.
func lockAccount(ctx context.Context, db DBTX, id string) (*account, error) {
	if err := dbgen.New(db).UserLock(ctx, id); err != nil {
		return nil, wrap("kunci akun", err)
	}
	return readAccount(ctx, db, id)
}

func lockSiteRoles(ctx context.Context, db DBTX, ids []string) ([]string, error) {
	out, err := dbgen.New(db).UserLockRoles(ctx, ids)
	return out, wrap("kunci role", err)
}

// insertAccount reports false when the username is taken.
func insertAccount(ctx context.Context, db DBTX, u NewUser, hash string) (bool, error) {
	n, err := dbgen.New(db).UserInsert(ctx, dbgen.UserInsertParams{
		ID: u.Username, FullName: u.FullName, Title: u.Title, GlobalRole: u.GlobalRole, PasswordHash: hash,
	})
	return n == 1, wrap("tambah akun", err)
}

func saveGrant(ctx context.Context, db DBTX, id string, g grant) error {
	return wrap("simpan akses", dbgen.New(db).UserSaveGrant(ctx, dbgen.UserSaveGrantParams{
		AccountID: id, SiteID: g.SiteID, RoleID: g.RoleID, IsActive: g.IsActive,
	}))
}

func setActive(ctx context.Context, db DBTX, id string, active bool) error {
	return wrap("status akun", dbgen.New(db).UserSetActive(ctx, dbgen.UserSetActiveParams{ID: id, IsActive: active}))
}

func setTemporaryPassword(ctx context.Context, db DBTX, id, hash string) error {
	return wrap("reset password", dbgen.New(db).UserSetTemporaryPassword(ctx, dbgen.UserSetTemporaryPasswordParams{ID: id, PasswordHash: hash}))
}

func setGlobalRole(ctx context.Context, db DBTX, id string, role *string) error {
	return wrap("role semua site", dbgen.New(db).UserSetGlobalRole(ctx, dbgen.UserSetGlobalRoleParams{ID: id, GlobalRole: role}))
}

func closeAllSites(ctx context.Context, db DBTX, id string) error {
	return wrap("tutup akses", dbgen.New(db).UserCloseAllSites(ctx, id))
}

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("useradmin: %s: %w", what, err)
}
