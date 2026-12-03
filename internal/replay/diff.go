package replay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	maxDetails = 20 // diff lines kept per table / events / redis; the total is always counted
	allowedTok = "=<allowed>"
	pathSep    = "."
	anySeg     = "*"
)

// AllowTable lets one column of one table differ.
type AllowTable struct {
	Table  string `yaml:"table"`
	Column string `yaml:"column"`
	Reason string `yaml:"reason"`
}

// AllowEvent lets one JSON path of one event type differ (Type is the payload's "type", else the channel).
type AllowEvent struct {
	Type   string `yaml:"type"`
	Path   string `yaml:"path"`
	Reason string `yaml:"reason"`
}

// AllowRedis lets one JSON path of the keys matching Key (path.Match glob) differ.
type AllowRedis struct {
	Key    string `yaml:"key"`
	Path   string `yaml:"path"`
	Reason string `yaml:"reason"`
}

// AllowList is parity/worker-allow.yaml. Paths are dot separated, `*` matches one key or array index.
type AllowList struct {
	Tables []AllowTable `yaml:"tables"`
	Events []AllowEvent `yaml:"events"`
	Redis  []AllowRedis `yaml:"redis"`
}

// ParseAllow reads an allow list strictly: unknown fields and entries without a reason are refused.
func ParseAllow(b []byte) (*AllowList, error) {
	var a AllowList
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&a); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	for _, e := range a.Tables {
		if e.Table == "" || e.Column == "" || e.Reason == "" {
			return nil, fmt.Errorf("entri tables %+v butuh table, column dan reason", e)
		}
	}
	for _, e := range a.Events {
		if e.Type == "" || badPath(e.Path) || e.Reason == "" {
			return nil, fmt.Errorf("entri events %+v butuh type, path (tanpa segmen kosong) dan reason", e)
		}
	}
	for _, e := range a.Redis {
		if e.Key == "" || badPath(e.Path) || e.Reason == "" {
			return nil, fmt.Errorf("entri redis %+v butuh key, path (tanpa segmen kosong) dan reason", e)
		}
	}
	return &a, nil
}

func badPath(p string) bool { return slices.Contains(strings.Split(p, pathSep), "") }

// Differ compares snapshots and remembers which allow entries excused a difference.
type Differ struct {
	allow  *AllowList
	used   map[string]bool
	detail map[string]int
	// Diffs holds up to maxDetails descriptions per source; Total counts every difference.
	Diffs []string
	Total int
}

// NewDiffer compares under allow.
func NewDiffer(allow *AllowList) *Differ {
	return &Differ{allow: allow, used: map[string]bool{}, detail: map[string]int{}}
}

func (d *Differ) add(source, msg string) {
	d.Total++
	if d.detail[source] < maxDetails {
		d.Diffs = append(d.Diffs, source+": "+msg)
	}
	d.detail[source]++
}

// Unmatched lists the allow entries that excused no difference in this run.
func (d *Differ) Unmatched() []string {
	var out []string
	for i, e := range d.allow.Tables {
		if !d.used["t"+strconv.Itoa(i)] {
			out = append(out, fmt.Sprintf("tables %s.%s", e.Table, e.Column))
		}
	}
	for i, e := range d.allow.Events {
		if !d.used["e"+strconv.Itoa(i)] {
			out = append(out, fmt.Sprintf("events %s %s", e.Type, e.Path))
		}
	}
	for i, e := range d.allow.Redis {
		if !d.used["r"+strconv.Itoa(i)] {
			out = append(out, fmt.Sprintf("redis %s %s", e.Key, e.Path))
		}
	}
	return out
}

func lines(b []byte) []string {
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// Table compares two snapshot files of one table row by row (line 1 is the column list).
func (d *Differ) Table(name string, oldB, newB []byte) {
	o, n := lines(oldB), lines(newB)
	if o[0] != n[0] {
		d.add(name, fmt.Sprintf("kolom beda: %q / %q", o[0], n[0]))
		return
	}
	allowed := map[int]int{}
	for i, c := range strings.Split(o[0], "\t") {
		for k, e := range d.allow.Tables {
			if e.Table == name && e.Column == c {
				allowed[i] = k
			}
		}
	}
	for i := 1; i < min(len(o), len(n)); i++ {
		if o[i] == n[i] {
			continue
		}
		oc, nc := strings.Split(o[i], "\t"), strings.Split(n[i], "\t")
		var hits []int
		bad := len(oc) != len(nc)
		for j := 0; !bad && j < len(oc); j++ {
			if oc[j] == nc[j] {
				continue
			}
			k, ok := allowed[j]
			bad = !ok
			hits = append(hits, k)
		}
		if bad {
			d.add(name, fmt.Sprintf("baris %d: old %q / new %q", i, o[i], n[i]))
			continue
		}
		for _, k := range hits {
			d.used["t"+strconv.Itoa(k)] = true
		}
	}
	if len(o) != len(n) {
		d.add(name, fmt.Sprintf("jumlah baris old %d / new %d", len(o)-1, len(n)-1))
	}
}

// eventType is the payload's "type", else the channel.
func eventType(e Event) string {
	var v struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(e.Payload), &v) != nil || v.Type == "" {
		return e.Channel
	}
	return v.Type
}

