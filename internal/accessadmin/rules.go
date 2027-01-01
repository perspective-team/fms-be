package accessadmin

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// RoleInput is the access one role is saved with (old AccessRoleInput).
type RoleInput struct {
	ID      string
	Keys    []string
	HomeKey string
}

// Change is what a save changes for one role (old RoleChange).
type Change struct {
	RoleID   string
	Added    []string
	Removed  []string
	HomeFrom string
	HomeTo   string
	RoleName string // only for a custom role
}

// Issue codes of a refused save (old AccessIssueCode).
const (
	issueNoMenu         = "no_menu"
	issueHomeNotChecked = "home_not_checked"
	issueLockedKey      = "locked_key"
	issueFullAccessRole = "full_access_role"
	issueDuplicateRole  = "duplicate_role"
	issueUnknownRole    = "unknown_role"
)

// Issue is one reason a save is refused (old AccessIssue); Key is only set for a locked key.
type Issue struct {
	RoleID, Code, Key string
}

// catalogOrder sorts a key list in catalog order without duplicates (old byCatalog; a key outside the catalog sorts
// first, like `ORDER.get(a) ?? 0`, and the sort is stable like JS). Never nil.
func catalogOrder(keys []string) []string {
	out := []string{}
	for _, k := range keys {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	slices.SortStableFunc(out, func(a, b string) int {
		return max(slices.Index(access.Catalog, a), 0) - max(slices.Index(access.Catalog, b), 0)
	})
	return out
}

// lockedFor is accessLockedFor: the key is locked to other roles than this one.
func lockedFor(key, role string) bool {
	to := access.LockedTo(key)
	return to != nil && !slices.Contains(to, role)
}

// diff is diffAccess: the changes against the current map in input order; a role without a change is left out.
func diff(current access.Map, input []RoleInput) []Change {
	out := []Change{}
	for _, in := range input {
		before, ok := current[in.ID]
		if !ok {
			before = access.Entry{HomeKey: in.HomeKey}
		}
		next := catalogOrder(in.Keys)
		c := Change{RoleID: in.ID, Added: []string{}, Removed: []string{}, HomeFrom: before.HomeKey, HomeTo: in.HomeKey}
		for _, k := range next {
			if !slices.Contains(before.Keys, k) {
				c.Added = append(c.Added, k)
			}
		}
		for _, k := range catalogOrder(before.Keys) {
			if !slices.Contains(next, k) {
				c.Removed = append(c.Removed, k)
			}
		}
		if len(c.Added) == 0 && len(c.Removed) == 0 && before.HomeKey == in.HomeKey {
			continue
		}
		out = append(out, c)
	}
	return out
}

// Validate is validateAccessSave: the issues of the first problem of each role (input order, one per role), or the
// changes. pageKeys are the keys that have a page (old PAGE_KEYS: every key of the catalog today).
func Validate(current access.Map, input []RoleInput, pageKeys []string) (changes []Change, issues []Issue) {
	count := map[string]int{}
	for _, r := range input {
		count[r.ID]++
	}
	reported := map[string]bool{}
	for _, r := range input {
		if reported[r.ID] {
			continue
		}
		reported[r.ID] = true
		if count[r.ID] > 1 {
			issues = append(issues, Issue{RoleID: r.ID, Code: issueDuplicateRole})
		} else if i := checkRole(current, r, pageKeys); i != nil {
			issues = append(issues, *i)
		}
	}
	if len(issues) > 0 {
		return nil, issues
	}
	return diff(current, input), nil
}

// checkRole is the first problem of one role, nil when it can be saved.
func checkRole(current access.Map, r RoleInput, pageKeys []string) *Issue {
	entry, known := current[r.ID]
	switch {
	case !known:
		return &Issue{RoleID: r.ID, Code: issueUnknownRole}
	case entry.FullAccess:
		return &Issue{RoleID: r.ID, Code: issueFullAccessRole}
	}
	keys := catalogOrder(r.Keys)
	if i := slices.IndexFunc(keys, func(k string) bool { return lockedFor(k, r.ID) }); i >= 0 {
		return &Issue{RoleID: r.ID, Code: issueLockedKey, Key: keys[i]}
	}
	pages := slices.DeleteFunc(keys, func(k string) bool { return !slices.Contains(pageKeys, k) })
	switch {
	case len(pages) == 0:
		return &Issue{RoleID: r.ID, Code: issueNoMenu}
	case !slices.Contains(pages, r.HomeKey):
		return &Issue{RoleID: r.ID, Code: issueHomeNotChecked}
	}
	return nil
}

// keyLabel is keyLabel of access-text.ts: the catalog label in the request language.
func keyLabel(ctx context.Context, key string) string {
	if l, ok := keyLabels[key]; ok {
		return i18n.Tr(ctx, l)
	}
	return i18n.Tr(ctx, key)
}

// roleLabel is roleLabel of access-text.ts: the translated name of a built-in role, the own name of a custom one, else
// the id.
func roleLabel(ctx context.Context, role, name string) string {
	if n, ok := roleNames[role]; ok {
		return i18n.Tr(ctx, n)
	}
	return cmp.Or(name, role)
}

// lockedRoles is the roles that may own a locked key: `Admin, Admin pusat, dan Developer`.
func lockedRoles(ctx context.Context, key string) string {
	var names []string
	for _, r := range access.LockedTo(key) {
		names = append(names, roleLabel(ctx, r, ""))
	}
	return i18n.List(ctx, names)
}

// issueText is issueText of access-text.ts; name is the name of a custom role.
func issueText(ctx context.Context, i Issue, name string) string {
	role := roleLabel(ctx, i.RoleID, name)
	switch i.Code {
	case issueNoMenu:
		return i18n.Tr(ctx, "{0}: pilih minimal satu menu.", role)
	case issueHomeNotChecked:
		return i18n.Tr(ctx, "{0}: halaman awal harus menu yang dicentang.", role)
	case issueLockedKey:
		return i18n.Tr(ctx, "{0}: menu {1} khusus {2}.", role, keyLabel(ctx, i.Key), lockedRoles(ctx, i.Key))
	case issueFullAccessRole:
		return i18n.Tr(ctx, "{0} selalu punya semua akses dan tidak bisa diubah.", role)
	case issueUnknownRole:
		return i18n.Tr(ctx, "Role {0} sudah tidak ada. Muat ulang lalu coba lagi.", role)
	default: // issueDuplicateRole
		return i18n.Tr(ctx, "{0} dikirim dua kali. Muat ulang lalu coba lagi.", role)
	}
}

// invalid is ACCESS_INVALID with the texts of the issues; names has the names of the custom roles by id.
func invalid(ctx context.Context, issues []Issue, names map[string]string) *apperr.Error {
	parts := make([]string, len(issues))
	for n, i := range issues {
		parts[n] = issueText(ctx, i, names[i.RoleID])
	}
	return apperr.New(apperr.CodeAccessInvalid, strings.Join(parts, " "), nil)
}
