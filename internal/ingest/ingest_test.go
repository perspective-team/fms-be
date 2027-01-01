package ingest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	testSecret = "rahasia-tes"
	imeiA      = "860000000000001"
	imeiB      = "860000000000002"
)

// location is the shape of a real McEasy event (22 Dec 2026) with another identity.
func location(imei, second string) string {
	return `{"event_id":1,"event_code":"DVC-DU1/L1","event":{"data":{"license_plate":"B 1234 TES","hull_no":"","imei":"` + imei +
		`","latitude":-6.2069387,"longitude":106.75586,"speed":12,"direction":86,"engine_on":true,"last_packet":"2026-12-22 01:13:` +
		second + ` +0000"}}}`
}

func signed(raw string) http.Header {
	mac := hmac.New(sha256.New, []byte(testSecret))
	_, _ = mac.Write([]byte("1797902008567|>1|>" + raw))
	h := http.Header{}
	h.Set(headerTimestamp, "1797902008567")
	h.Set(headerEvent, "1")
	h.Set(headerSignature, signaturePrefix+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return h
}

func entry(unitID, imei, siteID string, db int) UnitEntry {
	return UnitEntry{UnitRef{SiteID: siteID, RedisDB: db, UnitID: unitID}, imei}
}

type receiver struct {
	*Ingest
	t       *testing.T
	url     string
	token   string
	log     bytes.Buffer
	fail    int // the next n writes fail
	mu      sync.Mutex
	written map[int][]realtime.Telemetry
}

func start(t *testing.T, units []UnitEntry, enforce bool, token string) *receiver {
	t.Helper()
	r := &receiver{t: t, token: token, written: map[int][]realtime.Telemetry{}}
	index := NewIndex(units)
	r.Ingest = New(Deps{
		Secret: testSecret, Enforce: enforce, Index: func() *Index { return index }, Log: slog.New(slog.NewTextHandler(&r.log, nil)),
		Write: func(_ context.Context, db int, points []realtime.Telemetry) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.fail > 0 {
				r.fail--
				return errors.New("mati")
			}
			r.written[db] = append(r.written[db], points...)
			return nil
		},
	})
	srv := httptest.NewServer(NewHandler(r.Ingest, token))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	return r
}

