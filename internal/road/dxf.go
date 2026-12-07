package road

// A reader for the part of a DXF file the sign import uses: a port of parseDxf (M:roads/dxf-import.ts) over the npm
// package dxf-parser 1.1.2 that the old code called (D-P5-4). It reads group code and value pairs like the package's
// scanner, takes the ENTITIES section and keeps INSERT (sign), POINT (STA) and TEXT or MTEXT (labels). The other
// entities the package knows are counted as skipped; entities it does not know are not counted at all.
//
// shortcut: the HEADER, BLOCKS and TABLES sections are skipped without being parsed, and the entity types the import
// does not use (LINE, SPLINE, ...) are read for their points only. dxf-parser parses all of them and throws on a
// malformed one (a header Y before any X, a hatch it cannot read), which the old code showed as DXF_INVALID; this
// reader accepts such a file when the ENTITIES section is fine. A POLYLINE without its SEQEND made the old parser loop
// for ever (its vertex loop never advances); here it is read like any other entity. Upgrade by porting more handlers
// if a real CAD file ever differs. Vectors (dxf) cover the generated shapes.

import (
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Candidate kinds of the import.
const (
	DxfKindSign = "sign"
	DxfKindSta  = "sta"
)

// Limits of parseDxf.
const (
	dxfTextNearM     = 10  // the nearest text up to this far (m) is the label
	dxfMaxCandidates = 500 // MAX_CANDIDATES
	dxfCheckUnits    = 200 // the DXF check reads the first 200 UTF-16 units
)

// The three failures of ParseDxf, each with its own old code (DXF_INVALID, DXF_EMPTY, DXF_TOO_MANY).
var (
	ErrDxfInvalid = errors.New("road: not a readable text DXF")
	ErrDxfEmpty   = errors.New("road: no INSERT or POINT in the DXF")
	ErrDxfTooMany = errors.New("road: more than 500 INSERT and POINT in the DXF")
)

// DxfCandidate is a sign block (INSERT) or a STA point (POINT) of the drawing, in drawing coordinates (m). Text is the
// nearest TEXT or MTEXT within 10 m, nil when there is none.
type DxfCandidate struct {
	Kind  string
	Block *string
	X, Y  float64
	Text  *string
}

// DxfResult is what ParseDxf found. Skipped counts the known entities that are neither a candidate nor a label.
type DxfResult struct {
	Candidates []DxfCandidate
	Skipped    int
}

// Group codes the reader looks at (DXF reference), and the words of the file structure.
const (
	codeEntity      = 0 // starts an entity, a section or the end of one
	codeText        = 1
	codeName        = 2 // block name of an INSERT, name of a section
	codeTextMore    = 3 // MTEXT: the text comes in chunks of group 3 and then group 1
	codeX           = 10
	codeX2          = 11
	codeX3          = 12
	codeX4          = 13
	codeX5          = 14
	codeX6          = 15
	codeX7          = 16
	codeVertexCount = 90  // LWPOLYLINE: number of vertices
	codeEmbedded    = 101 // an embedded object: skip it up to the next code 0
	codeExtrusion   = 210
	yStep           = 10 // the Y group of a point is the X group + 10, the Z group + 20

	wordSection  = "SECTION"
	wordEndSec   = "ENDSEC"
	wordEOF      = "EOF"
	wordHeader   = "HEADER"
	wordTables   = "TABLES"
	wordBlocks   = "BLOCKS"
	wordEntities = "ENTITIES"

	entInsert     = "INSERT"
	entPoint      = "POINT"
	entText       = "TEXT"
	entMText      = "MTEXT"
	entLwPolyline = "LWPOLYLINE"
)

// entitySpec says which groups of an entity type matter: the point kept as its position, the points that are read and
// dropped (a broken point makes dxf-parser throw, so it must make this reader fail too), the block name, the text.
type entitySpec struct {
	at       int   // group code of the point kept as the position, 0 for none
	points   []int // group codes read as points and dropped
	name     int   // group code of the block name (INSERT)
	text     int   // group code that sets the text (TEXT)
	textMore []int // group codes that add to the text (MTEXT)
	count    int   // group code of the vertex count that has to come before the first vertex (LWPOLYLINE)
}

// entitySpecs holds the entity names dxf-parser registers a handler for (DxfParser.ts registerDefaultEntityHandlers).
var entitySpecs = map[string]entitySpec{
	entInsert:     {at: codeX, points: []int{codeExtrusion}, name: codeName},
	entPoint:      {at: codeX, points: []int{codeExtrusion}},
	entText:       {at: codeX, points: []int{codeX2}, text: codeText},
	entMText:      {at: codeX, points: []int{codeX2}, textMore: []int{codeTextMore, codeText}},
	entLwPolyline: {count: codeVertexCount},
	"LINE":        {points: []int{codeX, codeX2, codeExtrusion}},
	"CIRCLE":      {points: []int{codeX}},
	"ARC":         {points: []int{codeX}},
	"ELLIPSE":     {points: []int{codeX, codeX2}},
	"ATTDEF":      {points: []int{codeX, codeX2}},
	"DIMENSION":   {points: []int{codeX, codeX2, codeX3, codeX4, codeX5, codeX6, codeX7}},
	"SOLID":       {points: []int{codeX, codeX2, codeX3, codeX4, codeExtrusion}},
	"SPLINE":      {points: []int{codeX, codeX2, codeX3, codeX4, codeExtrusion}},
	"POLYLINE":    {points: []int{codeExtrusion}},
	"3DFACE":      {},
}

// codeRange is the group codes lo to hi.
type codeRange struct{ lo, hi int }

func (r codeRange) has(c int) bool { return c >= r.lo && c <= r.hi }

// Group codes by value type (DxfArrayScanner.ts parseGroupValue). Only the numbers and the boolean check matter here.
var (
	floatCodes = []codeRange{{10, 59}, {110, 149}, {210, 239}, {460, 469}, {1010, 1059}}
	intCodes   = []codeRange{{60, 99}, {160, 179}, {270, 289}, {370, 389}, {400, 409}, {420, 429}, {440, 459}, {1060, 1071}}
	boolCodes  = []codeRange{{290, 299}}
)

func inCodes(c int, rs []codeRange) bool {
	return slices.ContainsFunc(rs, func(r codeRange) bool { return r.has(c) })
}

// dxfGroup is one code and value pair. Number codes carry f (NaN when the parse gave NaN), all others carry s.
type dxfGroup struct {
	code int
	s    string
	f    float64
}

// isStr is `group.value === s`: only string valued codes can be equal to a string.
func (g dxfGroup) isStr(s string) bool {
	return g.s == s && !inCodes(g.code, floatCodes) && !inCodes(g.code, intCodes) && !inCodes(g.code, boolCodes)
}

// dxfScanner is DxfArrayScanner: pairs of lines, an EOF flag that rewind does not clear.
type dxfScanner struct {
	lines []string
	ptr   int
	eof   bool
	last  dxfGroup
}

func (sc *dxfScanner) hasNext() bool { return !sc.eof && sc.ptr <= len(sc.lines)-2 }

func (sc *dxfScanner) next() (dxfGroup, error) {
	if !sc.hasNext() {
		return dxfGroup{}, ErrDxfInvalid
	}
	code, ok := jsParseInt(sc.lines[sc.ptr])
	if !ok {
		code = math.MinInt // NaN: never equals a code, no value type
	}
	val := jsstr.Trim(sc.lines[sc.ptr+1])
	sc.ptr += 2
	g := dxfGroup{code: code, s: val}
	switch {
	case inCodes(code, floatCodes):
		g.f = jsParseFloat(val)
	case inCodes(code, intCodes):
		g.f = math.NaN()
		if n, ok := jsParseInt(val); ok {
			g.f = float64(n)
		}
	case inCodes(code, boolCodes) && val != "0" && val != "1":
		return dxfGroup{}, ErrDxfInvalid // parseBoolean throws
	}
	if code == codeEntity && val == wordEOF {
		sc.eof = true
	}
	sc.last = g
	return g, nil
}

func (sc *dxfScanner) rewind() { sc.ptr -= 2 }

// splitLines is `text.split(/\r\n|\r|\n/g)`.
func splitLines(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\r':
			out = append(out, text[start:i])
			if i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			start = i + 1
		case '\n':
			out = append(out, text[start:i])
			start = i + 1
		}
	}
	return append(out, text[start:])
}

