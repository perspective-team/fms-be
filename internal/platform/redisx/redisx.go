// Package redisx opens the Redis client.
package redisx

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"
)

// Open parses url and returns a client. It does not dial: connections are made on first use,
// so callers that need a working Redis (startup, health) must Ping.
func Open(_ context.Context, url string) (*redis.Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	return redis.NewClient(opts), nil
}
