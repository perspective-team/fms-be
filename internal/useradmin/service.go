package useradmin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/site"
)

const (
	// opTimeout bounds one request on the database, the wait for another change included.
	opTimeout     = 15 * time.Second
	bcryptCost    = 10
	passwordBytes = 9 // 12 characters of base64url

	entityAccount = "account"
)

// roleRank is ROLE_RANK: the built-in roles, the most powerful first.
var roleRank = []string{
	access.RoleDeveloper, access.RoleCentralAdmin, access.RoleAdmin, access.RoleOwner,
	"manager", "dispatcher", "safety", "maintenance",
}

// Service manages the accounts of schema core. Every method takes the account of the caller and decides itself what that
// account may do. Safe for concurrent use.
type Service struct{ core *auth.Core }

// NewService returns a Service.
func NewService(core *auth.Core) *Service { return &Service{core: core} }

func denied(ctx context.Context, code string) error {
	message := i18n.Tr(ctx, denialText[code])
	switch code {
	case denyNotVisible:
		return apperr.New(apperr.CodeNotFound, message, nil)
	case denySelf, denyOtherSite, denyTargetDemo, denyPasswordPending:
		return apperr.Conflict(message)
	}
	return apperr.New(apperr.CodeForbidden, message, nil)
}

// scope is the caller and the active sites it manages, in menu order.
type scope struct {
	actor
	sites []site.Row
}

func readScope(ctx context.Context, db DBTX, id string) (scope, error) {
	acc, err := readAccount(ctx, db, id)
	switch {
	case err != nil:
		return scope{}, err
	case acc == nil || !acc.IsActive:
		return scope{}, apperr.Unauthorized(ctx)
	case acc.MustChangePassword:
		return scope{}, auth.PasswordChangeRequired(ctx)
	}
	all, err := site.All(ctx, db)
	if err != nil {
		return scope{}, err
	}
	s := scope{actor: actor{ID: id, GlobalRole: acc.GlobalRole, IsDemo: acc.IsDemo}}
	for _, row := range all {
		admin := slices.ContainsFunc(acc.Grants, func(g grant) bool {
			return g.SiteID == row.ID && g.IsActive && g.RoleID == access.RoleAdmin
		})
		if !row.IsActive || acc.GlobalRole == nil && !admin {
			continue
		}
		s.sites = append(s.sites, row)
		if acc.GlobalRole == nil {
			s.AdminSites = append(s.AdminSites, row.ID)
		}
	}
	return s, nil
}

func (s scope) manages(siteID string) bool {
	return slices.ContainsFunc(s.sites, func(r site.Row) bool { return r.ID == siteID })
}

// row is toRow: the account as this caller may see it; its access outside the sites of the caller is only `otherSites`.
func (s scope) row(a account) UserAdminRowDTO {
	out := UserAdminRowDTO{
		ID: a.ID, FullName: a.FullName, Title: a.Title, IsActive: a.IsActive, GlobalRole: a.GlobalRole, IsDemo: a.IsDemo,
		MustChangePassword: a.MustChangePassword, Grants: []UserGrantDTO{},
	}
	for _, g := range a.Grants {
		if s.manages(g.SiteID) {
			out.Grants = append(out.Grants, UserGrantDTO(g))
		}
	}
	out.OtherSites = len(out.Grants) < len(a.Grants)
	deny := func(act action) *string {
		if code := denial(s.actor, &a, act); code != "" {
			return &code
		}
		return nil
	}
	off, first := false, ""
	if len(s.sites) > 0 {
		first = s.sites[0].ID
	}
	out.Denied = UserDeniedDTO{
		// a change of access that is there; adding a site is judged when it is sent
		Grant:  deny(action{kind: actGrant, siteID: first, isActive: &off}),
		Status: deny(action{kind: actStatus}), Reset: deny(action{kind: actReset}), GlobalRole: deny(action{kind: actGlobalRole}),
	}
	return out
}

// List is list: a demo admin may look, so this is not denial.
func (s *Service) List(ctx context.Context, callerID string) (UsersDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	db := s.core.Pool()
	sc, err := readScope(ctx, db, callerID)
	if err != nil {
		return UsersDTO{}, err
	}
	if sc.GlobalRole == nil && len(sc.AdminSites) == 0 {
		return UsersDTO{}, denied(ctx, denyNotAdmin)
	}
	_, roles, err := auth.LoadRoles(ctx, db)
	if err != nil {
		return UsersDTO{}, err
	}
	accounts, err := listAccounts(ctx, db, "", sc.AdminSites) // nil for a global role: every account
	if err != nil {
		return UsersDTO{}, err
	}
	out := UsersDTO{
		Me:    UserMeDTO{ID: sc.ID, GlobalRole: sc.GlobalRole, CanEdit: !sc.IsDemo},
		Sites: make([]UserSiteDTO, len(sc.sites)), Roles: []UserRoleDTO{}, Users: make([]UserAdminRowDTO, len(accounts)),
	}
	for i, r := range sc.sites {
		out.Sites[i] = UserSiteDTO{ID: r.ID, Name: r.Name}
	}
	// stable: a custom role stays right below its base role
	slices.SortStableFunc(roles, func(a, b auth.Role) int {
		return slices.Index(roleRank, a.BaseRole) - slices.Index(roleRank, b.BaseRole)
	})
	for _, r := range roles {
		if !access.GlobalRole(r.ID) {
			out.Roles = append(out.Roles, UserRoleDTO{ID: r.ID, Name: r.Name})
		}
	}
	for i, a := range accounts {
		out.Users[i] = sc.row(a)
	}
	return out, nil
}

