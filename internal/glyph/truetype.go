package glyph

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Font is a parsed TrueType (sfnt) font: enough of the tables to turn a rune
// into a scalable glyph outline and its advance width. Pure standard library.
type Font struct {
	unitsPerEm  int
	numGlyphs   int
	locaLong    bool
	loca        []byte
	glyf        []byte
	hmtx        []byte
	numHMetrics int
	cmap        map[rune]uint16
}

// ErrNoGlyf is returned for fonts without a TrueType glyf table (e.g. CFF/OTF,
// which is handled by a separate outline path).
var ErrNoGlyf = errors.New("glyph: font has no glyf table (CFF outlines not supported here)")

func be16(b []byte, o int) uint16 { return binary.BigEndian.Uint16(b[o:]) }
func bei16(b []byte, o int) int16 { return int16(binary.BigEndian.Uint16(b[o:])) }
func be32(b []byte, o int) uint32 { return binary.BigEndian.Uint32(b[o:]) }
func f2dot14(b []byte, o int) float64 { return float64(bei16(b, o)) / 16384.0 }

// readSfntTables parses an sfnt table directory (TrueType, 'true', or OTTO),
// returning each table's bytes by tag.
func readSfntTables(data []byte) (map[string][]byte, error) {
	if len(data) < 12 {
		return nil, errors.New("glyph: sfnt too short")
	}
	numTables := int(be16(data, 4))
	if numTables > 512 {
		return nil, errors.New("glyph: implausible table count")
	}
	tables := map[string][]byte{}
	for i := 0; i < numTables; i++ {
		rec := 12 + i*16
		if rec+16 > len(data) {
			return nil, errors.New("glyph: truncated table directory")
		}
		tag := string(data[rec : rec+4])
		off := int(be32(data, rec+8))
		length := int(be32(data, rec+12))
		if off < 0 || off+length > len(data) {
			continue
		}
		tables[tag] = data[off : off+length]
	}
	return tables, nil
}

// Parse reads a TrueType font program (as embedded in a PDF or a .ttf file).
func Parse(data []byte) (*Font, error) {
	tables, err := readSfntTables(data)
	if err != nil {
		return nil, err
	}
	head, ok := tables["head"]
	if !ok || len(head) < 54 {
		return nil, errors.New("glyph: missing head table")
	}
	maxp, ok := tables["maxp"]
	if !ok || len(maxp) < 6 {
		return nil, errors.New("glyph: missing maxp table")
	}
	f := &Font{
		unitsPerEm: int(be16(head, 18)),
		numGlyphs:  int(be16(maxp, 4)),
		locaLong:   bei16(head, 50) == 1,
		loca:       tables["loca"],
		glyf:       tables["glyf"],
		hmtx:       tables["hmtx"],
	}
	if f.unitsPerEm == 0 {
		f.unitsPerEm = 1000
	}
	if hhea, ok := tables["hhea"]; ok && len(hhea) >= 36 {
		f.numHMetrics = int(be16(hhea, 34))
	}
	if f.glyf == nil || f.loca == nil {
		return nil, ErrNoGlyf
	}
	if cm, ok := tables["cmap"]; ok {
		f.cmap = parseCmap(cm)
	}
	return f, nil
}

// UnitsPerEm is the font's design grid size.
func (f *Font) UnitsPerEm() int { return f.unitsPerEm }

// NumGlyphs is the number of glyphs in the font.
func (f *Font) NumGlyphs() int { return f.numGlyphs }

// GlyphIndex maps a rune to its glyph id (0 = .notdef / missing).
func (f *Font) GlyphIndex(r rune) uint16 {
	if f.cmap == nil {
		return 0
	}
	return f.cmap[r]
}

// Advance returns the glyph's horizontal advance in font units.
func (f *Font) Advance(gid uint16) int {
	if f.numHMetrics == 0 || len(f.hmtx) == 0 {
		return f.unitsPerEm / 2
	}
	i := int(gid)
	if i >= f.numHMetrics {
		i = f.numHMetrics - 1
	}
	if i*4+2 > len(f.hmtx) {
		return f.unitsPerEm / 2
	}
	return int(be16(f.hmtx, i*4))
}

