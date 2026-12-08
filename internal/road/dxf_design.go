package road

// A reader for a pit design DXF: a port of parseDxfDesign (M:roads/dxf-import.ts) over the npm package dxf-parser
// 1.1.2, built on the scanner of dxf.go. It keeps POLYLINE (with its VERTEX entities, z per vertex), LWPOLYLINE (group 38
// elevation, group 70 closed flag), LINE (two points) and POINT (z); the other entities dxf-parser knows are read like
// the sign import reads them (a broken one still makes the file DXF_INVALID) and dropped.
//
// shortcut: two shapes that made dxf-parser loop for ever give DXF_INVALID or end the polyline here: a POLYLINE without
// its SEQEND (its vertex loop never advanced) ends at the next entity, and an LWPOLYLINE vertex whose X group is followed
// straight by a group the vertex reader does not know (the reader rewinds onto the same X group again and again) is
// DXF_INVALID. The old request never answered for those files. The rest of dxf.go's shortcuts (HEADER, TABLES and
// BLOCKS skipped) hold here too.

import (
	"errors"
	"math"
)

// DesignMaxVertices is MAX_DESIGN_VERTICES: the most vertices (line vertices plus points) a design may have.
const DesignMaxVertices = 100_000

// The failures of ParseDxfDesign besides ErrDxfInvalid (DXF_EMPTY and DXF_TOO_MANY with the design texts).
var (
	ErrDesignEmpty   = errors.New("road: no line or point in the design DXF")
	ErrDesignTooMany = errors.New("road: more than 100000 vertices in the design DXF")
)

// DesignLine is a POLYLINE, LWPOLYLINE or LINE in drawing coordinates (m). Elev is the z of all vertices when they are
// equal (POLYLINE) or the group 38 elevation (LWPOLYLINE), nil otherwise; Closed is the closed flag (never a LINE).
type DesignLine struct {
	Layer  string
	Coords [][2]float64
	Elev   *float64
	Closed bool
}

// DesignPoint is a POINT in drawing coordinates (m), Elev its z or nil.
type DesignPoint struct {
	Layer string
	X, Y  float64
	Elev  *float64
}

// DesignResult is what ParseDxfDesign found, in file order.
type DesignResult struct {
	Lines  []DesignLine
	Points []DesignPoint
}

// Entity names and group codes of the design reader (DXF reference, dxf-parser entity handlers).
const (
	entLine        = "LINE"
	entPolyline    = "POLYLINE"
	entVertex      = "VERTEX"
	entSeqEnd      = "SEQEND"
	defaultLayer   = "0"
	codeLayer      = 8
	codeY          = 20
	codeZ          = 30
	codeElevation  = 38
	codeFlags      = 70
	codeSubclass   = 100
	codeThickness  = 39
	codeWidthStart = 40
	codeWidthEnd   = 41
	codeBulge      = 42
	codeWidth      = 43  // LWPOLYLINE constant width
	codeTangent    = 50  // VERTEX curve fit tangent
	codeMesh1      = 71  // POLYLINE mesh counts and densities, VERTEX face indices: 71 to 74 (75 POLYLINE only)
	codeMesh2      = 72  //
	codeMesh3      = 73  //
	codeMesh4      = 74  //
	codeMesh5      = 75  //
	codeExtrusionY = 220 // LWPOLYLINE reads the extrusion as three plain values
	codeExtrusionZ = 230 //

	designMinLineVertices = 2
	groupsBack            = 2 // the scanner position of the group 10 just read: two groups back (code and value)
)

// designVertex is a point of an entity. A coordinate the file did not give is NaN: the old code only asks whether a
// value is a finite number, and NaN never equals another z either.
type designVertex struct{ x, y, z float64 }

func newDesignVertex() designVertex { return designVertex{math.NaN(), math.NaN(), math.NaN()} }

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// finitePtr is `finite(v) ? v : null`.
func finitePtr(f float64) *float64 {
	if !finite(f) {
		return nil
	}
	return &f
}

// jsOddBit is `(v & 1) !== 0` of a group value: ToInt32 keeps the parity of the integer part; NaN and Infinity are 0.
func jsOddBit(f float64) bool {
	if !finite(f) {
		return false
	}
	return math.Mod(math.Trunc(f), 2) != 0 //nolint:mnd // parity
}

