package accessadmin

import (
	"context"
	"slices"
	"strings"

	"github.com/perspective-team/fms-be/internal/access"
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
}

// Issue codes of a refused save (old AccessIssueCode).
const (
	issueNoMenu         = "no_menu"
	issueHomeNotChecked = "home_not_checked"
	issueLockedKey      = "locked_key"
	issueFullAccessRole = "full_access_role"
	issueDuplicateRole  = "duplicate_role"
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

// diff is diffAccess: the change of every role in ROLES order against the current map; a role without a change is left out.
func diff(current access.Map, input []RoleInput) []Change {
	out := []Change{}
	for _, role := range roles {
		i := slices.IndexFunc(input, func(r RoleInput) bool { return r.ID == role })
		if i < 0 {
			continue
		}
		in := input[i]
		before, ok := current[role]
		if !ok {
			before = access.Entry{HomeKey: in.HomeKey}
		}
		next := catalogOrder(in.Keys)
		c := Change{RoleID: role, Added: []string{}, Removed: []string{}, HomeFrom: before.HomeKey, HomeTo: in.HomeKey}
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
			continue
		}
		if current[r.ID].FullAccess {
			issues = append(issues, Issue{RoleID: r.ID, Code: issueFullAccessRole})
			continue
		}
		keys := catalogOrder(r.Keys)
		if i := slices.IndexFunc(keys, func(k string) bool { return lockedFor(k, r.ID) }); i >= 0 {
			issues = append(issues, Issue{RoleID: r.ID, Code: issueLockedKey, Key: keys[i]})
			continue
		}
		pages := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return !slices.Contains(pageKeys, k) })
		if len(pages) == 0 {
			issues = append(issues, Issue{RoleID: r.ID, Code: issueNoMenu})
			continue
		}
		if !slices.Contains(pages, r.HomeKey) {
			issues = append(issues, Issue{RoleID: r.ID, Code: issueHomeNotChecked})
		}
	}
	if len(issues) > 0 {
		return nil, issues
	}
	return diff(current, input), nil
}

// keyLabel is keyLabel of access-text.ts: the catalog label in the request language.
func keyLabel(ctx context.Context, key string) string {
	if l, ok := keyLabels[key]; ok {
		return i18n.Tr(ctx, l)
	}
	return i18n.Tr(ctx, key)
}

// roleLabel is ROLE_LABEL[role] ?? role of access-text.ts.
func roleLabel(ctx context.Context, role string) string {
	if n, ok := roleNames[role]; ok {
		return i18n.Tr(ctx, n)
	}
	return role
}

// issueText is issueText of access-text.ts.
func issueText(ctx context.Context, i Issue) string {
	role := roleLabel(ctx, i.RoleID)
	switch i.Code {
	case issueNoMenu:
		return i18n.Tr(ctx, "{0}: pilih minimal satu menu.", role)
	case issueHomeNotChecked:
		return i18n.Tr(ctx, "{0}: halaman awal harus menu yang dicentang.", role)
	case issueLockedKey:
		key := ""
		if i.Key != "" {
			key = keyLabel(ctx, i.Key)
		}
		return i18n.Tr(ctx, "{0}: menu {1} khusus developer.", role, key)
	case issueFullAccessRole:
		return i18n.Tr(ctx, "{0} selalu punya semua akses dan tidak bisa diubah.", role)
	default: // issueDuplicateRole
		return i18n.Tr(ctx, "{0} dikirim dua kali. Muat ulang lalu coba lagi.", role)
	}
}

// issuesText joins the texts of the issues with one space, the message of ACCESS_INVALID.
func issuesText(ctx context.Context, issues []Issue) string {
	parts := make([]string, len(issues))
	for n, i := range issues {
		parts[n] = issueText(ctx, i)
	}
	return strings.Join(parts, " ")
}
