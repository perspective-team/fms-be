package useradmin

import (
	"slices"

	"github.com/perspective-team/fms-be/internal/access"
)

// Why an action is refused (old UserDenial).
const (
	denyDemoActor       = "demo_actor"
	denyNotAdmin        = "not_admin"
	denyNotVisible      = "not_visible"
	denySelf            = "self"
	denyTargetGlobal    = "target_global"
	denyTargetDemo      = "target_demo"
	denyOtherSite       = "other_site"
	denyDeveloperOnly   = "developer_only"
	denyPasswordPending = "password_pending"
)

// denialText is DENIAL_TEXT of A:lib/user-text.ts.
var denialText = map[string]string{
	denyDemoActor:       "Akun demo hanya bisa melihat. Masuk dengan akun sendiri untuk mengubah pengguna.",
	denyNotAdmin:        "Hanya admin yang bisa mengelola pengguna. Minta admin kalau ada akun yang perlu diubah.",
	denyNotVisible:      "Akun atau site tidak ditemukan. Muat ulang halaman lalu coba lagi.",
	denySelf:            "Akun sendiri tidak bisa diubah di sini. Minta admin lain yang mengubahnya.",
	denyTargetGlobal:    "Akun ini membuka semua site, jadi aksesnya tidak diatur per site. Yang lain hanya bisa diubah developer.",
	denyTargetDemo:      "Akun demo memakai password demo dan tidak bisa membuka semua site. Buat akun baru untuk orangnya.",
	denyOtherSite:       "Akun ini juga dipakai di site lain. Minta admin pusat yang mengubahnya.",
	denyDeveloperOnly:   "Hanya developer yang bisa mengatur role semua site.",
	denyPasswordPending: "Password akun ini masih sementara. Minta orangnya masuk dan mengganti password dulu, lalu coba lagi. Untuk akun baru, beri semua site sekaligus saat akun dibuat.",
}

type actionKind int

const (
	actCreate actionKind = iota
	actGrant
	actStatus
	actReset
	actGlobalRole
)

// action is one change of an account (old UserAction).
type action struct {
	kind       actionKind
	siteIDs    []string // create
	siteID     string   // grant
	isActive   *bool    // grant: nil is unchanged, or active for a site without a row
	globalRole *string  // create, global role
}

// actor is who asks (old UserActor).
type actor struct {
	ID         string
	GlobalRole *string
	IsDemo     bool
	// AdminSites are the active sites where the account has active access as `admin`; a custom role does not count.
	AdminSites []string
}

// grant is a row of core.account_site.
type grant struct {
	SiteID   string `json:"siteId"`
	RoleID   string `json:"roleId"`
	IsActive bool   `json:"isActive"`
}

// account is an account with every access row, the inactive ones too, not filtered for the caller.
type account struct {
	ID, FullName       string
	Title              *string
	IsActive           bool
	GlobalRole         *string
	IsDemo             bool
	MustChangePassword bool // still the temporary password, which the admin who made it knows
	Grants             []grant
}

// denial is userDenial (D:user-admin.ts): the first reason that fits, "" when allowed. t nil is a new account, or one that
// does not exist.
func denial(a actor, t *account, act action) string {
	switch {
	case a.IsDemo:
		return denyDemoActor
	case a.GlobalRole == nil && len(a.AdminSites) == 0:
		return denyNotAdmin
	case t == nil && act.kind != actCreate, a.GlobalRole == nil && !managesAll(a, t, act):
		return denyNotVisible
	}
	isDeveloper := a.GlobalRole != nil && *a.GlobalRole == access.RoleDeveloper
	if !isDeveloper && (act.kind == actGlobalRole || act.kind == actCreate && act.globalRole != nil) {
		return denyDeveloperOnly
	}
	if t == nil {
		return ""
	}
	return targetDenial(a, *t, act, isDeveloper)
}

// managesAll reports whether an admin of single sites manages every site of the action. An account that opens every site
// is not in the list of such an admin, so a direct call does not give it away either.
func managesAll(a actor, t *account, act action) bool {
	manages := func(siteID string) bool { return slices.Contains(a.AdminSites, siteID) }
	if t != nil && (t.GlobalRole != nil || !slices.ContainsFunc(t.Grants, func(g grant) bool { return manages(g.SiteID) })) {
		return false
	}
	switch act.kind {
	case actGrant:
		return manages(act.siteID)
	case actCreate:
		return !slices.ContainsFunc(act.siteIDs, func(id string) bool { return !manages(id) })
	default:
		return true
	}
}

func targetDenial(a actor, t account, act action, isDeveloper bool) string {
	switch {
	case a.ID == t.ID:
		return denySelf
	case t.GlobalRole != nil && (act.kind == actGrant || !isDeveloper):
		return denyTargetGlobal
	case a.GlobalRole == nil && (act.kind == actStatus || act.kind == actReset) &&
		slices.ContainsFunc(t.Grants, func(g grant) bool { return !slices.Contains(a.AdminSites, g.SiteID) }):
		return denyOtherSite
	case t.IsDemo && (act.kind == actReset || act.kind == actGlobalRole):
		return denyTargetDemo
	case t.MustChangePassword && opensMore(t, act):
		return denyPasswordPending
	}
	return ""
}

// opensMore: the admin who made the account knows its temporary password, so one more site would open for that admin too,
// not only for the person.
func opensMore(t account, act action) bool {
	if act.kind == actGlobalRole { // developer to central admin takes access away
		return act.globalRole != nil && (*act.globalRole == access.RoleDeveloper || t.GlobalRole == nil)
	}
	if act.kind != actGrant {
		return false
	}
	i := slices.IndexFunc(t.Grants, func(g grant) bool { return g.SiteID == act.siteID })
	opens := i < 0
	if act.isActive != nil {
		opens = *act.isActive
	}
	return opens && (i < 0 || !t.Grants[i].IsActive) &&
		slices.ContainsFunc(t.Grants, func(g grant) bool { return g.SiteID != act.siteID })
}