// designEnt is what the design reader keeps of an entity.
type designEnt struct {
	typ       string
	layer     *string
	vertices  []designVertex
	pos       *designVertex
	elevation float64 // LWPOLYLINE group 38, NaN when absent
	shape     bool
}

func newDesignEnt(typ string) designEnt { return designEnt{typ: typ, elevation: math.NaN()} }

type designReader struct{ *dxfReader }

// commonProps is checkCommonEntityProperties: the layer (group 8), and the embedded object skip of dxf.go.
func (r designReader) commonProps(e *designEnt) error {
	if r.curr.code == codeLayer {
		s := r.curr.s
		e.layer = &s
	}
	return r.common(r.curr)
}

// point3 is parsePoint with the z kept: the group again, the Y group, and the Z group when there is one.
func (r designReader) point3() (designVertex, error) {
	v := newDesignVertex()
	r.sc.rewind()
	g, err := r.sc.next()
	if err != nil {
		return v, err
	}
	code := g.code + yStep
	v.x = g.f
	if g, err = r.sc.next(); err != nil {
		return v, err
	}
	if g.code != code {
		return v, ErrDxfInvalid
	}
	v.y = g.f
	code += yStep
	if g, err = r.sc.next(); err != nil {
		return v, err
	}
	if g.code != code {
		r.sc.rewind()
		return v, nil
	}
	v.z = g.f
	return v, nil
}

// body runs field on every group of the entity, up to the group that ends it (a code 0, or EOF), like the loop of
// every dxf-parser entity handler.
func (r designReader) body(field func() error) error {
	if err := r.advance(); err != nil {
		return err
	}
	for !r.sc.eof && r.curr.code != codeEntity {
		if err := field(); err != nil {
			return err
		}
		if err := r.advance(); err != nil {
			return err
		}
	}
	return nil
}

// pointEnt is the POINT handler: position (group 10, with z), extrusion, thickness and the subclass marker.
func (r designReader) pointEnt() (designEnt, error) {
	e := newDesignEnt(entPoint)
	err := r.body(func() error {
		switch r.curr.code {
		case codeX:
			p, err := r.point3()
			e.pos = &p
			return err
		case codeExtrusion:
			_, err := r.point()
			return err
		case codeThickness, codeSubclass:
			return nil
		}
		return r.commonProps(&e)
	})
	return e, err
}

// lineEnt is the LINE handler: the start point (group 10) goes first, every end point (group 11) is appended.
func (r designReader) lineEnt() (designEnt, error) {
	e := newDesignEnt(entLine)
	err := r.body(func() error {
		switch r.curr.code {
		case codeX:
			p, err := r.point3()
			e.vertices = append([]designVertex{p}, e.vertices...)
			return err
		case codeX2:
			p, err := r.point3()
			e.vertices = append(e.vertices, p)
			return err
		case codeExtrusion:
			_, err := r.point()
			return err
		case codeSubclass:
			return nil
		}
		return r.commonProps(&e)
	})
	return e, err
}

// lwPolylineEnt is the LWPOLYLINE handler. Its group 210, 220, 230 are plain values here (not a point), and every group
// 10 starts the vertex reader again, which replaces the vertices read so far.
func (r designReader) lwPolylineEnt() (designEnt, error) {
	e := newDesignEnt(entLwPolyline)
	count, lastStart := 0.0, -1
	err := r.body(func() error {
		switch r.curr.code {
		case codeElevation:
			e.elevation = r.curr.f
		case codeFlags:
			e.shape = jsOddBit(r.curr.f)
		case codeVertexCount:
			count = r.curr.f
		case codeX:
			start := r.sc.ptr - groupsBack
			if start == lastStart { // the old reader would come back here for ever (see the shortcut at the top)
				return ErrDxfInvalid
			}
			lastStart = start
			vs, err := r.lwVertices(count)
			e.vertices = vs
			return err
		case codeThickness, codeWidth, codeExtrusion, codeExtrusionY, codeExtrusionZ:
			return nil
		default:
			return r.commonProps(&e)
		}
		return nil
	})
	return e, err
}

