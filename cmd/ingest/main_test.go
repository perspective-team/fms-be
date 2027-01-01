package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// devPassword is the password .env.example gives every database account: the accounts are shared by all databases of the
// test server.
const devPassword = "fms_dev_pw"

// Webhook to tlm:raw on a real database and Redis: the point lands in the Redis number core.site has for the site of the
// unit, and a stop still sends what was received last.
func TestWebhookReachesTheStreamOfTheSite(t *testing.T) {
	testenv.Redis(t) // skips without TEST_REDIS_URL
	dbURL, number := siteWithUnits(t)
	rdb := emptyStream(t, number)
	token := strings.Repeat("t", 32)
	addr, stop := start(t, config.Config{
		DatabaseURL: dbURL, RedisURL: os.Getenv("TEST_REDIS_URL"), ShutdownTimeout: 5 * time.Second,
		McEasySignatureMode: "log", McEasyWebhookToken: token, IngestPort: freePort(t),
	})
	for _, imei := range []string{"860000000000001", "860000000000002"} {
		if status := postLocation(t, "http://"+addr+"/webhooks/mceasy/"+token, imei); status != http.StatusOK {
			t.Errorf("%s: status %d", imei, status)
		}
	}
	stop() // before the 2 s flush: the rest of the buffer goes out on the way down
	msgs, err := rdb.XRange(t.Context(), realtime.StreamTelemetryRaw, "-", "+").Result()
	if err != nil || len(msgs) != 1 {
		t.Fatalf("tlm:raw has %v, %v, want one point (the inactive unit is unknown)", msgs, err)
	}
	p, err := realtime.ParseTelemetry([]byte(msgs[0].Values[realtime.StreamDataField].(string)))
	if err != nil || p.UnitID != "DT 1" || p.TS != "2026-12-22T01:13:12.000Z" {
		t.Errorf("point %+v, %v", p, err)
	}
}

// siteWithUnits makes a database with the site bka, one active and one inactive unit, and returns its URL and the Redis
// number of the site.
func siteWithUnits(t *testing.T) (string, int) {
	t.Helper()
	ctx := t.Context()
	dbURL := migratetest.FreshDB(t)
	password := func(string) (string, error) { return devPassword, nil }
	must(t, migrate.Up(ctx, dbURL, password))
	must(t, migrate.AddSite(ctx, dbURL, "bka", "Site", password))
	siteURL, err := database.SiteURL(dbURL, "bka", devPassword)
	must(t, err)
	pool, err := database.Open(ctx, siteURL)
	must(t, err)
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO equipment_model (id, class, brand, model, icon, specs) VALUES ('M', 'dump_truck', 'b', 'm', 'i', '{}')`)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO unit (id, model_id, class, devices, is_active) VALUES
		('DT 1', 'M', 'dump_truck', '{"gps_imei": "860000000000001"}', true),
		('DT 2', 'M', 'dump_truck', '{"gps_imei": "860000000000002"}', false)`)
	must(t, err)
	var number int
	must(t, pool.QueryRow(ctx, `SELECT redis_db FROM site_self`).Scan(&number))
	return dbURL, number
}

// emptyStream opens a Redis number without tlm:raw and removes the stream again after the test.
func emptyStream(t *testing.T, number int) *redis.Client {
	t.Helper()
	opts, err := redis.ParseURL(os.Getenv("TEST_REDIS_URL"))
	must(t, err)
	opts.DB = number
	rdb := redis.NewClient(opts)
	must(t, rdb.Del(t.Context(), realtime.StreamTelemetryRaw).Err())
	t.Cleanup(func() {
		_ = rdb.Del(context.WithoutCancel(t.Context()), realtime.StreamTelemetryRaw).Err()
		_ = rdb.Close()
	})
	return rdb
}

// start runs the program until stop, which waits for the clean end.
func start(t *testing.T, cfg config.Config) (addr string, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ready, done := make(chan net.Addr, 1), make(chan error, 1)
	go func() {
		done <- run(ctx, cfg, func(string) string { return devPassword }, slog.New(slog.NewTextHandler(io.Discard, nil)),
			func(a net.Addr) { ready <- a })
	}()
	select {
	case a := <-ready:
		_, port, err := net.SplitHostPort(a.String())
		must(t, err)
		return "127.0.0.1:" + port, func() {
			cancel()
			must(t, <-done)
		}
	case err := <-done:
		t.Fatalf("run: %v", err)
		return "", nil
	}
}

func postLocation(t *testing.T, url, imei string) int {
	t.Helper()
	body := `{"event_id":1,"event":{"data":{"imei":"` + imei + `","latitude":-6.2,"longitude":106.7,"speed":1,"direction":2,` +
		`"engine_on":true,"last_packet":"2026-12-22 01:13:12 +0000"}}}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	must(t, err)
	req.Close = true // a spare connection that never sends anything would hold up the shutdown for 5 s
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	_ = res.Body.Close()
	return res.StatusCode
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}
