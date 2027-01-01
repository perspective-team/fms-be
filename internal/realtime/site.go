package realtime

import (
	"context"
	"net"
	"strings"

	"github.com/redis/go-redis/v9"
)

// SiteChannel is the real name of a channel of one site: `<site>:<channel>` (channelsFor, S:channels.ts).
func SiteChannel(siteID, channel string) string { return siteID + ":" + channel }

// ForSite makes every PUBLISH of rdb go to the channel of the site, so no publisher can reach another site by leaving
// the prefix out. Subscribers name the channel with SiteChannel themselves (go-redis has no hook for them).
// rdb must be the client of that site only.
func ForSite(rdb *redis.Client, siteID string) *redis.Client {
	rdb.AddHook(siteHook{siteID})
	return rdb
}

type siteHook struct{ site string }

func (h siteHook) prefix(cmd redis.Cmder) {
	args := cmd.Args()
	if len(args) > 1 && strings.EqualFold(cmd.Name(), "publish") {
		if ch, ok := args[1].(string); ok {
			args[1] = SiteChannel(h.site, ch)
		}
	}
}

func (siteHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) { return next(ctx, network, addr) }
}

func (h siteHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.prefix(cmd)
		return next(ctx, cmd)
	}
}

func (h siteHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, c := range cmds {
			h.prefix(c)
		}
		return next(ctx, cmds)
	}
}
