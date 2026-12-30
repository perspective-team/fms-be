package replay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Patterns of every channel the worker publishes on (realtime: <site>:ui:events, <site>:ui:unit:<id>, <site>:cmd:sim).
const (
	patternUI  = "*:ui:*"
	patternCmd = "*:cmd:*"
	syncLimit  = time.Minute
)

// Event is one captured pub/sub message; Payload is the raw string.
type Event struct {
	Seq     int    `json:"seq"`
	Channel string `json:"channel"`
	Payload string `json:"payload"`
}

// Capture writes every message on <site>:ui:* and <site>:cmd:* to an ndjson file, in arrival order.
type Capture struct {
	ps    *redis.PubSub
	f     *os.File
	w     *bufio.Writer
	enc   *json.Encoder
	pongs chan string
	done  chan struct{} // closed when the receive loop ends; loopErr says why
	// loopErr is written before done is closed and read only after.
	loopErr error
	Count   int
}

// StartCapture subscribes (confirmed before it returns, so nothing the worker publishes later is missed).
func StartCapture(ctx context.Context, rdb *redis.Client, path string) (*Capture, error) {
	ps := rdb.PSubscribe(ctx, patternUI, patternCmd)
	for range 2 {
		msg, err := ps.Receive(ctx)
		if err != nil {
			return nil, fmt.Errorf("PSUBSCRIBE: %w", err)
		}
		if _, ok := msg.(*redis.Subscription); !ok {
			return nil, fmt.Errorf("PSUBSCRIBE: balasan %T", msg)
		}
	}
	f, err := os.Create(path) //nolint:gosec // output folder given by the developer
	if err != nil {
		return nil, err
	}
	c := &Capture{ps: ps, f: f, w: bufio.NewWriter(f), pongs: make(chan string, 1), done: make(chan struct{})}
	c.enc = json.NewEncoder(c.w)
	c.enc.SetEscapeHTML(false)
	go c.loop(ctx)
	return c, nil
}

func (c *Capture) loop(ctx context.Context) {
	for {
		msg, err := c.ps.Receive(ctx)
		if err != nil {
			c.loopErr = err
			close(c.done)
			return
		}
		switch m := msg.(type) {
		case *redis.Message:
			if err := c.enc.Encode(Event{Seq: c.Count, Channel: m.Channel, Payload: m.Payload}); err != nil {
				c.loopErr = err
				close(c.done)
				return
			}
			c.Count++
		case *redis.Pong:
			c.pongs <- m.Payload
		}
	}
}

// Sync returns once every message published before it was received (a PING on the same connection answers
// after them).
func (c *Capture) Sync(ctx context.Context, n int) error {
	token := "replay-sync-" + strconv.Itoa(n)
	if err := c.ps.Ping(ctx, token); err != nil {
		return err
	}
	for {
		select {
		case p := <-c.pongs:
			if p == token {
				return nil
			}
		case <-c.done:
			return c.loopErr
		case <-time.After(syncLimit):
			return errors.New("PING capture tidak dibalas")
		}
	}
}

// Close unsubscribes and flushes the file. Call Sync first.
func (c *Capture) Close() error {
	_ = c.ps.Close()
	// The receive loop now ends with a "closed" error (ErrClosed or a closed socket, depending on timing).
	// Sync already proved every message arrived and would have returned an earlier loop error.
	<-c.done
	return errors.Join(c.w.Flush(), c.f.Close())
}