// Events compares events by position: raw bytes equal, or equal after the allowed paths of that event type are
// masked (key order and number text still count).
func (d *Differ) Events(oldE, newE []Event) {
	for i := 0; i < len(oldE) && i < len(newE); i++ {
		o, n := oldE[i], newE[i]
		if o.Channel == n.Channel && o.Payload == n.Payload {
			continue
		}
		typ := eventType(o)
		var pats []string
		var idx []int
		for k, e := range d.allow.Events {
			if e.Type == typ {
				pats, idx = append(pats, e.Path), append(idx, k)
			}
		}
		if o.Channel == n.Channel && len(pats) > 0 && d.maskedEqual("e", o.Payload, n.Payload, pats, idx) {
			continue
		}
		d.add("events", fmt.Sprintf("#%d %s %s: old %.300s / new %.300s", i, o.Channel, typ, o.Payload, n.Payload))
	}
	if len(oldE) != len(newE) {
		d.add("events", fmt.Sprintf("jumlah event old %d / new %d", len(oldE), len(newE)))
	}
}

// maskedEqual flattens both JSON texts with the allowed paths masked; on a match it marks the entries whose
// path was present.
func (d *Differ) maskedEqual(kind, a, b string, pats []string, idx []int) bool {
	fa, ha, errA := flatten(a, pats)
	fb, hb, errB := flatten(b, pats)
	if errA != nil || errB != nil || !slices.Equal(fa, fb) {
		return false
	}
	for i := range pats {
		if ha[i] || hb[i] {
			d.used[kind+strconv.Itoa(idx[i])] = true
		}
	}
	return true
}

// Redis compares the snapshot keys; worker:state as decoded JSON where an absent key equals null
// (TS undefined vs Go nil), the others like events.
func (d *Differ) Redis(oldKV, newKV []KV) {
	nv := map[string]string{}
	for _, kv := range newKV {
		nv[kv.Key] = kv.Value
	}
	seen := map[string]bool{}
	for _, kv := range oldKV {
		seen[kv.Key] = true
		v, ok := nv[kv.Key]
		switch {
		case !ok:
			d.add("redis", kv.Key+" tidak ada di new")
		case v == kv.Value:
		case !d.redisEqual(kv.Key, kv.Value, v):
			d.add("redis", fmt.Sprintf("%s: old %.300s / new %.300s", kv.Key, kv.Value, v))
		}
	}
	for _, kv := range newKV {
		if !seen[kv.Key] {
			d.add("redis", kv.Key+" tidak ada di old")
		}
	}
}

func (d *Differ) redisEqual(key, a, b string) bool {
	var pats []string
	var idx []int
	for k, e := range d.allow.Redis {
		if ok, _ := path.Match(e.Key, key); ok {
			pats, idx = append(pats, e.Path), append(idx, k)
		}
	}
	if key != realtime.KeyWorkerState {
		return len(pats) > 0 && d.maskedEqual("r", a, b, pats, idx)
	}
	if !looseEqual(a, b, pats) {
		return false
	}
	// an entry is used only when the values differ without it
	for i, k := range idx {
		if !looseEqual(a, b, slices.Delete(slices.Clone(pats), i, i+1)) {
			d.used["r"+strconv.Itoa(k)] = true
		}
	}
	return true
}

func looseEqual(a, b string, pats []string) bool {
	va, errA := decodeLoose(a, pats)
	vb, errB := decodeLoose(b, pats)
	return errA == nil && errB == nil && reflect.DeepEqual(va, vb)
}

// decodeLoose decodes with UseNumber and drops null members and the allowed paths.
func decodeLoose(s string, pats []string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return prune(v, "", pats), nil
}

func prune(v any, p string, pats []string) any {
	switch t := v.(type) {
	case map[string]any:
		for k, c := range t {
			cp := join(p, k)
			if c == nil || matchAny(pats, cp) {
				delete(t, k)
				continue
			}
			t[k] = prune(c, cp, pats)
		}
	case []any:
		for i, c := range t {
			cp := join(p, strconv.Itoa(i))
			if matchAny(pats, cp) {
				c = nil
			}
			t[i] = prune(c, cp, pats)
		}
	}
	return v
}

func join(p, seg string) string {
	if p == "" {
		return seg
	}
	return p + pathSep + seg
}

func matchPath(pat, p string) bool {
	if p == "" {
		return false // the root (a whole payload) is never allowed to differ
	}
	ps, xs := strings.Split(pat, pathSep), strings.Split(p, pathSep)
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if ps[i] != anySeg && ps[i] != xs[i] {
			return false
		}
	}
	return true
}

func matchAny(pats []string, p string) bool {
	return slices.ContainsFunc(pats, func(pat string) bool { return matchPath(pat, p) })
}

// flattener turns JSON into ordered `path<token>` lines; a value at an allowed path becomes one masked line.
type flattener struct {
	dec  *json.Decoder
	pats []string
	hit  []bool
	out  []string
}