func (r *receiver) do(method, path, body string, h http.Header) *http.Response {
	r.t.Helper()
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.url+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	if h != nil {
		req.Header = h
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

func (r *receiver) post(body string, h http.Header, want int) {
	r.t.Helper()
	path := WebhookPath
	if r.token != "" {
		path += "/" + r.token
	}
	if got := r.do(http.MethodPost, path, body, h).StatusCode; got != want {
		r.t.Errorf("status %d, want %d", got, want)
	}
}

func TestPointsGoOutInTimeOrderToTheirSite(t *testing.T) {
	r := start(t, []UnitEntry{entry("DTS 481", imeiA, "mbma", 2), entry("ADT 16", imeiB, "wbn", 3)}, true, "")
	for _, s := range []string{"30", "10", "20"} {
		raw := location(imeiA, s)
		r.post(raw, signed(raw), http.StatusOK)
	}
	raw := location(imeiB, "12")
	r.post(raw, signed(raw), http.StatusOK)
	r.Flush(t.Context())
	var got []string
	for _, p := range r.written[2] {
		got = append(got, p.UnitID+" "+p.TS[17:19])
	}
	if want := []string{"DTS 481 10", "DTS 481 20", "DTS 481 30"}; !slices.Equal(got, want) {
		t.Errorf("mbma got %v, want %v", got, want)
	}
	if w := r.written[3]; len(w) != 1 || w[0].UnitID != "ADT 16" {
		t.Errorf("wbn got %+v", w)
	}
}

func TestUnsignedAndUnknown(t *testing.T) {
	r := start(t, nil, true, "")
	raw := location(imeiA, "12")
	r.post(raw, nil, http.StatusUnauthorized)
	r.post(raw, signed(raw), http.StatusOK)
	r.post(raw, signed(raw), http.StatusOK)
	r.Flush(t.Context())
	if len(r.written) != 0 {
		t.Errorf("wrote %v", r.written)
	}
	if n := strings.Count(r.log.String(), "GPS belum terdaftar"); n != 1 {
		t.Errorf("unknown device logged %d times, want once:\n%s", n, r.log.String())
	}
}

func TestLogModeTakesUnsignedRequests(t *testing.T) {
	r := start(t, []UnitEntry{entry("DTS 481", imeiA, "mbma", 2)}, false, strings.Repeat("a", 32))
	raw := location(imeiA, "12")
	r.post(raw, nil, http.StatusOK)
	r.Flush(t.Context())
	if len(r.written[2]) != 1 {
		t.Errorf("wrote %v", r.written)
	}
	if log := r.log.String(); !strings.Contains(log, `signature="tidak ada"`) || strings.Contains(log, "signature McEasy cocok") {
		t.Errorf("log:\n%s", log)
	}
	r.post(raw, signed(raw), http.StatusOK)
	if log := r.log.String(); !strings.Contains(log, "signature McEasy cocok") || strings.Contains(log, r.token) {
		t.Errorf("log:\n%s", log)
	}
	if got := r.do(http.MethodPost, WebhookPath, raw, nil).StatusCode; got != http.StatusNotFound {
		t.Errorf("address without the token: %d, want 404", got)
	}
}

func TestFailedWriteIsSentAgain(t *testing.T) {
	r := start(t, []UnitEntry{entry("DTS 481", imeiA, "mbma", 2)}, true, "")
	r.fail = 1
	raw := location(imeiA, "12")
	r.post(raw, signed(raw), http.StatusOK)
	r.Flush(t.Context())
	if r.Pending() != 1 || len(r.written[2]) != 0 {
		t.Fatalf("after the failed write: %d pending, wrote %v", r.Pending(), r.written)
	}
	r.Flush(t.Context())
	if r.Pending() != 0 || len(r.written[2]) != 1 {
		t.Errorf("after the second flush: %d pending, wrote %v", r.Pending(), r.written)
	}
}

func TestFullBufferAnswers503(t *testing.T) {
	r := start(t, []UnitEntry{entry("DTS 481", imeiA, "mbma", 2)}, true, "")
	r.buffer = make([]buffered, maxBuffer)
	raw := location(imeiA, "12")
	r.post(raw, signed(raw), http.StatusServiceUnavailable)
}

func TestAddresses(t *testing.T) {
	r := start(t, nil, true, "")
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/health", "", 200},
		{"POST", "/health", "", 404},
		{"GET", "/events", "", 404},
		{"GET", "/", "", 404},
		{"GET", WebhookPath + "?x=1", "", 200},
		{"HEAD", WebhookPath, "", 200},
		{"GET", WebhookPath + "/", "", 404},
		{"PUT", WebhookPath, "", 405},
		{"POST", WebhookPath, strings.Repeat("x", maxBodyBytes+1), 413},
		{"POST", WebhookPath, strings.Repeat("x", maxBodyBytes), 401},
	} {
		res := r.do(c.method, c.path, c.body, nil)
		if res.StatusCode != c.status || res.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, res.StatusCode, res.Header.Get("Content-Type"), c.status)
		}
		var body struct{ OK bool }
		if c.method != "HEAD" && (json.NewDecoder(res.Body).Decode(&body) != nil || body.OK != (c.status < 400)) {
			t.Errorf("%s %s: ok = %v", c.method, c.path, body.OK)
		}
	}
}

func TestNewSettings(t *testing.T) {
	token := strings.Repeat("a", 32)
	for name, c := range map[string]struct {
		cfg  config.Config
		want Settings
		err  string
	}{
		"enforce is the default": {cfg: config.Config{McEasyWebhookSecret: " x "}, want: Settings{"x", true, "", 3210}},
		"log mode":               {cfg: config.Config{McEasySignatureMode: "log", McEasyWebhookToken: token, IngestPort: "4010"}, want: Settings{"", false, token, 4010}},
		"nothing set":            {err: "MCEASY_WEBHOOK_SECRET"},
		"log without token":      {cfg: config.Config{McEasySignatureMode: "log"}, err: "MCEASY_WEBHOOK_TOKEN"},
		"unknown mode":           {cfg: config.Config{McEasyWebhookSecret: "x", McEasySignatureMode: "of"}, err: "MCEASY_SIGNATURE_MODE"},
		"short token":            {cfg: config.Config{McEasyWebhookSecret: "x", McEasyWebhookToken: "pendek"}, err: "MCEASY_WEBHOOK_TOKEN"},
		"port":                   {cfg: config.Config{McEasyWebhookSecret: "x", IngestPort: "abc"}, err: "INGEST_PORT"},
	} {
		got, err := NewSettings(c.cfg)
		if c.err == "" && (err != nil || got != c.want) {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, c.want)
		}
		if c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err) || strings.Contains(err.Error(), "pendek")) {
			t.Errorf("%s: error %v, want one that names %s", name, err, c.err)
		}
	}
}
