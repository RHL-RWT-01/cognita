package glyph

import (
	"encoding/binary"
	"math"
	"testing"
)

// buildTestFont synthesizes a minimal valid TrueType font with two glyphs:
// glyph 0 = .notdef (empty), glyph 1 = a 100..900 square. 'A' maps to glyph 1.
func buildTestFont() []byte {
	u16 := func(v uint16) []byte { b := make([]byte, 2); binary.BigEndian.PutUint16(b, v); return b }
	u32 := func(v uint32) []byte { b := make([]byte, 4); binary.BigEndian.PutUint32(b, v); return b }
	i16 := func(v int16) []byte { return u16(uint16(v)) }

	// head: 54 bytes. unitsPerEm@18=1000, indexToLocFormat@50=0 (short).
	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:], 1000)
	binary.BigEndian.PutUint16(head[50:], 0)

	// maxp: numGlyphs@4=2.
	maxp := make([]byte, 6)
	binary.BigEndian.PutUint16(maxp[4:], 2)

	// hhea: 36 bytes, numberOfHMetrics@34=2.
	hhea := make([]byte, 36)
	binary.BigEndian.PutUint16(hhea[34:], 2)

	// hmtx: glyph0 advance=600, glyph1 advance=700.
	hmtx := []byte{}
	hmtx = append(hmtx, u16(600)...)
	hmtx = append(hmtx, u16(0)...)
	hmtx = append(hmtx, u16(700)...)
	hmtx = append(hmtx, u16(0)...)

	// glyf: glyph1 = square, one contour, 4 on-curve points, 16-bit deltas.
	var g []byte
	g = append(g, i16(1)...)   // numberOfContours
	g = append(g, i16(100)...) // xMin
	g = append(g, i16(100)...) // yMin
	g = append(g, i16(900)...) // xMax
	g = append(g, i16(900)...) // yMax
	g = append(g, u16(3)...)   // endPtsOfContours[0]
	g = append(g, u16(0)...)   // instructionLength
	g = append(g, 0x01, 0x01, 0x01, 0x01)
	g = append(g, i16(100)...) // x deltas: 100,800,0,-800 -> 100,900,900,100
	g = append(g, i16(800)...)
	g = append(g, i16(0)...)
	g = append(g, i16(-800)...)
	g = append(g, i16(100)...) // y deltas: 100,0,800,0 -> 100,100,900,900
	g = append(g, i16(0)...)
	g = append(g, i16(800)...)
	g = append(g, i16(0)...)
	glyf := g

	// loca (short): offsets/2 for glyphs 0,1 and end. glyph0 empty.
	loca := []byte{}
	loca = append(loca, u16(0)...)                   // glyph0 start = 0
	loca = append(loca, u16(0)...)                   // glyph1 start = 0
	loca = append(loca, u16(uint16(len(glyf)/2))...) // end

	// cmap: 1 subtable (3,1) -> format 6 contiguous, firstCode='A', 1 entry.
	sub := []byte{}
	sub = append(sub, u16(6)...)    // format
	sub = append(sub, u16(12)...)   // length
	sub = append(sub, u16(0)...)    // language
	sub = append(sub, u16(0x41)...) // firstCode 'A'
	sub = append(sub, u16(1)...)    // entryCount
	sub = append(sub, u16(1)...)    // glyphIndexArray[0] -> glyph 1
	cmap := []byte{}
	cmap = append(cmap, u16(0)...)  // version
	cmap = append(cmap, u16(1)...)  // numTables
	cmap = append(cmap, u16(3)...)  // platformID
	cmap = append(cmap, u16(1)...)  // encodingID
	cmap = append(cmap, u32(12)...) // offset
	cmap = append(cmap, sub...)

	tables := []struct {
		tag  string
		data []byte
	}{
		{"cmap", cmap}, {"glyf", glyf}, {"head", head}, {"hhea", hhea},
		{"hmtx", hmtx}, {"loca", loca}, {"maxp", maxp},
	}

	n := len(tables)
	out := make([]byte, 12+n*16)
	binary.BigEndian.PutUint32(out[0:], 0x00010000) // sfnt version
	binary.BigEndian.PutUint16(out[4:], uint16(n))
	off := len(out)
	for i, tb := range tables {
		rec := 12 + i*16
		copy(out[rec:rec+4], tb.tag)
		binary.BigEndian.PutUint32(out[rec+8:], uint32(off))
		binary.BigEndian.PutUint32(out[rec+12:], uint32(len(tb.data)))
		out = append(out, tb.data...)
		for len(out)%4 != 0 { // align tables to 4 bytes
			out = append(out, 0)
		}
		off = len(out)
	}
	return out
}

func TestParseAndGlyphOutline(t *testing.T) {
	f, err := Parse(buildTestFont())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if f.UnitsPerEm() != 1000 {
		t.Errorf("unitsPerEm = %d, want 1000", f.UnitsPerEm())
	}
	if f.NumGlyphs() != 2 {
		t.Errorf("numGlyphs = %d, want 2", f.NumGlyphs())
	}

	gid := f.GlyphIndex('A')
	if gid != 1 {
		t.Fatalf("GlyphIndex('A') = %d, want 1", gid)
	}
	if adv := f.Advance(gid); adv != 700 {
		t.Errorf("Advance = %d, want 700", adv)
	}

	contours, err := f.GlyphContours(gid)
	if err != nil {
		t.Fatalf("GlyphContours: %v", err)
	}
	if len(contours) != 1 {
		t.Fatalf("expected 1 contour, got %d", len(contours))
	}
	// The square corners (100,100)..(900,900) must appear in the polyline.
	pts := contours[0]
	if len(pts) < 4 {
		t.Fatalf("expected >=4 points, got %d", len(pts))
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range pts {
		minX, maxX = math.Min(minX, p.X), math.Max(maxX, p.X)
		minY, maxY = math.Min(minY, p.Y), math.Max(maxY, p.Y)
	}
	if minX != 100 || minY != 100 || maxX != 900 || maxY != 900 {
		t.Errorf("bounds = (%v,%v)-(%v,%v), want (100,100)-(900,900)", minX, minY, maxX, maxY)
	}
}

func TestEmptyGlyphIsBlank(t *testing.T) {
	f, err := Parse(buildTestFont())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	contours, err := f.GlyphContours(0) // .notdef is empty in our test font
	if err != nil {
		t.Fatalf("GlyphContours(0): %v", err)
	}
	if len(contours) != 0 {
		t.Errorf("empty glyph should have no contours, got %d", len(contours))
	}
}

func TestMissingRuneReturnsZero(t *testing.T) {
	f, _ := Parse(buildTestFont())
	if gid := f.GlyphIndex('Z'); gid != 0 {
		t.Errorf("unmapped rune should be gid 0, got %d", gid)
	}
}
