package realtime

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestChannelVectors(t *testing.T) {
	goNames := map[string]any{
		"StreamTelemetryRaw":       StreamTelemetryRaw,
		"StreamOps":                StreamOps,
		"StreamMaxLenTelemetryRaw": StreamMaxLenTelemetryRaw,
		"StreamMaxLenOps":          StreamMaxLenOps,
		"GroupWorker":              GroupWorker,
		"StreamMapconvJobs":        StreamMapconvJobs,
		"StreamMaxLenMapconvJobs":  StreamMaxLenMapconvJobs,
		"GroupMapconv":             GroupMapconv,
		"StreamDataField":          StreamDataField,
		"ChannelSimCommand":        SiteChannel("bka", ChannelSimCommand),
		"ChannelUIEvents":          SiteChannel("bka", ChannelUIEvents),
		"ChannelUIUnit":            SiteChannel("bka", ChannelUIUnit("DT-01")),
		"KeyLiveUnit":              KeyLiveUnit("DT-01"),
		"KeyLiveSnapshot":          KeyLiveSnapshot,
		"KeyLiveKpiShift":          KeyLiveKpiShift,
		"KeySimClock":              KeySimClock,
		"KeySimState":              KeySimState,
		"KeyWorkerState":           KeyWorkerState,
		"KeyTabletSeen":            KeyTabletSeen(12),
		"KeyTabletPinFails":        KeyTabletPinFails("DT-01"),
		"KeyTabletExpected":        KeyTabletExpected("DT-01"),
		"KeyLoginRateLimit":        KeyLoginRateLimit("budi"),
		"KeyLoginRateLimitIP":      KeyLoginRateLimitIP("budi", "10.0.0.1"),
		"KeyAccessVersion":         KeyAccessVersion,
		"KeyShiftSchedule":         KeyShiftSchedule,
		"KeyShiftScheduleVersion":  KeyShiftScheduleVersion,
	}
	seen := map[string]bool{}
	testvec.Run(t, "channels", map[string]testvec.Handler{
		"value": func(t *testing.T, in, out json.RawMessage) {
			var v struct{ Name string }
			testvec.Decode(t, in, &v)
			seen[v.Name] = true
			got, ok := goNames[v.Name]
			if !ok {
				t.Fatalf("no Go name %s", v.Name)
			}
			gb, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gb, out) {
				t.Errorf("%s = %s, want %s", v.Name, gb, out)
			}
		},
	})
	for name := range goNames {
		if !seen[name] {
			t.Errorf("Go name %s has no TS case", name)
		}
	}
	// live:* is Go-only (SCAN pattern for the live:unit:* keys); it must still match them.
	if KeyLivePattern != "live:*" {
		t.Errorf("KeyLivePattern = %q", KeyLivePattern)
	}
}

// zoneData is a test payload; n is a per-run nonce.
type zoneData struct {
	UnitID string `json:"unitId"`
	Kind   string `json:"kind"`
	N      string `json:"n"`
}

func TestPayloadTypesAreSafe(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[Event]())
	jsjson.CheckType(t, reflect.TypeFor[zoneData]())
	jsjson.CheckType(t, reflect.TypeFor[SimOrder]())
	jsjson.CheckType(t, reflect.TypeFor[SimCancelOrder]())
	jsjson.CheckType(t, reflect.TypeFor[SiteChanged]())
	jsjson.CheckType(t, reflect.TypeFor[MapconvJob]())
	jsjson.CheckType(t, reflect.TypeFor[OpsOrderCancelled]())
}

// site_changed of the base map and overlay code (M:site-map/basemap.service.ts, overlay.service.ts,
// apps/worker/src/mapconv/jobs.ts): {kind, id} and {kind} when there is no id.
func TestSiteChangedPayload(t *testing.T) {
	ov, bm := "OV-0001", "BM-0001"
	for _, c := range []struct {
		data SiteChanged
		want string
	}{
		{SiteChanged{Kind: SiteKindOverlay, ID: &ov}, `{"type":"site_changed","data":{"kind":"overlay","id":"OV-0001"}}`},
		{SiteChanged{Kind: SiteKindBasemapStatus, ID: &bm}, `{"type":"site_changed","data":{"kind":"basemap_status","id":"BM-0001"}}`},
		{SiteChanged{Kind: SiteKindBasemap}, `{"type":"site_changed","data":{"kind":"basemap"}}`},
	} {
		b, err := jsjson.Marshal(Event{Type: EventSiteChanged, Data: c.data})
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("got %s, want %s", b, c.want)
		}
	}
	if b, _ := jsjson.Marshal(MapconvJob{BasemapID: "BM-0001"}); string(b) != `{"basemapId":"BM-0001"}` {
		t.Errorf("mapconv job %s", b)
	}
}

func TestPublishBothChannels(t *testing.T) {
	rdb := testenv.Redis(t)
	ctx := t.Context()
	sub := rdb.Subscribe(ctx, ChannelUIEvents, ChannelUIUnit("DT-01"))
	t.Cleanup(func() { _ = sub.Close() })
	if _, err := sub.Receive(ctx); err != nil { // first subscribe confirmation
		t.Fatal(err)
	}
	if _, err := sub.Receive(ctx); err != nil { // second subscribe confirmation
		t.Fatal(err)
	}

	// Pub/sub ignores the DB index, so other test runs on the same Redis may publish here too:
	// a per-run nonce in the payload tells our messages apart.
	nonce := strconv.FormatInt(time.Now().UnixNano(), 10)
	ev := Event{Type: "zone", Data: zoneData{UnitID: "DT-01", Kind: "<enter>", N: nonce}}
	if err := Publish(ctx, rdb, ev, "DT-01"); err != nil {
		t.Fatal(err)
	}
	if err := Publish(ctx, rdb, ev, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{ChannelUIEvents, ChannelUIUnit("DT-01"), ChannelUIEvents}
	payload := `{"type":"zone","data":{"unitId":"DT-01","kind":"<enter>","n":"` + nonce + `"}}`
	var got []string
	ch := sub.Channel()
	timeout := time.After(2 * time.Second)
	for len(got) < len(want)+1 {
		select {
		case m := <-ch:
			if !strings.Contains(m.Payload, nonce) {
				continue
			}
			if m.Payload != payload {
				t.Errorf("payload %s, want %s", m.Payload, payload)
			}
			got = append(got, m.Channel)
		case <-timeout:
			if !slices.Equal(got, want) {
				t.Errorf("channels %v, want %v", got, want)
			}
			return
		}
	}
	t.Errorf("channels %v, want %v", got, want)
}
