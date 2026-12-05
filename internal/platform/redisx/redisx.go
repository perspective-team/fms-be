// Package redisx opens the Redis client.
package redisx

import (
	"context"
	"errors"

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
