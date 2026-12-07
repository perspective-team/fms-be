package accessadmin

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	// historyLimit is HISTORY_LIMIT: how many changes the history shows.
	historyLimit = 20
	// notifyTimeout is NOTIFY_TIMEOUT_MS: how long each message after a save may take. The rows are saved by then;
	// other processes catch up through the 30 s reload of the access map.
	notifyTimeout = time.Second
	// eventSiteChanged and siteKindAccess are the UI event of a save.
	eventSiteChanged = "site_changed"
	siteKindAccess   = "access"
)

// navPageKeys is PAGE_KEYS of A:lib/nav.ts: the keys that have a page and so can be a home page. Every key of the
// catalog has one (internal/access Href).
var navPageKeys = access.Catalog

// Service reads and saves the access of the roles. Safe for concurrent use.
type Service struct {
	pool  *pgxpool.Pool
	rdb   redis.Cmdable
	cache *auth.AccessCache // the process's role access cache, dropped after a save
}

// NewService returns a Service; cache is the one of the session store (auth.Store.Access).
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, cache *auth.AccessCache) *Service {
	return &Service{pool: pool, rdb: rdb, cache: cache}
}

// RoleData is one role of the screen (old AccessRoleData).
type RoleData struct {
	ID         string
	Name       string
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

// Get is get: every role in `sort` order with its keys in catalog order. Roles that the access map does not know
// (only the six built-in roles are in it) show no keys and home `live`.
func (s *Service) Get(ctx context.Context) (Data, error) {
	m, err := auth.LoadAccessMap(ctx, s.pool)
	if err != nil {
		return Data{}, err
	}
	roleRows, err := readRoles(ctx, s.pool)
	if err != nil {
		return Data{}, err
	}
	counts, err := userCounts(ctx, s.pool)
	if err != nil {
		return Data{}, err
	}
	last, err := readLastChange(ctx, s.pool)
	if err != nil {
		return Data{}, err
	}
	d := Data{Roles: make([]RoleData, len(roleRows)), Version: last.Version, UpdatedAt: last.At, UpdatedBy: last.ByName}
	for i, r := range roleRows {
		e, ok := m[r.ID]
		home := access.KeyLive
		if ok {
			home = e.HomeKey
		}
		d.Roles[i] = RoleData{
			ID: r.ID, Name: r.Name, FullAccess: e.FullAccess, HomeKey: home, UserCount: counts[r.ID],
			Keys: access.KeysOf(m, r.ID),
		}
	}
	return d, nil
}

// SaveParams is a save as the user sent it: the version they saw and the roles they changed.
type SaveParams struct {
	Version int64
	Roles   []RoleInput
}

// Save is save: stores the roles with a version check (another version is a 409 and nothing is written, so a change
// of someone else is never overwritten). Nothing changed: nothing is written, no version bump and no event.
func (s *Service) Save(ctx context.Context, in SaveParams, actor string) (Data, error) {
	var changes []Change
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockRoles(ctx, tx); err != nil {
			return err
		}
		last, err := readLastChange(ctx, tx)
		if err != nil {
			return err
		}
		if last.Version != in.Version {
			who := i18n.Tr(ctx, "pengguna lain")
			if last.ByName != nil {
				who = *last.ByName
			}
			return apperr.New(apperr.CodeAccessStale,
				i18n.Tr(ctx, "Hak akses baru saja diubah {0}. Muat ulang untuk melihat versi terbaru.", who), nil)
		}
		current, err := auth.LoadAccessMap(ctx, tx)
		if err != nil {
			return err
		}
		result, issues := Validate(current, in.Roles, navPageKeys)
		if len(issues) > 0 {
			return apperr.New(apperr.CodeAccessInvalid, issuesText(ctx, issues), nil)
		}
		for _, c := range result {
			for _, r := range in.Roles {
				if r.ID == c.RoleID {
					if err := writeRoleAccess(ctx, tx, c.RoleID, r.Keys, r.HomeKey, actor); err != nil {
						return err
					}
					break
				}
			}
		}
		if len(result) > 0 {
			if err := insertAudit(ctx, tx, actor, result); err != nil {
				return err
			}
		}
		changes = result
		return nil
	})
	if err != nil {
		return Data{}, err
	}
	if len(changes) > 0 {
		s.cache.Invalidate()
		notify(ctx, "naikkan versi", func(ctx context.Context) error {
			return s.rdb.Incr(ctx, realtime.KeyAccessVersion).Err()
		})
		notify(ctx, "kirim event", func(ctx context.Context) error {
			return realtime.Publish(ctx, s.rdb, realtime.Event{
				Type: eventSiteChanged,
				Data: struct {
					Kind string `json:"kind"`
				}{siteKindAccess},
			}, "")
		})
	}
	return s.Get(ctx)
}

// notify runs one message after a save with the notifyTimeout; a failure is logged and does not fail the request.
func notify(ctx context.Context, what string, fn func(context.Context) error) {
	_, err := redisx.Race(ctx, notifyTimeout, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })
	if err != nil {
		slog.WarnContext(ctx, "hak akses tersimpan, "+what+" gagal", "err", err)
	}
}

// History is history: the last changes, newest first.
func (s *Service) History(ctx context.Context) ([]HistoryItem, error) {
	return listHistory(ctx, s.pool, historyLimit)
}
