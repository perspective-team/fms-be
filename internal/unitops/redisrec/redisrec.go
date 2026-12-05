// Package redisrec records the stream and pub/sub writes a Redis client sends, in order, so a test can compare the
// side effects of one call byte for byte and across channels (the parity harness does the same against the old
// backend). Test helper: only _test.go files import it.
package redisrec

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/redis/go-redis/v9"
)

// Recorder keeps one line per XADD ("XADD <stream> <payload>") and PUBLISH ("PUBLISH <channel> <payload>").
type Recorder struct {
	mu    sync.Mutex
	lines []string
}

// Attach makes rdb record its writes from now on.
func Attach(rdb *redis.Client) *Recorder {
	r := &Recorder{}
	rdb.AddHook(r)
	return r
}

// Lines returns the recorded writes so far, in send order.
func (r *Recorder) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}

// Reset forgets what was recorded.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = nil
}

func (r *Recorder) record(cmd redis.Cmder) {
	args := cmd.Args()
	name := strings.ToUpper(fmt.Sprint(args[0]))
	if (name != "XADD" && name != "PUBLISH") || len(args) < 3 {
		return
	}
	// XADD <stream> MAXLEN ~ n * <field> <payload>, PUBLISH <channel> <payload>
	line := name + " " + text(args[1]) + " " + text(args[len(args)-1])
	r.mu.Lock()
	r.lines = append(r.lines, line)
	r.mu.Unlock()
}

// text is an argument as the server sees it: go-redis sends []byte payloads as they are.
func text(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return fmt.Sprint(v)
}

// DialHook implements redis.Hook.
func (*Recorder) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) { return next(ctx, network, addr) }
}

// ProcessHook implements redis.Hook.
func (r *Recorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		r.record(cmd)
		return next(ctx, cmd)
	}
}

// ProcessPipelineHook implements redis.Hook.
func (r *Recorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, c := range cmds {
			r.record(c)
		}
		return next(ctx, cmds)
	}
}