var (
	intRe   = regexp.MustCompile(`^[+-]?\d+`)
	floatRe = regexp.MustCompile(`^[+-]?(?:Infinity|(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)`)
)

// jsParseInt is parseInt(s) in base 10: leading white space, a sign and digits; false for NaN.
func jsParseInt(s string) (int, bool) {
	m := intRe.FindString(jsTrimStart(s))
	if m == "" {
		return 0, false
	}
	n, err := strconv.Atoi(m)
	if err != nil { // out of range: a code that no group has, so any value serves
		return math.MaxInt, true
	}
	return n, true
}

// jsParseFloat is parseFloat(s): the longest decimal prefix after white space, NaN when there is none.
func jsParseFloat(s string) float64 {
	m := floatRe.FindString(jsTrimStart(s))
	if m == "" {
		return math.NaN()
	}
	f, _ := strconv.ParseFloat(m, 64) // an overflow gives +-Inf, like JS
	return f
}

func jsTrimStart(s string) string { return strings.TrimLeftFunc(s, jsstr.IsSpace) }

type dxfPoint struct{ x, y float64 }

// dxfEntity is what parseDxf reads of an entity. vertexCount is the group 90 of an LWPOLYLINE (NaN or 0 when absent).
type dxfEntity struct {
	typ         string
	name        *string
	at          *dxfPoint
	text        string
	vertexCount float64
}

