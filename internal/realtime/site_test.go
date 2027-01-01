package realtime

import (
	"slices"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

// Pub/sub is shared by every database number: what site bka publishes (alone, in a pipeline and in a transaction)
// carries its prefix, and other commands stay as they are.
func TestForSitePrefixesPublish(t *testing.T) {
	plain := testenv.Redis(t)
	ctx := t.Context()
	bka := ForSite(testenv.Redis(t), "bka")
	ps := plain.PSubscribe(ctx, "*")
	t.Cleanup(func() { _ = ps.Close() })
	if _, err := ps.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	if err := Publish(ctx, bka, Event{Type: "x"}, "DT 01"); err != nil {
		t.Fatal(err)
	}
	pipe := func(p redis.Pipeliner) error { p.Publish(ctx, ChannelSimCommand, "y"); return nil }
	if _, err := bka.Pipelined(ctx, pipe); err != nil {
		t.Fatal(err)
	}
	if _, err := bka.TxPipelined(ctx, pipe); err != nil {
		t.Fatal(err)
	}
	var got []string
	for range 4 {
		m, err := ps.ReceiveMessage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, m.Channel)
	}
	if want := []string{"bka:ui:events", "bka:ui:unit:DT 01", "bka:cmd:sim", "bka:cmd:sim"}; !slices.Equal(got, want) {
		t.Errorf("channels = %v, want %v", got, want)
	}
	if err := bka.Set(ctx, "sitetest:k", "v", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if n := plain.Del(ctx, "sitetest:k").Val(); n != 1 {
		t.Error("a key got a prefix")
	}
}