// lwVertices is parseLWPolylineVertices: n vertices of groups 10, 20, 30, 40, 41, 42. A group it does not know ends the
// list (the scanner goes back two groups, so the caller reads the group before it again).
func (r designReader) lwVertices(n float64) ([]designVertex, error) {
	if !(n > 0) { // `!n || n <= 0`
		return nil, ErrDxfInvalid
	}
	var vs []designVertex
	curr := r.sc.last
	for i := 0.0; i < n; i++ {
		if r.sc.eof || curr.code == codeEntity {
			// every vertex left would be empty, and the caller drops vertices without x and y; stop instead of looping n
			// times
			break
		}
		v, next, stop, err := r.lwVertex(curr)
		if err != nil {
			return nil, err
		}
		if stop {
			if v != nil {
				vs = append(vs, *v)
			}
			r.sc.rewind()
			return vs, nil
		}
		curr = next
		vs = append(vs, *v)
	}
	r.sc.rewind()
	return vs, nil
}

// lwVertex reads one vertex from curr on: it ends at the next group 10, a code 0 or EOF (next is the group it stopped
// at), or at an unknown group (stop, the scanner one group back). v is nil when an unknown group came before any group 10.
func (r designReader) lwVertex(curr dxfGroup) (v *designVertex, next dxfGroup, stop bool, err error) {
	vx, started := newDesignVertex(), false
	for !r.sc.eof && curr.code != codeEntity {
		switch curr.code {
		case codeX:
			if started {
				return &vx, curr, false, nil
			}
			vx.x, started = curr.f, true
		case codeY:
			vx.y = curr.f
		case codeZ:
			vx.z = curr.f
		case codeWidthStart, codeWidthEnd, codeBulge:
		default:
			r.sc.rewind()
			if !started {
				return nil, curr, true, nil
			}
			return &vx, curr, true, nil
		}
		if curr, err = r.sc.next(); err != nil {
			return nil, curr, false, err
		}
	}
	return &vx, curr, false, nil
}

// polylineEnt is the POLYLINE handler: its own groups (only the closed flag and the extrusion point matter), then the
// VERTEX entities up to SEQEND.
func (r designReader) polylineEnt() (designEnt, error) {
	e := newDesignEnt(entPolyline)
	err := r.body(func() error {
		switch r.curr.code {
		case codeFlags:
			e.shape = jsOddBit(r.curr.f)
		case codeExtrusion:
			_, err := r.point()
			return err
		case codeX, codeY, codeZ, codeThickness, codeWidthStart, codeWidthEnd, codeMesh1, codeMesh2, codeMesh3, codeMesh4, codeMesh5:
		default:
			return r.commonProps(&e)
		}
		return nil
	})
	if err != nil {
		return e, err
	}
	for !r.sc.eof && r.curr.code == codeEntity {
		switch r.curr.s {
		case entVertex:
			v, err := r.vertexEnt()
			if err != nil {
				return e, err
			}
			e.vertices = append(e.vertices, v)
			r.curr = r.sc.last
			continue
		case entSeqEnd:
			var seq designEnt
			return e, r.body(func() error { return r.commonProps(&seq) })
		}
		return e, nil // another entity: no SEQEND (see the shortcut at the top)
	}
	return e, nil
}

// vertexEnt is the VERTEX handler: groups 10, 20 and 30 one by one (not as a point).
func (r designReader) vertexEnt() (designVertex, error) {
	v := newDesignVertex()
	var own designEnt
	err := r.body(func() error {
		switch r.curr.code {
		case codeX:
			v.x = r.curr.f
		case codeY:
			v.y = r.curr.f
		case codeZ:
			v.z = r.curr.f
		case codeWidthStart, codeWidthEnd, codeBulge, codeFlags, codeTangent, codeMesh1, codeMesh2, codeMesh3, codeMesh4:
		default:
			return r.commonProps(&own)
		}
		return nil
	})
	return v, err
}

