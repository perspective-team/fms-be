package site

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"
)

const (
	// listTTL is SITES_TTL_MS: a site that is added or switched off counts within this time.
	listTTL     = 10 * time.Second
	listTimeout = 5 * time.Second
)

// List is the cached list of core.site (sites(), A:server/site-context.ts). When a reload fails the last list stays in
// use and the next call tries again. Safe for concurrent use.
type List struct {
	load func(context.Context) ([]Row, error)
	now  func() time.Time

	flight singleflight.Group
	mu     sync.Mutex
	rows   []Row
	at     time.Time // zero: reload at the next call
}

// NewList reads the list through the core account.
func NewList(core *pgxpool.Pool) *List {
	return &List{load: func(ctx context.Context) ([]Row, error) { return All(ctx, core) }, now: time.Now}
}

// All is every site in menu order, the inactive ones too. The slice is shared: read only.
func (l *List) All(ctx context.Context) ([]Row, error) {
	l.mu.Lock()
	rows, fresh := l.rows, !l.at.IsZero() && l.now().Sub(l.at) < listTTL
	l.mu.Unlock()
	if fresh {
		return rows, nil
	}
	v, err, _ := l.flight.Do("sites", func() (any, error) {
		// a caller leaving must not cancel the load the others wait for
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), listTimeout)
		defer cancel()
		at := l.now()
		loaded, err := l.load(ctx)
		l.mu.Lock()
		defer l.mu.Unlock()
		if err != nil {
			l.at = time.Time{}
			if l.rows == nil {
				return nil, err
			}
			slog.WarnContext(ctx, "daftar site gagal dimuat ulang, pakai daftar terakhir", "err", err)
			return l.rows, nil
		}
		l.rows, l.at = loaded, at
		return loaded, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]Row), nil
}

// Active is findSite: the active site with this id, ok false when there is none.
func (l *List) Active(ctx context.Context, id string) (row Row, ok bool, err error) {
	rows, err := l.All(ctx)
	if err != nil {
		return Row{}, false, err
	}
	for _, r := range rows {
		if r.ID == id && r.IsActive {
			return r, true, nil
		}
	}
	return Row{}, false, nil
}
