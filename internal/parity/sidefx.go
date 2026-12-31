package parity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/replay"
)

// capturedStreams are the streams whose new entries (the JSON of their data field) belong to a case.
var capturedStreams = []string{realtime.StreamOps, realtime.StreamMapconvJobs}

const (
	syncLimit = time.Minute
	scanCount = 1000
	// Redis TYPE answers that keyValue reads.
	redisTypeString = "string"
	redisTypeHash   = "hash"
	redisTypeList   = "list"
	redisTypeSet    = "set"
	redisTypeNone   = "none"
	pubsubPrefix    = "pubsub "
)

// IgnoredColumn is one column left out of a table compare, with the reason.
type IgnoredColumn struct {
	Column string `yaml:"column"`
	Reason string `yaml:"reason"`
}

// Tables is parity/tables.yaml: per table, the columns that are not compared (now()-filled, identity values).
type Tables map[string][]IgnoredColumn

// LoadTables reads parity/tables.yaml. Every ignored column needs a reason.
func LoadTables(file string) (Tables, error) {
	b, err := os.ReadFile(file) //nolint:gosec // path comes from the CLI flag of the developer running the tool
	if err != nil {
		return nil, err
	}
	return ParseTables(b)
}

// ParseTables decodes and validates tables.yaml.
func ParseTables(b []byte) (Tables, error) {
	var t Tables
	if err := DecodeStrict(b, &t); err != nil && !errors.Is(err, io.EOF) { // EOF: file with only comments
		return nil, fmt.Errorf("tables.yaml: %w", err)
	}
	for name, cols := range t {
		for _, c := range cols {
			if c.Column == "" || strings.TrimSpace(c.Reason) == "" {
				return nil, fmt.Errorf("tables.yaml: table %s: every ignored column needs column and reason", name)
			}
		}
	}
	return t, nil
}

func (t Tables) ignored(table string) []string {
	cols := make([]string, 0, len(t[table]))
	for _, c := range t[table] {
		cols = append(cols, c.Column)
	}
	return cols
}

// Effects is the database and Redis of one backend: it runs setup, and captures what a case changed.
// Either part may be nil; a case that needs the missing part fails with a message.
type Effects struct {
	db     *pgx.Conn
	rdb    *redis.Client
	shared *redis.Client // number 0 of the same server (access:version, login limits); nil when rdb is number 0
	sub    *subLog
	tables Tables
	// last is where the previous case's Collect stopped reading Redis; nil before the first case and after a
	// Late call has reported what came after it.
	last *collectPoint
}

// collectPoint is where a Collect stopped: the last id per captured stream and the pub/sub message count it saw.
type collectPoint struct {
	caseName string
	ids      map[string]string
	msgs     int
}

// Late is what reached Redis after a case's Collect and before the next thing started (the next case, or the
// end of the run). The next Mark resets to the tail, so without this such effects would be lost.
type Late struct {
	AfterCase string
	Streams   map[string][]any
	Pub       map[string][]any
}

func (l *Late) empty() bool { return l == nil || len(l.Streams) == 0 && len(l.Pub) == 0 }

// Late reports what arrived on Redis since the last Collect and forgets that point. It returns nil when there
// is nothing (or no earlier case).
func (e *Effects) Late(ctx context.Context) (*Late, error) {
	if e.rdb == nil || e.last == nil {
		return nil, nil //nolint:nilnil // nil means nothing arrived late
	}
	last := *e.last
	e.last = nil
	streams, pub, _, err := e.redisSince(ctx, last.ids, last.msgs)
	if err != nil {
		return nil, err
	}
	l := &Late{AfterCase: last.caseName, Streams: streams, Pub: pub}
	if l.empty() {
		return nil, nil //nolint:nilnil // nil means nothing arrived late
	}
	return l, nil
}

// Mark is the state of a side before a case: the last id of each captured stream, how many pub/sub messages were
// seen.
type Mark struct {
	ids  map[string]string
	msgs int
}

