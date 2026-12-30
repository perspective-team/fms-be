package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
)

const waitFor = 10 * time.Second

func testConfig(t *testing.T) config.Config {
	t.Helper()
	redisURL := os.Getenv("TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("TEST_DATABASE_URL and TEST_REDIS_URL are not set: run `make infra`")
	}
	dbURL := migratetest.FreshDB(t)
	// the password of .env.example: accounts belong to the server, so a test must not give them another one
	password := func(string) (string, error) { return "fms_dev_pw", nil }
	t.Setenv("FMS_DB_PASSWORD_CORE", "fms_dev_pw")
	t.Setenv("FMS_DB_PASSWORD_BKA", "fms_dev_pw")
	ctx, cancel := context.WithTimeout(t.Context(), migratetest.Timeout)
	defer cancel()
	if err := migrate.Up(ctx, dbURL, password); err != nil {
		t.Fatal(err)
	}
	if err := migrate.AddSite(ctx, dbURL, siteA, "Site", password); err != nil {
		t.Fatal(err)
	}
	return config.Config{
		HTTPAddr: "127.0.0.1:0", DatabaseURL: dbURL, RedisURL: redisURL,
		LogLevel: "info", ShutdownTimeout: 5 * time.Second,
	}
}

func get(t *testing.T, base, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestServesHealthThenShutsDownOnCancel(t *testing.T) {
	cfg := testConfig(t)
	ctx, cancel := context.WithCancel(t.Context())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(addr net.Addr) { ready <- addr.String() }) }()

	var base string
	select {
	case addr := <-ready:
		base = "http://" + addr
	case err := <-done:
		t.Fatalf("run returned before ready: %v", err)
	case <-time.After(waitFor):
		t.Fatal("not ready in time")
	}

	if code, body := get(t, base, "/api/health"); code != http.StatusOK || !strings.Contains(body, `"status":"ok"`) {
		t.Fatalf("health = %d %s", code, body)
	}
	if code, body := get(t, base, "/api/nope"); code != http.StatusNotFound || !strings.Contains(body, `"code":"NOT_FOUND"`) {
		t.Fatalf("unknown path = %d %s", code, body)
	}

	// the auth routes and the stream are wired (without a session both answer the 401 JSON)
	// (the tablet state and stream answer TABLET_LOGIN_REQUIRED without a tablet session)
	for p, want := range map[string]string{
		"/bka/api/stream": "UNAUTHORIZED", "/api/auth/me": "UNAUTHORIZED",
		"/bka/api/tablet/stream": "TABLET_LOGIN_REQUIRED", "/bka/api/tablet/state": "TABLET_LOGIN_REQUIRED",
	} {
		if code, body := get(t, base, p); code != http.StatusUnauthorized || !strings.Contains(body, `"code":"`+want+`"`) {
			t.Fatalf("%s = %d %s", p, code, body)
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run after cancel: %v", err)
		}
	case <-time.After(waitFor):
		t.Fatal("run did not return after cancel")
	}
}

func TestFailsFastWhenDatabaseUnreachable(t *testing.T) {
	cfg := testConfig(t)
	cfg.DatabaseURL = "postgres://fms:x@127.0.0.1:1/fms?sslmode=disable"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := run(ctx, cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("err = %v, want a database error", err)
	}
	if strings.Contains(err.Error(), ":x@") {
		t.Fatalf("error leaks the password: %v", err)
	}
}

func TestFailsFastWhenRedisUnreachable(t *testing.T) {
	cfg := testConfig(t)
	cfg.RedisURL = "redis://127.0.0.1:1/0"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := run(ctx, cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "redis") {
		t.Fatalf("err = %v, want a redis error", err)
	}
}