// asCaller runs fn after every other change of an account, with the caller read inside the lock. One active developer is
// always left without counting: only an active developer can change a developer, never itself, and is read after the lock.
func (s *Service) asCaller(ctx context.Context, callerID string, fn func(context.Context, pgx.Tx, scope) error) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.core.Pool(), func(tx pgx.Tx) error {
		if err := lockAccounts(ctx, tx); err != nil {
			return err
		}
		sc, err := readScope(ctx, tx, callerID)
		if err != nil {
			return err
		}
		return fn(ctx, tx, sc)
	})
}

// checkGrants: the site exists, is active and managed by the caller, the role is one that can be given per site.
func checkGrants(ctx context.Context, tx pgx.Tx, sc scope, grants []grant) error {
	ids := make([]string, len(grants))
	for i, g := range grants {
		if !sc.manages(g.SiteID) {
			return denied(ctx, denyNotVisible)
		}
		ids[i] = g.RoleID
	}
	roles, err := lockSiteRoles(ctx, tx, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !slices.Contains(roles, id) {
			return apperr.BadRequest(i18n.Tr(ctx, "Role yang dipilih tidak bisa diberikan. Muat ulang halaman lalu pilih role lain."))
		}
	}
	return nil
}

func (s scope) audit(ctx context.Context, tx pgx.Tx, act, id, siteID string, data any) error {
	return auth.InsertCoreAudit(ctx, tx, auth.CoreAudit{SiteID: siteID, Actor: s.ID, Action: act, Entity: entityAccount, EntityID: id, Data: data})
}

// change is change: read the target, check the rule, write, and answer with the new row.
func (s *Service) change(
	ctx context.Context, callerID, id string, act action, write func(context.Context, pgx.Tx, scope, account) error,
) (row UserAdminRowDTO, err error) {
	err = s.asCaller(ctx, callerID, func(ctx context.Context, tx pgx.Tx, sc scope) error {
		target, err := lockAccount(ctx, tx, id)
		if err != nil {
			return err
		}
		if code := denial(sc.actor, target, act); code != "" {
			return denied(ctx, code)
		}
		if err := write(ctx, tx, sc, *target); err != nil {
			return err
		}
		row, err = sc.read(ctx, tx, id)
		return err
	})
	return row, err
}

func (s scope) read(ctx context.Context, tx pgx.Tx, id string) (UserAdminRowDTO, error) {
	acc, err := readAccount(ctx, tx, id)
	if err != nil {
		return UserAdminRowDTO{}, err
	}
	if acc == nil {
		return UserAdminRowDTO{}, denied(ctx, denyNotVisible)
	}
	return s.row(*acc), nil
}

// temporaryPassword makes a password that is only ever in the answer. The hash is made before the transaction: it is slow,
// and everybody waits for the lock. Who may clearly not do this is refused first, the full rule is checked in the lock.
func (s *Service) temporaryPassword(ctx context.Context, callerID string) (password, hash string, err error) {
	sc, err := readScope(ctx, s.core.Pool(), callerID)
	if err != nil {
		return "", "", err
	}
	if code := denial(sc.actor, nil, action{kind: actCreate}); code != "" {
		return "", "", denied(ctx, code)
	}
	b := make([]byte, passwordBytes)
	_, _ = rand.Read(b) // never fails
	password = base64.RawURLEncoding.EncodeToString(b)
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return password, string(h), err
}

// NewUser is a checked createUserSchema.
type NewUser struct {
	Username, FullName string
	Title, GlobalRole  *string
	Grants             []grant
}

// Create is create.
func (s *Service) Create(ctx context.Context, callerID string, u NewUser) (UserPasswordDTO, error) {
	password, hash, err := s.temporaryPassword(ctx, callerID)
	if err != nil {
		return UserPasswordDTO{}, err
	}
	out := UserPasswordDTO{TemporaryPassword: password}
	err = s.asCaller(ctx, callerID, func(ctx context.Context, tx pgx.Tx, sc scope) error {
		type given struct {
			SiteID string `json:"siteId"`
			RoleID string `json:"roleId"`
		}
		siteIDs, grants := make([]string, len(u.Grants)), make([]given, len(u.Grants))
		for i, g := range u.Grants {
			siteIDs[i], grants[i] = g.SiteID, given{g.SiteID, g.RoleID}
		}
		if code := denial(sc.actor, nil, action{kind: actCreate, siteIDs: siteIDs, globalRole: u.GlobalRole}); code != "" {
			return denied(ctx, code)
		}
		if err := checkGrants(ctx, tx, sc, u.Grants); err != nil {
			return err
		}
		ok, err := insertAccount(ctx, tx, u, hash)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.New(apperr.CodeUsernameTaken, i18n.Tr(ctx, "Username {0} sudah dipakai. Pilih username lain.", u.Username), nil)
		}
		for _, g := range u.Grants {
			if err := saveGrant(ctx, tx, u.Username, grant{SiteID: g.SiteID, RoleID: g.RoleID, IsActive: true}); err != nil {
				return err
			}
		}
		if err := sc.audit(ctx, tx, "user_create", u.Username, "", struct {
			FullName   string  `json:"fullName"`
			Title      *string `json:"title"`
			GlobalRole *string `json:"globalRole"`
			Grants     []given `json:"grants"`
		}{u.FullName, u.Title, u.GlobalRole, grants}); err != nil {
			return err
		}
		out.User, err = sc.read(ctx, tx, u.Username)
		return err
	})
	if err != nil {
		return UserPasswordDTO{}, err
	}
	return out, nil
}

