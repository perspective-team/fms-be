// Package replay feeds a recorded simulator shift (format v1, testdata/replay/README.md) to a worker under a
// controlled clock, snapshots what the worker wrote, and diffs two snapshots (old TypeScript vs new Go worker).
package replay

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

const (
	day         = 24 * time.Hour
	dateLayout  = "2006-01-02"
	dateLen     = len(dateLayout)
	formatV1    = 1
	kindMeta    = "meta"
	kindClock   = "clock"
	KindTlm     = "tlm"
	KindOps     = "ops"
	pausedTrue  = "1"
	pausedFalse = "0"
	readBuffer  = 1 << 20
)

var (
	// RFC 3339 instant or plain date; time.Parse confirms it is a real one.
	instantRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)
	dateRe    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// Meta is the first line of a stream file.
type Meta struct {
	V       int    `json:"v"`
	Profile string `json:"profile"`
	Date    string `json:"date"`
	Shift   string `json:"shift"`
	Source  string `json:"source"`
}

// Entry is one stream entry: Kind tlm or ops, Data the exact body of field `d`.
type Entry struct{ Kind, Data string }

// Clock is a clock line: the sim:clock hash after a tick.
type Clock struct {
	SimTime string      `json:"simTime"`
	Speed   json.Number `json:"speed"`
	Paused  bool        `json:"paused"`
	Weather string      `json:"weather"`
}

// Tick is the entries of one tick followed by its clock line.
type Tick struct {
	Entries []Entry
	Clock   Clock
}

// Time parses SimTime.
func (c Clock) Time() (time.Time, error) { return time.Parse(time.RFC3339Nano, c.SimTime) }

// Shift moves SimTime by days whole days.
func (c Clock) Shift(days int) Clock {
	c.SimTime = shiftString(c.SimTime, days)
	return c
}

// Fields are the sim:clock hash fields as the old simulator writes them (publisher.ts: String(speed), paused '1'/'0').
func (c Clock) Fields() map[string]any {
	paused := pausedFalse
	if c.Paused {
		paused = pausedTrue
	}
	return map[string]any{"simTime": c.SimTime, "speed": c.Speed.String(), "paused": paused, "weather": c.Weather}
}

// Reader reads a stream file tick by tick. Ticks whose clock is after Until (when set) end the recording.
type Reader struct {
	br    *bufio.Reader
	meta  Meta
	Until time.Time
}

type line struct {
	K string `json:"k"`
	D string `json:"d"`
	Clock
}

// NewReader reads and checks the meta line.
func NewReader(r io.Reader) (*Reader, error) {
	rd := &Reader{br: bufio.NewReaderSize(r, readBuffer)}
	raw, err := rd.br.ReadString('\n')
	if err != nil && raw == "" {
		return nil, fmt.Errorf("recording kosong: %w", err)
	}
	var m struct {
		K string `json:"k"`
		Meta
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m.K != kindMeta {
		return nil, fmt.Errorf("baris pertama recording bukan meta: %.80q", raw)
	}
	if m.V != formatV1 {
		return nil, fmt.Errorf("format recording v%d tidak didukung, harus v%d", m.V, formatV1)
	}
	rd.meta = m.Meta
	return rd, nil
}

// Meta is the recording's meta line.
func (r *Reader) Meta() Meta { return r.meta }

// Next returns the next tick, io.EOF at the end of the file or at the first clock after Until.
func (r *Reader) Next() (Tick, error) {
	var t Tick
	for {
		raw, err := r.br.ReadString('\n')
		if errors.Is(err, io.EOF) && raw == "" {
			if len(t.Entries) > 0 {
				return t, errors.New("recording berakhir tanpa baris clock sesudah entri terakhir")
			}
			return t, io.EOF
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return t, err
		}
		var l line
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			return t, fmt.Errorf("baris recording rusak: %w", err)
		}
		switch l.K {
		case KindTlm, KindOps:
			t.Entries = append(t.Entries, Entry{Kind: l.K, Data: l.D})
		case kindClock:
			t.Clock = l.Clock
			at, err := t.Clock.Time()
			if err != nil {
				return t, fmt.Errorf("simTime clock tidak valid: %w", err)
			}
			if !r.Until.IsZero() && at.After(r.Until) {
				return t, io.EOF
			}
			return t, nil
		default:
			return t, fmt.Errorf("jenis baris recording %q tidak dikenal", l.K)
		}
	}
}

// ShiftDays is d = max(0, ceil((anchor - firstClock) / 24h) + 1): the whole days that put the recording after
// the fixture's history.
func ShiftDays(anchor, firstClock time.Time) int {
	diff := anchor.Sub(firstClock)
	d := int(diff / day) // truncates toward zero: ceil for a negative diff
	if diff%day > 0 {
		d++
	}
	return max(0, d+1)
}

// ShiftJSON moves every string value of raw that is an RFC 3339 instant by days*24h and every YYYY-MM-DD value by
// days days. Everything else (keys, numbers, other strings, spacing) keeps its bytes.
func ShiftJSON(raw string, days int) string {
	if days == 0 {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '"' {
			b.WriteByte(raw[i])
			continue
		}
		end, escaped := i+1, false
		for end < len(raw) && raw[end] != '"' {
			if raw[end] == '\\' {
				escaped = true
				end++
			}
			end++
		}
		lit := raw[i+1 : min(end, len(raw))]
		if !escaped && !isKey(raw, end+1) {
			lit = shiftString(lit, days)
		}
		b.WriteByte('"')
		b.WriteString(lit)
		if end < len(raw) {
			b.WriteByte('"')
		}
		i = end
	}
	return b.String()
}

// isKey reports whether the string that ended before pos is an object key (next non-space is ':').
func isKey(raw string, pos int) bool {
	for ; pos < len(raw); pos++ {
		switch raw[pos] {
		case ' ', '\t', '\n', '\r':
		case ':':
			return true
		default:
			return false
		}
	}
	return false
}

// shiftString moves an instant or date string; adding whole days to an instant only changes its date part,
// so the time, fraction digits and offset keep their text form.
func shiftString(s string, days int) string {
	if !dateRe.MatchString(s) && !instantRe.MatchString(s) {
		return s
	}
	if _, err := time.Parse(time.RFC3339Nano, s); len(s) > dateLen && err != nil {
		return s
	}
	d, err := time.Parse(dateLayout, s[:dateLen])
	if err != nil {
		return s
	}
	return d.AddDate(0, 0, days).Format(dateLayout) + s[dateLen:]
}