// Captured is what a case changed on one side. Every part is compared old against new.
type Captured struct {
	Streams map[string][]any // per captured stream (evt:ops, mapconv:jobs), entries added during the case as the JSON of their data field
	Pub     map[string][]any // pub/sub messages per channel, in order
	Keys    map[string]any   // values of the keys matching redis_keys
	Tables  map[string][]any // rows of the tables of the case
}

// OpenEffects connects to the database (pgURL, may be empty) and Redis (redisURL, may be empty) of one side and
// starts the pub/sub listener. Only local hosts are allowed and never the ports of the dev stacks: the harness
// runs the SQL and Redis commands of the cases.
func OpenEffects(ctx context.Context, pgURL, redisURL string, tables Tables) (*Effects, error) {
	e := &Effects{tables: tables}
	if pgURL != "" {
		cfg, err := pgx.ParseConfig(pgURL)
		if err != nil {
			return nil, errors.New("database URL is not valid") // the pgx error can repeat the password
		}
		if err := replay.CheckLocalAddr("database", cfg.Host, fmt.Sprint(cfg.Port)); err != nil {
			return nil, err
		}
		cfg.RuntimeParams["TimeZone"] = "UTC" // timestamps in table dumps
		if e.db, err = pgx.ConnectConfig(ctx, cfg); err != nil {
			return nil, fmt.Errorf("connect database %s:%d: %w", cfg.Host, cfg.Port, err)
		}
	}
	if redisURL != "" {
		opt, err := redis.ParseURL(redisURL)
		if err != nil {
			return nil, errors.New("redis URL is not valid")
		}
		host, port, _ := strings.Cut(opt.Addr, ":")
		if err := replay.CheckLocalAddr("redis", host, port); err != nil {
			return nil, err
		}
		e.rdb = redis.NewClient(opt)
		if opt.DB != 0 {
			all := *opt
			all.DB = 0
			e.shared = redis.NewClient(&all)
		}
		if e.sub, err = startSubLog(ctx, e.rdb); err != nil {
			_ = e.Close(ctx)
			return nil, err
		}
	}
	return e, nil
}

// Close releases the connections.
func (e *Effects) Close(ctx context.Context) error {
	var errs []error
	if e.sub != nil {
		errs = append(errs, e.sub.close())
	}
	if e.rdb != nil {
		errs = append(errs, e.rdb.Close())
	}
	if e.shared != nil {
		errs = append(errs, e.shared.Close())
	}
	if e.db != nil {
		errs = append(errs, e.db.Close(ctx))
	}
	return errors.Join(errs...)
}

// ForSite makes Publish use the channels of one site (`<site>:<channel>`), as both backends do.
func (e *Effects) ForSite(siteID string) *Effects {
	if e != nil && e.rdb != nil && siteID != "" {
		realtime.ForSite(e.rdb, siteID)
	}
	return e
}

// Publish puts a raw message on a channel of this side's Redis.
func (e *Effects) Publish(ctx context.Context, channel, message string) error {
	if e.rdb == nil {
		return errors.New("no Redis connected for this side")
	}
	return e.rdb.Publish(ctx, channel, message).Err()
}

// Setup runs setup_sql on the database and redis_setup on Redis.
func (e *Effects) Setup(ctx context.Context, c Case) error {
	if len(c.SetupSQL) > 0 && e.db == nil {
		return errors.New("setup_sql needs --old-db/--new-db")
	}
	for i, q := range c.SetupSQL {
		// Simple protocol: a statement may hold several commands.
		if _, err := e.db.PgConn().Exec(ctx, q).ReadAll(); err != nil {
			return fmt.Errorf("setup_sql %d: %w", i+1, err)
		}
	}
	if len(c.RedisSetup) > 0 && e.rdb == nil {
		return errors.New("redis_setup needs --old-redis/--new-redis")
	}
	for i, cmd := range c.RedisSetup {
		args := make([]any, len(cmd))
		for j, a := range cmd {
			args[j] = a
		}
		if err := e.rdb.Do(ctx, args...).Err(); err != nil {
			return fmt.Errorf("redis_setup %d (%s): %w", i+1, cmd[0], err)
		}
	}
	return nil
}

