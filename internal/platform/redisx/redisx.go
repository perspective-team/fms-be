// Package redisx opens the Redis client.
package redisx

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// Open parses url and returns a client. It does not dial: connections are made on first use,
// so callers that need a working Redis (startup, health) must Ping.
func Open(_ context.Context, url string) (*redis.Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		// The cause repeats the whole URL, password included, so it is dropped on purpose.
		return nil, errors.New("REDIS_URL is not a valid URL")
	}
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
