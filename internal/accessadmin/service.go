package accessadmin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
)

const (
	// historyLimit is HISTORY_LIMIT: how many changes the history shows.
	historyLimit = 20
	// roleIDBytes: the id of a custom role is `c_` and this many random bytes in hex, not the name, so a new name does not
	// cut off the accounts that use the role.
	roleIDBytes = 4
	// nameConstraint is the unique index of the names, whatever the case.
	nameConstraint = "role_name_key"

	uniqueViolation = "23505"
	// restrictViolation is what Postgres 18 answers to ON DELETE RESTRICT; 16 answered 23503.
	restrictViolation = "23001"
)

// Audit actions of the screen (ACCESS_ACTIONS); the id of the newest row of them is the version.
const (
	actionAccess     = "access_update"
	actionRoleCreate = "role_create"
	actionRoleUpdate = "role_update"
	actionRoleDelete = "role_delete"
)

// navPageKeys is PAGE_KEYS of A:lib/nav.ts: the keys that have a page and so can be a home page. Every key of the
// catalog has one (internal/access Href).
var navPageKeys = access.Catalog

// Service reads and saves the roles and their access: one set for all sites, in schema core. Safe for concurrent use.
type Service struct {
	core *auth.Core
	site *pgxpool.Pool // only for the number of users on this site
}

// NewService returns a Service of the site of pool.
func NewService(core *auth.Core, site *pgxpool.Pool) *Service {
	return &Service{core: core, site: site}
}

// RoleData is one role of the screen (old AccessRoleData).
type RoleData struct {
	auth.Role
	FullAccess bool
	HomeKey    string
	UserCount  int32
	Keys       []string
}

// Data is the old AccessData: the roles, the catalog and the version of the last change.
type Data struct {
	Roles     []RoleData
	Version   int64
	UpdatedAt *time.Time
	UpdatedBy *string
}

// Get is get: every role in `sort` order with its keys in catalog order.
func (s *Service) Get(ctx context.Context) (Data, error) {
	// the version first: a save of someone else in between makes it stale (409) instead of being overwritten
	last, err := readLastChange(ctx, s.core.Pool())
	if err != nil {
		return Data{}, err
	}
	m, roles, err := auth.LoadRoles(ctx, s.core.Pool())
	if err != nil {
		return Data{}, err
	}
	counts, err := userCounts(ctx, s.site)
	if err != nil {
		return Data{}, err
	}
	d := Data{Roles: make([]RoleData, len(roles)), Version: last.Version, UpdatedAt: last.At, UpdatedBy: last.ByName}
	for i, r := range roles {
		d.Roles[i] = RoleData{
			Role: r, FullAccess: m[r.ID].FullAccess, HomeKey: m[r.ID].HomeKey, UserCount: counts[r.ID], Keys: access.KeysOf(m, r.ID),
		}
	}
	return d, nil
}

// assertFresh refuses a change made on an older version, so a change of someone else is never overwritten. Call it after
// lockRoles.
func assertFresh(ctx context.Context, tx pgx.Tx, version int64) error {
	last, err := readLastChange(ctx, tx)
	if err != nil {
		return err
	}
	if last.Version == version {
		return nil
	}
	who := i18n.Tr(ctx, "pengguna lain")
	if last.ByName != nil {
		who = *last.ByName
	}
	return apperr.New(apperr.CodeAccessStale,
		i18n.Tr(ctx, "Hak akses baru saja diubah {0}. Muat ulang untuk melihat versi terbaru.", who), nil)
}

// SaveParams is a save as the user sent it: the version they saw and the roles they changed.
type SaveParams struct {
	Version int64
	Roles   []RoleInput
}