type dxfReader struct {
	sc   *dxfScanner
	curr dxfGroup
}

func (r *dxfReader) advance() error {
	g, err := r.sc.next()
	r.curr = g
	return err
}

// point is parsePoint of dxf-parser's ParseHelpers: read the group again, then the Y group (code + 10) and a Z group
// when there is one.
func (r *dxfReader) point() (*dxfPoint, error) {
	r.sc.rewind()
	g, err := r.sc.next()
	if err != nil {
		return nil, err
	}
	code, p := g.code+yStep, &dxfPoint{x: g.f}
	if g, err = r.sc.next(); err != nil {
		return nil, err
	}
	if g.code != code {
		return nil, ErrDxfInvalid
	}
	p.y = g.f
	code += yStep
	if g, err = r.sc.next(); err != nil {
		return nil, err
	}
	if g.code != code {
		r.sc.rewind()
	}
	return p, nil
}

// common is checkCommonEntityProperties for the one code that moves the scanner. It works on a copy of the current
// group, like the original, so the outer loop's group is unchanged.
func (r *dxfReader) common(g dxfGroup) error {
	if g.code != codeEmbedded {
		return nil
	}
	for g.code != codeEntity {
		var err error
		if g, err = r.sc.next(); err != nil {
			return err
		}
	}
	r.sc.rewind()
	return nil
}

// entity reads one entity whose type group is r.curr, up to the group that ends it (a code 0, or EOF).
func (r *dxfReader) entity() (dxfEntity, error) {
	e := dxfEntity{typ: r.curr.s}
	if err := r.advance(); err != nil {
		return e, err
	}
	for !r.sc.eof && r.curr.code != codeEntity {
		if err := r.field(&e); err != nil {
			return e, err
		}
		if err := r.advance(); err != nil {
			return e, err
		}
	}
	return e, nil
}

// field reads the group r.curr into e as the spec of the entity type says.
func (r *dxfReader) field(e *dxfEntity) error {
	g, spec := r.curr, entitySpecs[e.typ]
	switch {
	case g.code == spec.at:
		p, err := r.point()
		e.at = p
		return err
	case slices.Contains(spec.points, g.code):
		_, err := r.point()
		return err
	case g.code == spec.name:
		e.name = &g.s
	case g.code == spec.text:
		e.text = g.s
	case slices.Contains(spec.textMore, g.code):
		e.text += g.s
	case g.code == spec.count:
		e.vertexCount = g.f
	case spec.count != 0 && g.code == codeX:
		if !(e.vertexCount > 0) { // the vertex reader's `!n || n <= 0` (NaN and an absent count too)
			return ErrDxfInvalid
		}
	default:
		return r.common(g)
	}
	return nil
}

// entities is parseEntities(false): the scanner is on the group after "2 ENTITIES".
func (r *dxfReader) entities() ([]dxfEntity, error) {
	var out []dxfEntity
	if err := r.advance(); err != nil {
		return nil, err
	}
	for {
		if r.curr.code != codeEntity {
			if err := r.advance(); err != nil {
				return nil, err
			}
			continue
		}
		if r.curr.isStr(wordEndSec) {
			break
		}
		if _, known := entitySpecs[r.curr.s]; !known {
			if err := r.advance(); err != nil {
				return nil, err
			}
			continue
		}
		e, err := r.entity()
		if err != nil {
			return nil, err
		}
		r.curr = r.sc.last
		out = append(out, e)
	}
	return out, r.advance() // swallow ENDSEC
}