// Mark records the state before the case (after the login of the role).
func (e *Effects) Mark(ctx context.Context) (Mark, error) {
	m := Mark{ids: map[string]string{}}
	if e.rdb == nil {
		return m, nil
	}
	for _, s := range capturedStreams {
		last, err := e.rdb.XRevRangeN(ctx, s, "+", "-", 1).Result()
		if err != nil {
			return m, fmt.Errorf("XREVRANGE %s: %w", s, err)
		}
		if len(last) > 0 {
			m.ids[s] = last[0].ID
		}
	}
	var err error
	if m.msgs, err = e.sub.sync(ctx); err != nil {
		return m, err
	}
	return m, nil
}

// Collect reads what changed since the mark: new evt:ops entries, pub/sub messages, the keys of the case and
// the rows of its tables.
func (e *Effects) Collect(ctx context.Context, m Mark, c Case) (*Captured, error) {
	cp := &Captured{Streams: map[string][]any{}, Pub: map[string][]any{}, Keys: map[string]any{}, Tables: map[string][]any{}}
	if len(c.RedisKeys) > 0 && e.rdb == nil {
		return nil, errors.New("redis_keys needs --old-redis/--new-redis")
	}
	if e.rdb != nil {
		if err := e.collectRedis(ctx, m, c, cp); err != nil {
			return nil, err
		}
	}
	if len(c.Tables) > 0 && e.db == nil {
		return nil, errors.New("tables needs --old-db/--new-db")
	}
	for _, name := range c.Tables {
		rows, err := e.dumpTable(ctx, name)
		if err != nil {
			return nil, err
		}
		cp.Tables[name] = rows
	}
	return cp, nil
}

// redisSince reads, per captured stream, the entries after ids[stream] and the pub/sub messages after the first
// `msgs`, as parsed JSON. A stream without new entries has no key. It also returns the last id it saw per stream
// (the given one when none) and the message count it synced to.
func (e *Effects) redisSince(ctx context.Context, ids map[string]string, msgs int) (streams, pub map[string][]any, point collectPoint, err error) {
	n, err := e.sub.sync(ctx)
	if err != nil {
		return nil, nil, point, err
	}
	pub = map[string][]any{}
	for _, msg := range e.sub.since(msgs, n) {
		pub[msg.Channel] = append(pub[msg.Channel], decodeText(msg.Payload))
	}
	streams = map[string][]any{}
	point = collectPoint{ids: map[string]string{}, msgs: n}
	for _, s := range capturedStreams {
		id := ids[s]
		start := "-"
		if id != "" {
			start = "(" + id // exclusive: needs Redis 6.2
		}
		entries, err := e.rdb.XRange(ctx, s, start, "+").Result()
		if err != nil {
			return nil, nil, point, fmt.Errorf("XRANGE %s: %w", s, err)
		}
		for _, en := range entries {
			raw, _ := en.Values[realtime.StreamDataField].(string)
			streams[s] = append(streams[s], decodeText(raw))
			id = en.ID
		}
		point.ids[s] = id
	}
	return streams, pub, point, nil
}

func (e *Effects) collectRedis(ctx context.Context, m Mark, c Case, cp *Captured) error {
	streams, pub, point, err := e.redisSince(ctx, m.ids, m.msgs)
	if err != nil {
		return err
	}
	cp.Streams, cp.Pub = streams, pub
	point.caseName = c.Name
	e.last = &point
	for _, pat := range c.RedisKeys {
		if err := collectKeys(ctx, e.rdb, "", pat, cp.Keys); err != nil {
			return err
		}
		if e.shared == nil {
			continue
		}
		if err := collectKeys(ctx, e.shared, "0/", pat, cp.Keys); err != nil {
			return err
		}
	}
	return nil
}