// Save is save: stores the roles with a version check (another version is a 409 and nothing is written). Nothing changed:
// nothing is written, no version bump and no event.
func (s *Service) Save(ctx context.Context, in SaveParams, actor string) (Data, error) {
	changed := false
	err := pgx.BeginFunc(ctx, s.core.Pool(), func(tx pgx.Tx) error {
		if err := lockRoles(ctx, tx); err != nil {
			return err
		}
		if err := assertFresh(ctx, tx, in.Version); err != nil {
			return err
		}
		current, roles, err := auth.LoadRoles(ctx, tx)
		if err != nil {
			return err
		}
		names := map[string]string{}
		for _, r := range roles {
			if !r.IsBuiltin {
				names[r.ID] = r.Name
			}
		}
		changes, issues := Validate(current, in.Roles, navPageKeys)
		if len(issues) > 0 {
			return invalid(ctx, issues, names)
		}
		if len(changes) == 0 {
			return nil
		}
		changed = true
		return writeChanges(ctx, tx, in.Roles, changes, names, actor)
	})
	if err != nil {
		return Data{}, err
	}
	if changed {
		s.core.AnnounceAccess(ctx)
	}
	return s.Get(ctx)
}

func writeChanges(ctx context.Context, tx pgx.Tx, input []RoleInput, changes []Change, names map[string]string, actor string) error {
	ids := make([]string, len(changes))
	for i, c := range changes {
		changes[i].RoleName, ids[i] = names[c.RoleID], c.RoleID
		r := input[slices.IndexFunc(input, func(r RoleInput) bool { return r.ID == c.RoleID })]
		if err := writeRoleAccess(ctx, tx, r, actor); err != nil {
			return err
		}
	}
	return insertAudit(ctx, tx, actor, actionAccess, strings.Join(ids, ","), auditChanges(changes))
}

// RoleFields is a custom role as it is created or edited.
type RoleFields struct {
	Name     string   `json:"name"`
	BaseRole string   `json:"baseRole"`
	Keys     []string `json:"keys"`
	HomeKey  string   `json:"homeKey"`
}

// reservedNames is RESERVED_NAMES: names that already mean a built-in role (id and label in both languages) or a tablet
// operator; the activity log looks up labels by role name.
var reservedNames = func() map[string]bool {
	en := i18n.WithLocale(context.Background(), i18n.LocaleEN)
	m := map[string]bool{"operator": true}
	for id, name := range roleNames {
		m[id], m[strings.ToLower(name)], m[strings.ToLower(i18n.Tr(en, name))] = true, true, true
	}
	return m
}()

// withUniqueName runs write, which stores name; a name in use, also by a built-in role, is a 409.
func withUniqueName(ctx context.Context, name string, write func() error) error {
	taken := func() error {
		return apperr.New(apperr.CodeRoleNameTaken, i18n.Tr(ctx, "Nama role {0} sudah dipakai. Pilih nama lain.", name), nil)
	}
	if reservedNames[strings.ToLower(name)] {
		return taken()
	}
	err := write()
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == uniqueViolation && pg.ConstraintName == nameConstraint {
		return taken()
	}
	return err
}

// CreateRole is createRole.
func (s *Service) CreateRole(ctx context.Context, in RoleFields, actor string) (Data, error) {
	b := make([]byte, roleIDBytes)
	_, _ = rand.Read(b) // never fails (crypto/rand doc)
	id := "c_" + hex.EncodeToString(b)
	role := in
	role.Keys = slices.Clone(in.Keys)[:0]
	for _, k := range in.Keys {
		if !slices.Contains(role.Keys, k) {
			role.Keys = append(role.Keys, k)
		}
	}
	entry := RoleInput{ID: id, Keys: role.Keys, HomeKey: role.HomeKey}
	err := withUniqueName(ctx, role.Name, func() error {
		return pgx.BeginFunc(ctx, s.core.Pool(), func(tx pgx.Tx) error {
			if err := lockRoles(ctx, tx); err != nil {
				return err
			}
			if _, issues := Validate(access.Map{id: {HomeKey: role.HomeKey}}, []RoleInput{entry}, navPageKeys); len(issues) > 0 {
				return invalid(ctx, issues, map[string]string{id: role.Name})
			}
			if err := insertRole(ctx, tx, id, role); err != nil {
				return err
			}
			if err := writeRoleAccess(ctx, tx, entry, actor); err != nil {
				return err
			}
			return insertAudit(ctx, tx, actor, actionRoleCreate, id, role)
		})
	})
	if err != nil {
		return Data{}, err
	}
	s.core.AnnounceAccess(ctx)
	return s.Get(ctx)
}