// Ways a skipped section can meet an EOF value before its ENDSEC: HEADER never looks for it (the next read fails),
// TABLES stops and then reads on (fails), BLOCKS stops and goes on (the file may still end well, but then it has no
// entities unless an earlier section had them).
const (
	eofFails = iota
	eofReadsOn
	eofStops
)

// skipSection reads up to "0 ENDSEC" and past it.
func (r *dxfReader) skipSection(atEOF int) error {
	for {
		if err := r.advance(); err != nil {
			return err
		}
		if r.curr.code == codeEntity && r.curr.isStr(wordEndSec) {
			return r.advance()
		}
		if atEOF != eofFails && r.curr.isStr(wordEOF) {
			if atEOF == eofReadsOn {
				return r.advance()
			}
			return nil
		}
	}
}

// section reads the section whose name group is r.curr; the entities of an ENTITIES section are returned.
func (r *dxfReader) section() (entities []dxfEntity, isEntities bool, err error) {
	switch {
	case r.curr.isStr(wordHeader):
		return nil, false, r.skipSection(eofFails)
	case r.curr.isStr(wordTables):
		return nil, false, r.skipSection(eofReadsOn)
	case r.curr.isStr(wordBlocks):
		return nil, false, r.skipSection(eofStops)
	case r.curr.isStr(wordEntities):
		entities, err = r.entities()
		return entities, true, err
	}
	return nil, false, nil // another section is skipped group by group by the caller's loop
}

// parseAll is parseAll of DxfParser: the top level loop over the sections. It returns the entities of the last
// ENTITIES section, and whether there was one.
func (r *dxfReader) parseAll() ([]dxfEntity, bool, error) {
	var found []dxfEntity
	has := false
	if err := r.advance(); err != nil {
		return nil, false, err
	}
	for !r.sc.eof {
		if r.curr.code != codeEntity || !r.curr.isStr(wordSection) {
			if err := r.advance(); err != nil {
				return nil, false, err
			}
			continue
		}
		if err := r.advance(); err != nil {
			return nil, false, err
		}
		if r.curr.code != codeName { // "0 SECTION" not followed by a name
			if err := r.advance(); err != nil {
				return nil, false, err
			}
			continue
		}
		entities, isEntities, err := r.section()
		if err != nil {
			return nil, false, err
		}
		if isEntities {
			found, has = entities, true
		}
	}
	return found, has, nil
}

var (
	mtextPara   = regexp.MustCompile(`\\P`)
	mtextSpace  = regexp.MustCompile(`\\~`)
	mtextFormat = regexp.MustCompile(`\\[A-Za-z][^;\\{}]*;`)
	mtextBraces = regexp.MustCompile(`[{}]`)
	// JS \s: the Go class plus \v and the Unicode spaces
	jsSpaces = regexp.MustCompile(`[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+`)
)

// plainText drops the MTEXT format codes (`{\fArial;...}`, `\P`, `\~`) and gives one line of plain text.
func plainText(s string) string {
	s = mtextPara.ReplaceAllString(s, " ")
	s = mtextSpace.ReplaceAllString(s, " ")
	s = mtextFormat.ReplaceAllString(s, "")
	s = mtextBraces.ReplaceAllString(s, "")
	return jsstr.Trim(jsSpaces.ReplaceAllString(s, " "))
}

// Line terminators of JS regular expressions (`^` and `$` with the m flag).
const (
	lineSeparator      = ' '
	paragraphSeparator = ' '
)

func isJSLineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == lineSeparator || r == paragraphSeparator
}

// looksLikeDxf is `/^\s*(0|999)\s*$/m.test(text.slice(0, 200))`: a line of the first 200 UTF-16 units that is only 0
// or 999 (every DXF starts with a group code 0 or a 999 comment).
func looksLikeDxf(text string) bool {
	n, end := 0, 0
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if n += utf16.RuneLen(r); n > dxfCheckUnits {
			break
		}
		end += size
	}
	for _, line := range strings.FieldsFunc(text[:end], isJSLineBreak) {
		if l := jsstr.Trim(line); l == "0" || l == "999" {
			return true
		}
	}
	return false
}

