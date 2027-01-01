package ingest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/site"
)

const loadTimeout = 10 * time.Second

// Units reads the units of every site, each through the database account of that site.
type Units struct {
	core *pgxpool.Pool
	open func(ctx context.Context, siteID string) (*pgxpool.Pool, error)

	mu    sync.Mutex
	pools map[string]*pgxpool.Pool
}

// NewUnits returns a Units. open returns the pool of a site and is called once per site.
func NewUnits(core *pgxpool.Pool, open func(ctx context.Context, siteID string) (*pgxpool.Pool, error)) *Units {
	return &Units{core: core, open: open, pools: map[string]*pgxpool.Pool{}}
}

// Load is the active units of every active site. One site that cannot be read fails the whole load, so the caller keeps
// its last complete list.
func (u *Units) Load(ctx context.Context) ([]UnitEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	sites, err := site.All(ctx, u.core)
	if err != nil {
		return nil, err
	}
	perSite := make([][]UnitEntry, len(sites))
	eg, ctx := errgroup.WithContext(ctx)
	for i, s := range sites {
		if !s.IsActive {
			continue
		}
		eg.Go(func() error {
			pool, err := u.pool(ctx, s.ID)
			if err != nil {
				return fmt.Errorf("site %s: %w", s.ID, err)
			}
			rows, err := dbgen.New(pool).IngestUnits(ctx)
			if err != nil {
				return fmt.Errorf("unit site %s: %w", s.ID, err)
			}
			for _, r := range rows {
				perSite[i] = append(perSite[i], UnitEntry{UnitRef{s.ID, s.RedisDB, r.ID}, r.Imei})
			}
			return nil
		})
	}
	if err := eg.Wait(); err != nil {
		return nil, err
	}
	var out []UnitEntry
	for _, units := range perSite {
		out = append(out, units...)
	}
	return out, nil
}

func (u *Units) pool(ctx context.Context, siteID string) (*pgxpool.Pool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if p := u.pools[siteID]; p != nil {
		return p, nil
	}
	p, err := u.open(context.WithoutCancel(ctx), siteID)
	if err != nil {
		return nil, err
	}
	u.pools[siteID] = p
	return p, nil
}

// Close closes the pools of the sites.
func (u *Units) Close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, p := range u.pools {
		p.Close()
	}
	clear(u.pools)
}

// Stream writes telemetry to tlm:raw, with one Redis client per Redis number.
type Stream struct {
	open func(ctx context.Context, redisDB int) (*redis.Client, error)

	mu      sync.Mutex
	clients map[int]*redis.Client
}

// NewStream returns a Stream. open returns the client of a Redis number and is called once per number.
func NewStream(open func(ctx context.Context, redisDB int) (*redis.Client, error)) *Stream {
	return &Stream{open: open, clients: map[int]*redis.Client{}}
}

// Write appends the points in order, in one pipeline. After an error some of them can already be in the stream; they are
// sent again and the worker drops a point that is not newer than the last one of its unit.
func (s *Stream) Write(ctx context.Context, redisDB int, points []realtime.Telemetry) error {
	rdb, err := s.client(ctx, redisDB)
	if err != nil {
		return err
	}
	pipe := rdb.Pipeline()
	for _, t := range points {
		b, err := jsjson.Marshal(t)
		if err != nil {
			return err
		}
		pipe.XAdd(ctx, &redis.XAddArgs{
			Stream: realtime.StreamTelemetryRaw, MaxLen: realtime.StreamMaxLenTelemetryRaw, Approx: true,
			Values: []any{realtime.StreamDataField, b},
		})
	}
	_, err = pipe.Exec(ctx)
	return err
}

func (s *Stream) client(ctx context.Context, redisDB int) (*redis.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.clients[redisDB]; c != nil {
		return c, nil
	}
	c, err := s.open(context.WithoutCancel(ctx), redisDB)
	if err != nil {
		return nil, err
	}
	s.clients[redisDB] = c
	return c, nil
}

// Close closes the Redis clients.
func (s *Stream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.clients {
		_ = c.Close()
	}
	clear(s.clients)
}
