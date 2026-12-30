package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// QuickLogin is the switch of the demo accounts, for every site: off, a demo account cannot log in and its sessions are
// not valid (old QuickLogin).
type QuickLogin struct {
	Enabled   bool
	UpdatedBy *string
	UpdatedAt *time.Time
}

// QuickUser is a demo account of the login page.
type QuickUser struct {
	ID, FullName string
	Title        *string
}

// QuickLogin is loadQuickLogin.
func (c *Core) QuickLogin(ctx context.Context) (QuickLogin, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(c.pool).CoreQuickLogin(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return QuickLogin{}, nil
	}
	if err != nil {
		return QuickLogin{}, fmt.Errorf("auth: masuk cepat: %w", err)
	}
	return QuickLogin{Enabled: r.QuickLoginEnabled, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt}, nil
}

// QuickUsers is listQuickLogins.
func (c *Core) QuickUsers(ctx context.Context) ([]QuickUser, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(c.pool).CoreQuickLogins(ctx)
	if err != nil {
		return nil, fmt.Errorf("auth: akun masuk cepat: %w", err)
	}
	out := make([]QuickUser, len(rows))
	for i, r := range rows {
		out[i] = QuickUser(r)
	}
	return out, nil
}

// SetQuickLogin is setQuickLogin: the switch and its audit row together; the value it already has writes nothing.
func (c *Core) SetQuickLogin(ctx context.Context, enabled bool, actor string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := q.CoreEnsureSetting(ctx); err != nil {
			return fmt.Errorf("auth: masuk cepat: %w", err)
		}
		// locked: of two people pressing at once the second sees the new value and writes nothing
		now, err := q.CoreLockQuickLogin(ctx)
		if err != nil {
			return fmt.Errorf("auth: masuk cepat: %w", err)
		}
		if now == enabled {
			return nil
		}
		if err := q.CoreSetQuickLogin(ctx, dbgen.CoreSetQuickLoginParams{Enabled: enabled, Actor: actor}); err != nil {
			return fmt.Errorf("auth: masuk cepat: %w", err)
		}
		return InsertCoreAudit(ctx, tx, CoreAudit{
			Actor: actor, Action: "quick_login_update", Entity: "app_setting", EntityID: "quick_login",
			Data: struct {
				From bool `json:"from"`
				To   bool `json:"to"`
			}{now, enabled},
		})
	})
}
