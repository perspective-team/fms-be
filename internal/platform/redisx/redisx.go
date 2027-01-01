// Package redisx opens the Redis client.
package redisx

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// errURL drops the cause on purpose: it repeats the whole URL, password included.
var errURL = errors.New("REDIS_URL is not a valid URL")

// Open parses url and returns a client. It does not dial: connections are made on first use,
// so callers that need a working Redis (startup, health) must Ping.
func Open(_ context.Context, url string) (*redis.Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, errURL
	}
	return redis.NewClient(opts), nil
}

// OpenDB is Open on another database number than the one in url.
func OpenDB(_ context.Context, url string, number int) (*redis.Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, errURL
	}
	opts.DB = number
	return redis.NewClient(opts), nil
}

// Race runs fn and gives up after d with ctx's error (old Promise.race with a timer). Needed because the client
// honours ctx deadlines on the socket only with ContextTimeoutEnabled, which is off: a stalled server would hold
// the caller for the full ReadTimeout. fn gets a ctx that ends at the deadline and may finish in the background.
func Race[T any](ctx context.Context, d time.Duration, fn func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn(ctx)
		ch <- result{v, err}
	}()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}