// collectKeys reads the keys matching pattern on rdb; mark goes before their names.
func collectKeys(ctx context.Context, rdb *redis.Client, mark, pattern string, into map[string]any) error {
	iter := rdb.Scan(ctx, 0, pattern, scanCount).Iterator()
	keys := slices.Collect(iter.Vals(ctx))
	if err := iter.Err(); err != nil {
		return fmt.Errorf("SCAN %s: %w", pattern, err)
	}
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		v, err := keyValue(ctx, rdb, k)
		if errors.Is(err, redis.Nil) {
			continue // expired between SCAN and read
		}
		if err != nil {
			return fmt.Errorf("read key %s: %w", k, err)
		}
		into[mark+k] = v
	}
	return nil
}

// keyValue reads a key by its type: a string as parsed JSON (or text), a hash as an object, a list in order, a
// set sorted. TTLs are not compared (they move with the clock). Other types are only named.
func keyValue(ctx context.Context, rdb *redis.Client, k string) (any, error) {
	typ, err := rdb.Type(ctx, k).Result()
	if err != nil {
		return nil, err
	}
	switch typ {
	case redisTypeString:
		s, err := rdb.Get(ctx, k).Result()
		return decodeText(s), err
	case redisTypeHash:
		h, err := rdb.HGetAll(ctx, k).Result()
		out := make(map[string]any, len(h))
		for f, v := range h {
			out[f] = decodeText(v)
		}
		return out, err
	case redisTypeList:
		l, err := rdb.LRange(ctx, k, 0, -1).Result()
		return decodeAll(l), err
	case redisTypeSet:
		s, err := rdb.SMembers(ctx, k).Result()
		sort.Strings(s)
		return decodeAll(s), err
	case redisTypeNone:
		return nil, redis.Nil
	}
	return "<" + typ + ">", nil
}

func decodeAll(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = decodeText(s)
	}
	return out
}

// decodeText parses a Redis string as JSON, or keeps the text when it is not JSON.
func decodeText(s string) any {
	if v, ok := parseJSON([]byte(s)); ok {
		return v
	}
	return s
}

const pkQuery = `SELECT a.attname FROM pg_index i
	JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
	WHERE i.indrelid = $1::regclass AND i.indisprimary ORDER BY array_position(i.indkey::int2[], a.attnum)`

// dumpTable returns the rows of a table (name, or schema.name) as JSON objects (column to value), without the columns listed for it in
// tables.yaml, ordered by primary key (by the whole row when there is none). Timestamps come out in UTC.
func (e *Effects) dumpTable(ctx context.Context, name string) ([]any, error) {
	ident := pgx.Identifier(strings.Split(name, ".")).Sanitize()
	r, err := e.db.Query(ctx, pkQuery, ident)
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", name, err)
	}
	pk, err := pgx.CollectRows(r, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", name, err)
	}
	order := `r::text COLLATE "C"`
	if len(pk) > 0 {
		cols := make([]string, len(pk))
		for i, c := range pk {
			cols[i] = pgx.Identifier{c}.Sanitize()
		}
		order = strings.Join(cols, ", ")
	}
	q := "SELECT (to_jsonb(r) - $1::text[])::text FROM " + ident + " r ORDER BY " + order
	r, err = e.db.Query(ctx, q, e.tables.ignored(name))
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", name, err)
	}
	rows, err := pgx.CollectRows(r, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", name, err)
	}
	out := make([]any, len(rows))
	for i, s := range rows {
		out[i] = decodeText(s)
	}
	return out, nil
}

