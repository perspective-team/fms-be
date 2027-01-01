package database

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// The database accounts of the old repo: one for schema core and one per site, which sees only its own schema and the
// views on core.
const (
	CoreAccount       = "fms_core"
	siteAccountPrefix = "fms_site_"
	coreSchema        = "core"
	sharedSchema      = "public" // the extensions
)

// errURL drops the cause on purpose: url.Error repeats the whole URL, password included.
var errURL = errors.New("DATABASE_URL is not a valid URL")

// SiteAccount is the database account of one site.
func SiteAccount(siteID string) string { return siteAccountPrefix + siteID }

// PasswordEnv is the setting that holds the password of an account: FMS_DB_PASSWORD_CORE or FMS_DB_PASSWORD_<SITE>.
func PasswordEnv(account string) string {
	name := strings.TrimPrefix(strings.TrimPrefix(account, siteAccountPrefix), "fms_")
	return "FMS_DB_PASSWORD_" + strings.ToUpper(name)
}

// Password reads the password of an account from the settings. There is no default, so a server can never run with a
// known one by accident.
func Password(getenv func(string) string, account string) (string, error) {
	key := PasswordEnv(account)
	if pw := getenv(key); pw != "" {
		return pw, nil
	}
	return "", fmt.Errorf("%s belum diisi. Isi password akun database %s di .env", key, account)
}

// CoreURL is base (host and database of DATABASE_URL) opened as the core account.
func CoreURL(base, password string) (string, error) {
	return accountURL(base, CoreAccount, password, coreSchema)
}

// SiteURL is base opened as the account of one site, with its schema first in the search path.
func SiteURL(base, siteID, password string) (string, error) {
	return accountURL(base, SiteAccount(siteID), password, siteID)
}

func accountURL(base, account, password, schema string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", errURL
	}
	u.User = url.UserPassword(account, password)
	return withQuery(u, "search_path", schema+","+sharedSchema), nil
}

// CoreAdminURL is base as its own user (superuser) with schema core first.
func CoreAdminURL(base string) (string, error) { return SchemaURL(base, coreSchema) }

// SchemaURL is base as its own user (superuser) with one schema first.
func SchemaURL(base, schema string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", errURL
	}
	return withQuery(u, "search_path", schema+","+sharedSchema), nil
}

// AsRole is base as its own user (superuser) switched to another account, whose rights then apply. Tests use it, so
// they never set the password of an account that every database of the server shares.
func AsRole(base, account, schema string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", errURL
	}
	withRole := withQuery(u, "role", account)
	if u, err = url.Parse(withRole); err != nil {
		return "", errURL
	}
	return withQuery(u, "search_path", schema+","+sharedSchema), nil
}

func withQuery(u *url.URL, key, value string) string {
	q := u.Query()
	q.Set(key, value)
	c := *u
	c.RawQuery = q.Encode()
	return c.String()
}