// fromTo is the audit data of a change of one value.
type fromTo[T any] struct {
	From T `json:"from"`
	To   T `json:"to"`
}

// siteAccess is the audit data of access to one site.
type siteAccess struct {
	RoleID   string `json:"roleId"`
	IsActive bool   `json:"isActive"`
}

// SetGrant is setGrant: what is nil keeps the value of the row now, not of the screen of the sender, because another admin
// may just have changed it.
func (s *Service) SetGrant(ctx context.Context, callerID, id, siteID string, roleID *string, isActive *bool) (UserAdminRowDTO, error) {
	act := action{kind: actGrant, siteID: siteID, isActive: isActive}
	return s.change(ctx, callerID, id, act, func(ctx context.Context, tx pgx.Tx, sc scope, target account) error {
		var old *siteAccess
		next := siteAccess{IsActive: true}
		if i := slices.IndexFunc(target.Grants, func(g grant) bool { return g.SiteID == siteID }); i >= 0 {
			next = siteAccess{RoleID: target.Grants[i].RoleID, IsActive: target.Grants[i].IsActive}
			was := next
			old = &was
		}
		if roleID != nil {
			next.RoleID = *roleID
		}
		if isActive != nil {
			next.IsActive = *isActive
		}
		if next.RoleID == "" {
			return apperr.BadRequest(i18n.Tr(ctx, "Pilih role untuk site ini dulu."))
		}
		g := grant{SiteID: siteID, RoleID: next.RoleID, IsActive: next.IsActive}
		if err := checkGrants(ctx, tx, sc, []grant{g}); err != nil {
			return err
		}
		if old != nil && *old == next {
			return nil
		}
		if err := saveGrant(ctx, tx, id, g); err != nil {
			return err
		}
		return sc.audit(ctx, tx, "user_access", id, siteID, fromTo[*siteAccess]{old, &next})
	})
}

// SetStatus is setStatus.
func (s *Service) SetStatus(ctx context.Context, callerID, id string, isActive bool) (UserAdminRowDTO, error) {
	return s.change(ctx, callerID, id, action{kind: actStatus}, func(ctx context.Context, tx pgx.Tx, sc scope, target account) error {
		if target.IsActive == isActive {
			return nil
		}
		if err := setActive(ctx, tx, id, isActive); err != nil {
			return err
		}
		return sc.audit(ctx, tx, "user_status", id, "", fromTo[bool]{target.IsActive, isActive})
	})
}

// SetGlobalRole is setGlobalRole; nil takes the role away and closes every site.
func (s *Service) SetGlobalRole(ctx context.Context, callerID, id string, role *string) (UserAdminRowDTO, error) {
	act := action{kind: actGlobalRole, globalRole: role}
	return s.change(ctx, callerID, id, act, func(ctx context.Context, tx pgx.Tx, sc scope, target account) error {
		same := role == nil && target.GlobalRole == nil || role != nil && target.GlobalRole != nil && *role == *target.GlobalRole
		if same { // without this, taking away a role that is not there would close every site of the account
			return nil
		}
		if err := setGlobalRole(ctx, tx, id, role); err != nil {
			return err
		}
		if role == nil {
			if err := closeAllSites(ctx, tx, id); err != nil {
				return err
			}
		}
		return sc.audit(ctx, tx, "user_global_role", id, "", fromTo[*string]{target.GlobalRole, role})
	})
}

// ResetPassword is resetPassword. Every session of the account ends at once: it carries the stamp of the old hash.
func (s *Service) ResetPassword(ctx context.Context, callerID, id string) (UserPasswordDTO, error) {
	password, hash, err := s.temporaryPassword(ctx, callerID)
	if err != nil {
		return UserPasswordDTO{}, err
	}
	row, err := s.change(ctx, callerID, id, action{kind: actReset}, func(ctx context.Context, tx pgx.Tx, sc scope, _ account) error {
		if err := setTemporaryPassword(ctx, tx, id, hash); err != nil {
			return err
		}
		return sc.audit(ctx, tx, "user_password_reset", id, "", struct{}{})
	})
	if err != nil {
		return UserPasswordDTO{}, err
	}
	return UserPasswordDTO{User: row, TemporaryPassword: password}, nil
}