// glyphRange returns the [start,end) byte range of a glyph in the glyf table.
func (f *Font) glyphRange(gid uint16) (int, int, bool) {
	i := int(gid)
	if i < 0 || i >= f.numGlyphs {
		return 0, 0, false
	}
	var start, end int
	if f.locaLong {
		if (i+1)*4+4 > len(f.loca) {
			return 0, 0, false
		}
		start = int(be32(f.loca, i*4))
		end = int(be32(f.loca, i*4+4))
	} else {
		if (i+1)*2+2 > len(f.loca) {
			return 0, 0, false
		}
		start = int(be16(f.loca, i*2)) * 2
		end = int(be16(f.loca, i*2+2)) * 2
	}
	if start >= end || end > len(f.glyf) {
		return 0, 0, false
	}
	return start, end, true
}

// GlyphContours returns the glyph outline as flattened contours in FONT UNITS
// (Y grows upward, per the font's coordinate system). Composite glyphs are
// resolved. An empty result means a blank glyph (e.g. space).
func (f *Font) GlyphContours(gid uint16) ([][]Point, error) {
	return f.glyphContours(gid, 0)
}

func (f *Font) glyphContours(gid uint16, depth int) ([][]Point, error) {
	if depth > 8 {
		return nil, errors.New("glyph: composite recursion too deep")
	}
	start, end, ok := f.glyphRange(gid)
	if !ok {
		return nil, nil // blank
	}
	g := f.glyf[start:end]
	if len(g) < 10 {
		return nil, nil
	}
	nc := int(bei16(g, 0))
	if nc >= 0 {
		return f.simpleGlyph(g[10:], nc)
	}
	return f.compositeGlyph(g[10:], depth)
}

func (f *Font) simpleGlyph(b []byte, nc int) ([][]Point, error) {
	if nc == 0 {
		return nil, nil
	}
	o := 0
	endPts := make([]int, nc)
	for i := 0; i < nc; i++ {
		if o+2 > len(b) {
			return nil, errors.New("glyph: bad endPts")
		}
		endPts[i] = int(be16(b, o))
		o += 2
	}
	np := endPts[nc-1] + 1
	if np <= 0 || np > 20000 {
		return nil, fmt.Errorf("glyph: implausible point count %d", np)
	}
	if o+2 > len(b) {
		return nil, errors.New("glyph: bad instructionLength")
	}
	insLen := int(be16(b, o))
	o += 2 + insLen
	if o > len(b) {
		return nil, errors.New("glyph: instructions overflow")
	}

	flags := make([]byte, np)
	for i := 0; i < np; {
		if o >= len(b) {
			return nil, errors.New("glyph: flags overflow")
		}
		fl := b[o]
		o++
		flags[i] = fl
		i++
		if fl&0x08 != 0 { // REPEAT_FLAG
			if o >= len(b) {
				return nil, errors.New("glyph: repeat overflow")
			}
			rep := int(b[o])
			o++
			for r := 0; r < rep && i < np; r++ {
				flags[i] = fl
				i++
			}
		}
	}

	xs := make([]float64, np)
	x := 0
	for i := 0; i < np; i++ {
		fl := flags[i]
		switch {
		case fl&0x02 != 0: // X_SHORT_VECTOR
			if o >= len(b) {
				return nil, errors.New("glyph: x overflow")
			}
			dx := int(b[o])
			o++
			if fl&0x10 == 0 { // POSITIVE_X_SHORT bit clear => negative
				dx = -dx
			}
			x += dx
		case fl&0x10 == 0: // not SAME => 16-bit delta
			if o+2 > len(b) {
				return nil, errors.New("glyph: x16 overflow")
			}
			x += int(bei16(b, o))
			o += 2
		}
		xs[i] = float64(x)
	}
	ys := make([]float64, np)
	y := 0
	for i := 0; i < np; i++ {
		fl := flags[i]
		switch {
		case fl&0x04 != 0: // Y_SHORT_VECTOR
			if o >= len(b) {
				return nil, errors.New("glyph: y overflow")
			}
			dy := int(b[o])
			o++
			if fl&0x20 == 0 {
				dy = -dy
			}
			y += dy
		case fl&0x20 == 0:
			if o+2 > len(b) {
				return nil, errors.New("glyph: y16 overflow")
			}
			y += int(bei16(b, o))
			o += 2
		}
		ys[i] = float64(y)
	}

	var contours [][]Point
	s := 0
	for ci := 0; ci < nc; ci++ {
		e := endPts[ci]
		if e < s || e >= np {
			break
		}
		contours = append(contours, buildContour(xs[s:e+1], ys[s:e+1], flags[s:e+1])...)
		s = e + 1
	}
	return contours, nil
}