// entities is parseEntities(false) with the design handlers; the other entity names dxf-parser knows are read by the
// sign reader and dropped.
func (r designReader) entities() ([]designEnt, error) {
	var out []designEnt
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
		var (
			e   designEnt
			err error
			use = true
		)
		switch r.curr.s {
		case entPoint:
			e, err = r.pointEnt()
		case entLine:
			e, err = r.lineEnt()
		case entLwPolyline:
			e, err = r.lwPolylineEnt()
		case entPolyline:
			e, err = r.polylineEnt()
		default:
			if _, known := entitySpecs[r.curr.s]; !known {
				if err := r.advance(); err != nil {
					return nil, err
				}
				continue
			}
			_, err = r.entity()
			use = false
		}
		if err != nil {
			return nil, err
		}
		r.curr = r.sc.last
		if use {
			out = append(out, e)
		}
	}
	return out, r.advance() // swallow ENDSEC
}

// parseAll is dxfReader.parseAll with the design entities: the entities of the last ENTITIES section, and whether there
// was one.
func (r designReader) parseAll() ([]designEnt, bool, error) {
	var found []designEnt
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
		if r.curr.code != codeName {
			if err := r.advance(); err != nil {
				return nil, false, err
			}
			continue
		}
		if r.curr.isStr(wordEntities) {
			entities, err := r.entities()
			if err != nil {
				return nil, false, err
			}
			found, has = entities, true
			continue
		}
		if _, _, err := r.section(); err != nil { // HEADER, TABLES, BLOCKS skipped; another name is read on group by group
			return nil, false, err
		}
	}
	return found, has, nil
}

// designLine turns a POLYLINE, LWPOLYLINE or LINE into a line: vertices without a finite x and y are dropped, and a line
// with fewer than 2 vertices left is no line (false).
func designLine(e designEnt, layer string) (DesignLine, bool) {
	var vs []designVertex
	for _, v := range e.vertices {
		if finite(v.x) && finite(v.y) {
			vs = append(vs, v)
		}
	}
	if len(vs) < designMinLineVertices {
		return DesignLine{}, false
	}
	l := DesignLine{Layer: layer, Coords: make([][2]float64, len(vs)), Closed: e.typ != entLine && e.shape}
	switch e.typ {
	case entLwPolyline:
		l.Elev = finitePtr(e.elevation)
	case entPolyline:
		z, same := vs[0].z, true
		for _, v := range vs {
			same = same && v.z == z
		}
		if finite(z) && same {
			l.Elev = &z
		}
	}
	for i, v := range vs {
		l.Coords[i] = [2]float64{v.x, v.y}
	}
	return l, true
}

// ParseDxfDesign reads a pit design DXF: POLYLINE (z per vertex), LWPOLYLINE (elevation), LINE (2 points) and POINT
// (z). A line's elevation is the z when all its vertices share it, else nil; coordinates stay 2D. ErrDxfInvalid,
// ErrDesignEmpty and ErrDesignTooMany say what is wrong.
// shortcut: drawing units are taken as metres ($INSUNITS is ignored); arcs, splines and blocks are not read (old code).
func ParseDxfDesign(text string) (DesignResult, error) {
	r := designReader{&dxfReader{sc: &dxfScanner{lines: splitLines(text)}}}
	if !r.sc.hasNext() {
		return DesignResult{}, ErrDxfInvalid
	}
	entities, has, err := r.parseAll()
	if err != nil || !has || !looksLikeDxf(text) {
		return DesignResult{}, ErrDxfInvalid
	}
	var out DesignResult
	vertices := 0
	for _, e := range entities {
		layer := defaultLayer
		if e.layer != nil {
			layer = *e.layer
		}
		if e.typ == entPoint {
			if e.pos != nil && finite(e.pos.x) && finite(e.pos.y) {
				out.Points = append(out.Points, DesignPoint{Layer: layer, X: e.pos.x, Y: e.pos.y, Elev: finitePtr(e.pos.z)})
				vertices++
			}
			continue
		}
		if l, ok := designLine(e, layer); ok {
			out.Lines = append(out.Lines, l)
			vertices += len(l.Coords)
		}
	}
	switch {
	case len(out.Lines)+len(out.Points) == 0:
		return DesignResult{}, ErrDesignEmpty
	case vertices > DesignMaxVertices:
		return DesignResult{}, ErrDesignTooMany
	}
	return out, nil
}