// dxfLabel is a TEXT or MTEXT of the drawing, its text already plain.
type dxfLabel struct {
	x, y float64
	text string
}

// classify splits the entities into labels (TEXT and MTEXT with a position and a text), candidates (INSERT and POINT
// with a position) and the rest, counted as skipped.
func classify(entities []dxfEntity) (labels []dxfLabel, found []DxfCandidate, skipped int) {
	for _, e := range entities {
		switch {
		case (e.typ == entText || e.typ == entMText) && e.at != nil && e.text != "":
			labels = append(labels, dxfLabel{e.at.x, e.at.y, plainText(e.text)})
		case e.typ == entInsert && e.at != nil:
			found = append(found, DxfCandidate{Kind: DxfKindSign, Block: e.name, X: e.at.x, Y: e.at.y})
		case e.typ == entPoint && e.at != nil:
			found = append(found, DxfCandidate{Kind: DxfKindSta, X: e.at.x, Y: e.at.y})
		default:
			skipped++
		}
	}
	return labels, found, skipped
}

// attachLabels gives each candidate the text of the nearest label within 10 m (the first of equally near ones).
func attachLabels(found []DxfCandidate, labels []dxfLabel) {
	for i := range found {
		c := &found[i]
		best, bestText := -1.0, ""
		for _, l := range labels {
			if d := jsmath.Hypot(l.x-c.X, l.y-c.Y); d <= dxfTextNearM && (best < 0 || d < best) {
				best, bestText = d, l.text
			}
		}
		if bestText != "" { // `best?.text || null`: an empty label counts as the nearest, then as none
			c.Text = &bestText
		}
	}
}

// ParseDxf reads the DXF text: INSERT is a sign candidate (the block name), POINT a STA candidate, and the nearest
// TEXT or MTEXT within 10 m is its label. ErrDxfInvalid, ErrDxfEmpty and ErrDxfTooMany say what is wrong.
// shortcut: drawing units are taken as metres ($INSUNITS is ignored), like the old code.
func ParseDxf(text string) (DxfResult, error) {
	r := &dxfReader{sc: &dxfScanner{lines: splitLines(text)}}
	if !r.sc.hasNext() {
		return DxfResult{}, ErrDxfInvalid
	}
	entities, has, err := r.parseAll()
	if err != nil || !has || !looksLikeDxf(text) {
		return DxfResult{}, ErrDxfInvalid
	}
	labels, found, skipped := classify(entities)
	switch {
	case len(found) == 0:
		return DxfResult{}, ErrDxfEmpty
	case len(found) > dxfMaxCandidates:
		return DxfResult{}, ErrDxfTooMany
	}
	attachLabels(found, labels)
	return DxfResult{Candidates: found, Skipped: skipped}, nil
}

// signKeywords is KEYWORDS of dxf-import.ts, first match wins.
var signKeywords = []struct {
	re       *regexp.Regexp
	signType string
}{
	{regexp.MustCompile(`BATAS|SPEED|KECEPATAN`), "speed_limit"},
	{regexp.MustCompile(`STOP`), "stop"},
	{regexp.MustCompile(`TANJAK|UPHILL`), "uphill"},
	{regexp.MustCompile(`TURUN|DOWNHILL`), "downhill"},
	{regexp.MustCompile(`TIKUNG|CURVE`), "sharp_curve"},
	{regexp.MustCompile(`SIMPANG|INTERSECT`), "intersection"},
	{regexp.MustCompile(`DEBU|DUST`), "dust"},
	{regexp.MustCompile(`ALAT|EQUIP`), "equipment_area"},
	{regexp.MustCompile(`SALIP|NYALIP|OVERTAK`), "no_overtaking"}, // "menyalip" = me + nyalip
}

// GuessSignType guesses the sign type from a CAD block name; false when no keyword matches.
// shortcut: strings.ToUpper maps one rune to one rune, JS toUpperCase also maps "ß" to "SS"; no keyword has that letter.
func GuessSignType(block string) (string, bool) {
	b := strings.ToUpper(block)
	for _, k := range signKeywords {
		if k.re.MatchString(b) {
			return k.signType, true
		}
	}
	return "", false
}