// buildContour converts one TrueType contour (points with on/off-curve flags,
// quadratic) into a flattened polyline, inserting implied on-curve midpoints
// between consecutive off-curve points.
func buildContour(xs, ys []float64, flags []byte) [][]Point {
	n := len(xs)
	if n == 0 {
		return nil
	}
	on := func(i int) bool { return flags[i%n]&0x01 != 0 }
	pt := func(i int) Point { return Point{xs[i%n], ys[i%n]} }
	mid := func(a, b Point) Point { return Point{(a.X + b.X) / 2, (a.Y + b.Y) / 2} }

	// Find a starting on-curve point, or synthesize one.
	startIdx := -1
	for i := 0; i < n; i++ {
		if on(i) {
			startIdx = i
			break
		}
	}
	var p Path
	var startPt Point
	if startIdx < 0 {
		startPt = mid(pt(0), pt(1))
		startIdx = 0
		p.MoveTo(startPt)
	} else {
		startPt = pt(startIdx)
		p.MoveTo(startPt)
	}

	var prevOff *Point
	for k := 1; k <= n; k++ {
		i := startIdx + k
		cur := pt(i)
		if on(i) {
			if prevOff != nil {
				p.QuadTo(*prevOff, cur)
				prevOff = nil
			} else {
				p.LineTo(cur)
			}
		} else {
			if prevOff != nil {
				m := mid(*prevOff, cur)
				p.QuadTo(*prevOff, m)
			}
			c := cur
			prevOff = &c
		}
	}
	if prevOff != nil {
		p.QuadTo(*prevOff, startPt)
	}
	p.Close()
	return p.Contours()
}

func (f *Font) compositeGlyph(b []byte, depth int) ([][]Point, error) {
	var out [][]Point
	o := 0
	for {
		if o+4 > len(b) {
			break
		}
		flags := be16(b, o)
		compGID := be16(b, o+2)
		o += 4
		var dx, dy float64
		if flags&0x0001 != 0 { // ARG_1_AND_2_ARE_WORDS
			if o+4 > len(b) {
				break
			}
			a := bei16(b, o)
			c := bei16(b, o+2)
			o += 4
			if flags&0x0002 != 0 { // ARGS_ARE_XY_VALUES
				dx, dy = float64(a), float64(c)
			}
		} else {
			if o+2 > len(b) {
				break
			}
			a := int8(b[o])
			c := int8(b[o+1])
			o += 2
			if flags&0x0002 != 0 {
				dx, dy = float64(a), float64(c)
			}
		}
		a, bb, cc, d := 1.0, 0.0, 0.0, 1.0
		switch {
		case flags&0x0008 != 0: // WE_HAVE_A_SCALE
			s := f2dot14(b, o)
			o += 2
			a, d = s, s
		case flags&0x0040 != 0: // WE_HAVE_AN_X_AND_Y_SCALE
			a = f2dot14(b, o)
			d = f2dot14(b, o+2)
			o += 4
		case flags&0x0080 != 0: // WE_HAVE_A_TWO_BY_TWO
			a = f2dot14(b, o)
			bb = f2dot14(b, o+2)
			cc = f2dot14(b, o+4)
			d = f2dot14(b, o+6)
			o += 8
		}
		sub, err := f.glyphContours(compGID, depth+1)
		if err != nil {
			return nil, err
		}
		for _, ct := range sub {
			nc := make([]Point, len(ct))
			for i, q := range ct {
				nc[i] = Point{X: a*q.X + cc*q.Y + dx, Y: bb*q.X + d*q.Y + dy}
			}
			out = append(out, nc)
		}
		if flags&0x0020 == 0 { // no MORE_COMPONENTS
			break
		}
	}
	return out, nil
}