// CompareEffects lists the differences between the side effects of the two backends. allow is already filtered
// to the case. A part that is empty on both sides is not compared, so a rule for it is not reported as stale.
func CompareEffects(o, n *Captured, allow AllowList) []Diff {
	if o == nil || n == nil {
		return nil
	}
	var out []Diff
	add := func(label, source, channel string, ov, nv []any) {
		if len(ov) == 0 && len(nv) == 0 {
			return
		}
		for _, d := range compareValues(ov, nv, allow.For(source, channel)) {
			d.Path = label + " " + d.Path
			out = append(out, d)
		}
	}
	for _, s := range unionKeys(o.Streams, n.Streams) {
		add("redis:"+s, SourceRedis, s, o.Streams[s], n.Streams[s])
	}
	for _, ch := range unionKeys(o.Pub, n.Pub) {
		add("redis:"+pubsubPrefix+ch, SourceRedis, ch, o.Pub[ch], n.Pub[ch])
	}
	for _, k := range unionKeys(o.Keys, n.Keys) {
		ov, oOK := o.Keys[k]
		nv, nOK := n.Keys[k]
		if !oOK || !nOK {
			out = append(out, Diff{"redis:key " + k, present(ov, oOK), present(nv, nOK), "key exists on one side only"})
			continue
		}
		for _, d := range compareValues(ov, nv, allow.For(SourceRedis, k)) {
			d.Path = "redis:key " + k + " " + d.Path
			out = append(out, d)
		}
	}
	for _, t := range unionKeys(o.Tables, n.Tables) {
		add("table:"+t, SourceTable, t, o.Tables[t], n.Tables[t])
	}
	return out
}

func unionKeys[V any](a, b map[string]V) []string {
	seen := map[string]bool{}
	var keys []string
	for _, m := range []map[string]V{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// subMsg is one captured pub/sub message.
type subMsg struct{ Channel, Payload string }

// subLog keeps every message on ui:events, ui:unit:* and cmd:sim, in arrival order, in memory. It is the
// in-memory sibling of replay.Capture (which writes a file for ui:* and cmd:*): per-case slices are needed here.
type subLog struct {
	ps    *redis.PubSub
	mu    sync.Mutex
	msgs  []subMsg
	pongs chan string
	done  chan struct{}
	err   error // written before done is closed
	seq   int
}

func startSubLog(ctx context.Context, rdb *redis.Client) (*subLog, error) {
	// the leading * takes the site prefix (`bka:ui:events`)
	patterns := []string{"*" + realtime.ChannelUIEvents, "*" + realtime.ChannelUIUnit("*"), "*" + realtime.ChannelSimCommand}
	ps := rdb.PSubscribe(ctx, patterns...)
	for range len(patterns) {
		msg, err := ps.Receive(ctx)
		if err != nil {
			_ = ps.Close()
			return nil, fmt.Errorf("PSUBSCRIBE: %w", err)
		}
		if _, ok := msg.(*redis.Subscription); !ok {
			_ = ps.Close()
			return nil, fmt.Errorf("PSUBSCRIBE: unexpected reply %T", msg)
		}
	}
	s := &subLog{ps: ps, pongs: make(chan string, 1), done: make(chan struct{})}
	go s.loop(ctx)
	return s, nil
}

func (s *subLog) loop(ctx context.Context) {
	for {
		msg, err := s.ps.Receive(ctx)
		if err != nil {
			s.err = err
			close(s.done)
			return
		}
		switch m := msg.(type) {
		case *redis.Message:
			s.mu.Lock()
			s.msgs = append(s.msgs, subMsg{m.Channel, m.Payload})
			s.mu.Unlock()
		case *redis.Pong:
			s.pongs <- m.Payload
		}
	}
}

// sync returns once every message published before the call was received (a PING on the same connection is
// answered after them) and the number of messages seen so far.
func (s *subLog) sync(ctx context.Context) (int, error) {
	s.seq++
	token := fmt.Sprintf("parity-sync-%d", s.seq)
	if err := s.ps.Ping(ctx, token); err != nil {
		return 0, err
	}
	for {
		select {
		case p := <-s.pongs:
			if p == token {
				s.mu.Lock()
				defer s.mu.Unlock()
				return len(s.msgs), nil
			}
		case <-s.done:
			return 0, s.err
		case <-time.After(syncLimit):
			return 0, errors.New("pub/sub listener did not answer PING")
		}
	}
}

func (s *subLog) since(from, to int) []subMsg {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.msgs[from:to])
}

func (s *subLog) close() error {
	err := s.ps.Close()
	<-s.done
	return err
}
