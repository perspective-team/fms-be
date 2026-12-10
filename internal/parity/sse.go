package parity

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

const (
	defaultSSETimeout = 5000 // ms
	// ssePublishSettle gives the server time to subscribe to Redis after it sent the events we waited for.
	ssePublishSettle = 100 * time.Millisecond
	maxSSELine       = 4 << 20
	sseInitialBuffer = 64 << 10
	sseEventStream   = "text/event-stream"
	sseKeepAlive     = ": ping"
	sseDataPrefix    = "data:"
)

func (s *SSE) timeout() time.Duration {
	ms := s.TimeoutMS
	if ms <= 0 {
		ms = defaultSSETimeout
	}
	return time.Duration(ms) * time.Millisecond
}

// stream opens the SSE stream of the case, publishes its messages and reads its events. The answer is a normal
// Response whose body is the JSON array of the framed items (see readFrames), so status, headers and body go
// through the same compare and allow rules as any other case. A status other than 200 or a body that is not an
// event stream (the 401 of a missing session) comes back as it is.
func (t *Target) stream(ctx context.Context, cl *http.Client, c Case) (Response, error) {
	s := c.SSE
	if len(s.Publish) > 0 && (t.fx == nil || t.fx.rdb == nil) {
		return Response{}, errors.New("sse.publish needs --old-redis/--new-redis")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	step := Step{Method: http.MethodGet, Path: s.Path, Query: s.Query, Headers: s.Headers}
	req, err := t.request(ctx, step)
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Accept", sseEventStream)
	res, err := cl.Do(req) //nolint:gosec // the target URL is the developer's own --base/--old/--new flag
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if mt, _, _ := mime.ParseMediaType(res.Header.Get(headerContentType)); res.StatusCode != http.StatusOK || mt != sseEventStream {
		return readResponse(res, step)
	}
	var publish func() error
	if len(s.Publish) > 0 {
		publish = func() error {
			time.Sleep(ssePublishSettle)
			for _, p := range s.Publish {
				if err := t.fx.Publish(ctx, p.Channel, p.Message); err != nil {
					return fmt.Errorf("publish on %s: %w", p.Channel, err)
				}
			}
			return nil
		}
	}
	items, err := readFrames(res.Body, s.ReadEvents, s.ReadEventsBeforePublish, publish)
	if err != nil {
		return Response{}, fmt.Errorf("%s %s: %w", step.Method, s.Path, err)
	}
	b, err := json.Marshal(items)
	if err != nil {
		return Response{}, err
	}
	return Response{Status: res.StatusCode, Header: res.Header, Body: b}, nil
}

// readFrames reads an event stream until `want` events with data arrived and returns the items in order: a
// line other than data and `: ping` (`retry: 3000`, `: hello`, `event: x`) as a string, and the data of each
// event as parsed JSON (or the string "data: <text>" when it is not JSON). Keep-alive pings are dropped because
// their number depends on timing. After `before` events, onBefore runs once (with before 0, before the first
// line); a nil onBefore does nothing.
func readFrames(r io.Reader, want, before int, onBefore func() error) ([]any, error) {
	if onBefore != nil && before == 0 {
		if err := onBefore(); err != nil {
			return nil, err
		}
		onBefore = nil
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, sseInitialBuffer), maxSSELine)
	items := []any{}
	var data []string
	events := 0
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if data == nil {
				continue
			}
			items = append(items, dataItem(data))
			data = nil
			events++
			if onBefore != nil && events == before {
				if err := onBefore(); err != nil {
					return nil, err
				}
				onBefore = nil
			}
			if events >= want {
				return items, nil
			}
		case line == sseKeepAlive:
		case strings.HasPrefix(line, sseDataPrefix):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, sseDataPrefix), " "))
		default:
			items = append(items, line)
		}
	}
	cause := sc.Err()
	if cause == nil {
		cause = io.EOF
	}
	return nil, fmt.Errorf("stream gave %d of %d events: %w", events, want, cause)
}

func dataItem(lines []string) any {
	joined := strings.Join(lines, "\n")
	if v, ok := parseJSON([]byte(joined)); ok {
		return v
	}
	return sseDataPrefix + " " + joined
}