// lockCustomRole locks every role, then reads one custom role. A built-in role and one that does not exist are refused.
func lockCustomRole(ctx context.Context, tx pgx.Tx, id string) (RoleFields, error) {
	if err := lockRoles(ctx, tx); err != nil {
		return RoleFields{}, err
	}
	m, roles, err := auth.LoadRoles(ctx, tx)
	if err != nil {
		return RoleFields{}, err
	}
	i := slices.IndexFunc(roles, func(r auth.Role) bool { return r.ID == id })
	if i < 0 {
		return RoleFields{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Role"))
	}
	if roles[i].IsBuiltin {
		return RoleFields{}, apperr.New(apperr.CodeRoleBuiltin,
			i18n.Tr(ctx, "Role bawaan tidak bisa diubah namanya atau dihapus."), nil)
	}
	return RoleFields{Name: roles[i].Name, BaseRole: roles[i].BaseRole, Keys: m[id].Keys, HomeKey: m[id].HomeKey}, nil
}

// RoleEdit is the `data` of a role_update: the role after it and the name and base role before.
type RoleEdit struct {
	RoleFields
	PreviousName     string `json:"previousName"`
	PreviousBaseRole string `json:"previousBaseRole"`
}

// UpdateRole is updateRole: the name and the base role, with the version check of Save. The menus and the home page go
// through Save. Nothing changed: nothing is written.
func (s *Service) UpdateRole(ctx context.Context, id, name, baseRole string, version int64, actor string) (Data, error) {
	changed := false
	err := withUniqueName(ctx, name, func() error {
		return pgx.BeginFunc(ctx, s.core.Pool(), func(tx pgx.Tx) error {
			role, err := lockCustomRole(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := assertFresh(ctx, tx, version); err != nil {
				return err
			}
			if role.Name == name && role.BaseRole == baseRole {
				return nil
			}
			if err := renameRole(ctx, tx, id, name, baseRole, actor); err != nil {
				return err
			}
			changed = true
			edit := RoleEdit{RoleFields: role, PreviousName: role.Name, PreviousBaseRole: role.BaseRole}
			edit.Name, edit.BaseRole = name, baseRole
			return insertAudit(ctx, tx, actor, actionRoleUpdate, id, edit)
		})
	})
	if err != nil {
		return Data{}, err
	}
	if changed {
		s.core.AnnounceAccess(ctx)
	}
	return s.Get(ctx)
}

// DeleteRole is deleteRole: refused while an account on any site has the role, also through inactive access.
func (s *Service) DeleteRole(ctx context.Context, id, actor string) (Data, error) {
	name := ""
	err := pgx.BeginFunc(ctx, s.core.Pool(), func(tx pgx.Tx) error {
		role, err := lockCustomRole(ctx, tx, id)
		if err != nil {
			return err
		}
		name = role.Name
		if err := deleteRole(ctx, tx, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, actor, actionRoleDelete, id, role)
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == restrictViolation {
		n, err := usedBy(ctx, s.core.Pool(), id)
		if err != nil {
			return Data{}, err
		}
		return Data{}, apperr.New(apperr.CodeRoleInUse, i18n.Tr(ctx,
			"Role {0} masih dipakai {1} akun, termasuk akses yang nonaktif. Ganti role akun itu dulu di halaman Pengguna.", name, n), nil)
	}
	if err != nil {
		return Data{}, err
	}
	s.core.AnnounceAccess(ctx)
	return s.Get(ctx)
}

// History is history: the last changes, newest first.
func (s *Service) History(ctx context.Context) ([]HistoryItem, error) {
	return listHistory(ctx, s.core.Pool(), historyLimit)
}