func flatten(s string, pats []string) ([]string, []bool, error) {
	f := &flattener{dec: json.NewDecoder(strings.NewReader(s)), pats: pats, hit: make([]bool, len(pats))}
	f.dec.UseNumber()
	if err := f.value("", false); err != nil {
		return nil, nil, err
	}
	if _, err := f.dec.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, errors.New("data sesudah nilai JSON")
	}
	return f.out, f.hit, nil
}

func (f *flattener) value(p string, skip bool) error {
	tok, err := f.dec.Token()
	if err != nil {
		return err
	}
	if !skip {
		for i, pat := range f.pats {
			if matchPath(pat, p) {
				f.hit[i], skip = true, true
			}
		}
		if skip {
			f.out = append(f.out, p+allowedTok)
		}
	}
	emit := func(s string) {
		if !skip {
			f.out = append(f.out, p+s)
		}
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		emit("=" + scalar(tok))
		return nil
	}
	emit(string(delim))
	for i := 0; f.dec.More(); i++ {
		seg := strconv.Itoa(i)
		if delim == '{' {
			k, err := f.dec.Token()
			if err != nil {
				return err
			}
			seg, _ = k.(string)
		}
		if err := f.value(join(p, seg), skip); err != nil {
			return err
		}
	}
	end, err := f.dec.Token()
	if err != nil {
		return err
	}
	emit(fmt.Sprint(end))
	return nil
}

func scalar(tok json.Token) string {
	switch t := tok.(type) {
	case string:
		return strconv.Quote(t)
	case json.Number:
		return "#" + t.String()
	default:
		return fmt.Sprint(t) // bool or nil
	}
}

// Count is the number of rows or events on each side.
type Count struct {
	Name     string
	Old, New int
}

// Summary is what DiffDirs compared.
type Summary struct {
	Tables, Events []Count
	RedisKeys      Count
}

// DiffDirs compares two snapshot folders written by `replay run`.
func DiffDirs(oldDir, newDir string, d *Differ) (Summary, error) {
	var s Summary
	names := make([]string, 0, len(Compared)+1)
	for _, t := range Compared {
		names = append(names, t.Table)
	}
	for _, name := range append(names, telemetryName, otherName) {
		o, err := os.ReadFile(filepath.Join(oldDir, tablesDir, name+".tsv")) //nolint:gosec // snapshot folder
		if err != nil {
			return s, err
		}
		n, err := os.ReadFile(filepath.Join(newDir, tablesDir, name+".tsv")) //nolint:gosec // snapshot folder
		if err != nil {
			return s, err
		}
		d.Table(name, o, n)
		s.Tables = append(s.Tables, Count{name, len(lines(o)) - 1, len(lines(n)) - 1})
	}
	oe, err := readNDJSON[Event](filepath.Join(oldDir, EventsFile))
	if err != nil {
		return s, err
	}
	ne, err := readNDJSON[Event](filepath.Join(newDir, EventsFile))
	if err != nil {
		return s, err
	}
	d.Events(oe, ne)
	s.Events = countEvents(oe, ne)
	ok, err := readNDJSON[KV](filepath.Join(oldDir, redisFile))
	if err != nil {
		return s, err
	}
	nk, err := readNDJSON[KV](filepath.Join(newDir, redisFile))
	if err != nil {
		return s, err
	}
	d.Redis(ok, nk)
	s.RedisKeys = Count{"redis keys", len(ok), len(nk)}
	return s, nil
}

func countEvents(oe, ne []Event) []Count {
	idx := map[string]int{}
	var out []Count
	for side, evs := range [][]Event{oe, ne} {
		for _, e := range evs {
			t := eventType(e)
			i, ok := idx[t]
			if !ok {
				i = len(out)
				idx[t] = i
				out = append(out, Count{Name: t})
			}
			if side == 0 {
				out[i].Old++
			} else {
				out[i].New++
			}
		}
	}
	slices.SortFunc(out, func(a, b Count) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// WriteReport writes the markdown report.
func WriteReport(w io.Writer, oldDir, newDir string, s Summary, d *Differ) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Worker replay diff\n\nold: `%s`, new: `%s`, %d diff(s).\n\n", oldDir, newDir, d.Total)
	b.WriteString("| Tabel | old | new |\n| --- | --- | --- |\n")
	for _, c := range s.Tables {
		fmt.Fprintf(&b, "| %s | %d | %d |\n", c.Name, c.Old, c.New)
	}
	b.WriteString("\n| Event | old | new |\n| --- | --- | --- |\n")
	for _, c := range append(s.Events, s.RedisKeys) {
		fmt.Fprintf(&b, "| %s | %d | %d |\n", c.Name, c.Old, c.New)
	}
	if len(d.Diffs) > 0 {
		b.WriteString("\n## Diff\n\n")
		for _, l := range d.Diffs {
			fmt.Fprintf(&b, "- %s\n", strings.ReplaceAll(l, "\n", " "))
		}
	}
	if un := d.Unmatched(); len(un) > 0 {
		b.WriteString("\n## Entri allow yang tidak terpakai\n\n")
		for _, l := range un {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
