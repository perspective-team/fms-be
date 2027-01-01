package seed

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/access"
)

//go:embed data/users.json
var usersJSON []byte

type usersFile struct {
	PasswordDemo string     `json:"password_demo"`
	Users        []seedUser `json:"users"`
}

type seedUser struct {
	Username    string  `json:"username"`
	Name        string  `json:"name"`
	Role        string  `json:"role"`
	Title       *string `json:"title"`
	PasswordEnv string  `json:"password_env"` // empty: a demo account with the demo password
}

// DemoPassword is demoPassword: the password of the demo accounts, the same on every site. The login page shows it while the
// quick login is on.
func DemoPassword() (string, error) {
	var f usersFile
	if err := json.Unmarshal(usersJSON, &f); err != nil {
		return "", fmt.Errorf("users.json: %w", err)
	}
	return f.PasswordDemo, nil
}

// Skipped is an account the seed did not create, with the reason.
type Skipped struct{ Username, Reason string }

// Accounts creates the accounts of users.json in schema core and gives the demo ones access to the site. It never
// changes an account or an access that exists (seedAccounts, DB:seed/accounts.ts). core is a pool of the core account.
func Accounts(ctx context.Context, core *pgxpool.Pool, siteID string, getenv func(string) string) (int64, []Skipped, error) {
	var f usersFile
	if err := json.Unmarshal(usersJSON, &f); err != nil {
		return 0, nil, fmt.Errorf("users.json: %w", err)
	}
	demoHash, err := hashPassword(f.PasswordDemo)
	if err != nil {
		return 0, nil, err
	}
	var created int64
	var skipped []Skipped
	for _, u := range f.Users {
		hash, demo := demoHash, u.PasswordEnv == ""
		if !demo {
			exists, err := accountExists(ctx, core, u.Username)
			if err != nil {
				return created, skipped, err
			}
			if exists { // an account that exists needs no password from the settings
				continue
			}
			if reason := passwordEnvProblem(u.PasswordEnv, getenv(u.PasswordEnv)); reason != "" {
				skipped = append(skipped, Skipped{u.Username, reason})
				continue
			}
			if hash, err = hashPassword(getenv(u.PasswordEnv)); err != nil {
				return created, skipped, err
			}
		}
		n, err := insertAccount(ctx, core, siteID, u, hash, demo)
		if err != nil {
			return created, skipped, err
		}
		created += n
	}
	return created, skipped, nil
}

func passwordEnvProblem(env, pw string) string {
	if pw == "" {
		return env + " kosong di .env"
	}
	if p := access.PasswordProblem(pw); p != "" {
		return env + " " + p
	}
	return ""
}

func hashPassword(pw string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost) // 10, like bcryptjs in the old seed
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}