// parseCmap builds a rune→gid map from the best available cmap subtable
// (prefers a Unicode format-12 or format-4 table).
func parseCmap(cm []byte) map[rune]uint16 {
	if len(cm) < 4 {
		return nil
	}
	n := int(be16(cm, 2))
	bestOff, bestScore := -1, -1
	for i := 0; i < n; i++ {
		rec := 4 + i*8
		if rec+8 > len(cm) {
			break
		}
		plat := be16(cm, rec)
		enc := be16(cm, rec+2)
		off := int(be32(cm, rec+4))
		score := 0
		switch {
		case plat == 3 && enc == 10: // Windows UCS-4
			score = 5
		case plat == 3 && enc == 1: // Windows BMP
			score = 4
		case plat == 0: // Unicode
			score = 3
		case plat == 3 && enc == 0: // Windows symbol
			score = 1
		}
		if score > bestScore && off < len(cm) {
			bestScore, bestOff = score, off
		}
	}
	if bestOff < 0 {
		return nil
	}
	sub := cm[bestOff:]
	if len(sub) < 2 {
		return nil
	}
	switch be16(sub, 0) {
	case 4:
		return cmapFormat4(sub)
	case 12:
		return cmapFormat12(sub)
	case 6:
		return cmapFormat6(sub)
	}
	return nil
}

func cmapFormat4(b []byte) map[rune]uint16 {
	if len(b) < 14 {
		return nil
	}
	segX2 := int(be16(b, 6))
	segCount := segX2 / 2
	endO := 14
	startO := endO + segX2 + 2
	deltaO := startO + segX2
	rangeO := deltaO + segX2
	if rangeO+segX2 > len(b) {
		return nil
	}
	out := map[rune]uint16{}
	for s := 0; s < segCount; s++ {
		end := be16(b, endO+s*2)
		start := be16(b, startO+s*2)
		delta := be16(b, deltaO+s*2)
		rangeOff := be16(b, rangeO+s*2)
		if start > end {
			continue
		}
		for c := int(start); c <= int(end); c++ {
			if c == 0xFFFF {
				continue
			}
			var g uint16
			if rangeOff == 0 {
				g = uint16(c) + delta
			} else {
				idx := rangeO + s*2 + int(rangeOff) + (c-int(start))*2
				if idx+2 > len(b) {
					continue
				}
				g = be16(b, idx)
				if g != 0 {
					g += delta
				}
			}
			if g != 0 {
				out[rune(c)] = g
			}
		}
	}
	return out
}

func cmapFormat12(b []byte) map[rune]uint16 {
	if len(b) < 16 {
		return nil
	}
	ng := int(be32(b, 12))
	out := map[rune]uint16{}
	for i := 0; i < ng; i++ {
		o := 16 + i*12
		if o+12 > len(b) {
			break
		}
		sc := be32(b, o)
		ec := be32(b, o+4)
		sg := be32(b, o+8)
		for c := sc; c <= ec && c-sc < 100000; c++ {
			out[rune(c)] = uint16(sg + (c - sc))
		}
	}
	return out
}

func cmapFormat6(b []byte) map[rune]uint16 {
	if len(b) < 10 {
		return nil
	}
	first := int(be16(b, 6))
	count := int(be16(b, 8))
	out := map[rune]uint16{}
	for i := 0; i < count; i++ {
		o := 10 + i*2
		if o+2 > len(b) {
			break
		}
		out[rune(first+i)] = be16(b, o)
	}
	return out
}
