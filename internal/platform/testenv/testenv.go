// Package testenv gives tests real Postgres and Redis clients from the Docker stack (make infra).
package testenv

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
)

const (
	dbEnv    = "TEST_DATABASE_URL"
	redisEnv = "TEST_REDIS_URL"
)

// DB returns a pool for TEST_DATABASE_URL and closes it when the test ends. It skips when the variable is unset.
func DB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv(dbEnv)
	if url == "" {
		t.Skipf("%s is not set: run `make infra` and export the values from .env.example", dbEnv)
	}
	pool, err := database.Open(t.Context(), url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Redis returns a client for TEST_REDIS_URL (use DB index 15) and closes it when the test ends.
// It skips when the variable is unset.
func Redis(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv(redisEnv)
	if url == "" {
		t.Skipf("%s is not set: run `make infra` and export the values from .env.example", redisEnv)
	}
	rdb, err := redisx.Open(t.Context(), url)
	if err != nil {
		t.Fatalf("open test redis: %v", err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}
