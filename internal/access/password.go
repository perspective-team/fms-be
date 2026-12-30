package access

import (
	"regexp"
	"strconv"
	"unicode/utf16"
)

const (
	passwordMinLength = 12
	passwordMaxBytes  = 72 // bcrypt reads no more
)

// usernameRE is USERNAME_RE (D:password.ts).
var usernameRE = regexp.MustCompile(`^[a-z0-9._-]{3,32}$`)

// ValidUsername reports whether id may be the username of a control room account.
func ValidUsername(id string) bool { return usernameRE.MatchString(id) }

// PasswordProblem is why a new password is refused, in Indonesian without the subject, "" when it is usable
// (passwordProblem, D:password.ts).
func PasswordProblem(pw string) string {
	switch {
	case len(utf16.Encode([]rune(pw))) < passwordMinLength: // JS string length
		return "minimal " + strconv.Itoa(passwordMinLength) + " karakter"
	case len(pw) > passwordMaxBytes:
		return "maksimal " + strconv.Itoa(passwordMaxBytes) + " byte"
	}
	return ""
}

// GlobalRole reports whether the role opens every site: it is kept in core.account.global_role, without a row in
// core.account_site (isGlobalRole, DB:seed/user.ts).
func GlobalRole(role string) bool { return role == RoleDeveloper || role == RoleCentralAdmin }
