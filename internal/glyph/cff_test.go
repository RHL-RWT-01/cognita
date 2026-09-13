package glyph

import (
	"math"
	"testing"
)

// t2 operand encoders for building test charstrings.
func t2small(v int) byte { return byte(v + 139) } // -107..107
func t2pos(v int) []byte { // 108..1131
	v -= 108
	return []byte{byte(247 + v/256), byte(v % 256)}
}
func t2neg(v int) []byte { // -1131..-108 (v is the magnitude)
	v -= 108
	return []byte{byte(251 + v/256), byte(v % 256)}
}

func runCS(t *testing.T, code []byte) [][]Point {
	t.Helper()
	c := &t2ctx{path: &Path{}, gbias: 107, lbias: 107}
	if err := c.run(code, 0); err != nil {
		t.Fatalf("charstring run: %v", err)
	}
	c.path.Close()
	return c.path.Contours()
}

func TestType2SquareOutline(t *testing.T) {
	var cs []byte
	// rmoveto 100 100
	cs = append(cs, t2small(100), t2small(100), 21)
	// rlineto 800 0
	cs = append(cs, t2pos(800)...)
	cs = append(cs, t2small(0), 5)
	// rlineto 0 800
	cs = append(cs, t2small(0))
	cs = append(cs, t2pos(800)...)
	cs = append(cs, 5)
	// rlineto -800 0
	cs = append(cs, t2neg(800)...)
	cs = append(cs, t2small(0), 5)
	// endchar
	cs = append(cs, 14)

	contours := runCS(t, cs)
	if len(contours) != 1 {
		t.Fatalf("expected 1 contour, got %d", len(contours))
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range contours[0] {
		minX, maxX = math.Min(minX, p.X), math.Max(maxX, p.X)
		minY, maxY = math.Min(minY, p.Y), math.Max(maxY, p.Y)
	}
	if minX != 100 || minY != 100 || maxX != 900 || maxY != 900 {
		t.Errorf("bounds (%v,%v)-(%v,%v), want (100,100)-(900,900)", minX, minY, maxX, maxY)
	}
	// The square should rasterize to a filled interior.
	img := Rasterize(scaleContours(contours, 0.02), 20, 20) // 1000u -> 20px
	if img.AlphaAt(10, 10).A == 0 {
		t.Error("square interior should be inked")
	}
}

func TestType2WidthOperandDiscarded(t *testing.T) {
	// rmoveto preceded by a width operand: 3 args (odd) -> first is width.
	var cs []byte
	cs = append(cs, t2small(50), t2small(100), t2small(100), 21) // width=50, dx=100, dy=100
	cs = append(cs, 14)
	c := &t2ctx{path: &Path{}, gbias: 107, lbias: 107}
	if err := c.run(cs, 0); err != nil {
		t.Fatalf("run: %v", err)
	}
	if c.x != 100 || c.y != 100 {
		t.Errorf("current point = (%v,%v), want (100,100) (width should be discarded)", c.x, c.y)
	}
}

func TestType2CurveProducesContour(t *testing.T) {
	// rmoveto 100 100 ; rrcurveto 0 100 100 0 100 -100 -> a curved path.
	var cs []byte
	cs = append(cs, t2small(100), t2small(100), 21)
	cs = append(cs, t2small(0), t2small(100), t2small(100), t2small(0), t2small(100), t2small(-100), 8)
	cs = append(cs, 14)
	contours := runCS(t, cs)
	if len(contours) != 1 || len(contours[0]) < 4 {
		t.Fatalf("expected a flattened curve contour, got %+v", contours)
	}
}

func TestReadIndexRoundTrip(t *testing.T) {
	// Build a 2-entry INDEX with offSize 1: entries "AB" and "CDE".
	data := []byte{
		0x00, 0x02, // count = 2
		0x01,             // offSize = 1
		0x01, 0x03, 0x06, // offsets: 1,3,6 (1-based)
		'A', 'B', 'C', 'D', 'E',
	}
	entries, next, err := readIndex(data, 0)
	if err != nil {
		t.Fatalf("readIndex: %v", err)
	}
	if len(entries) != 2 || string(entries[0]) != "AB" || string(entries[1]) != "CDE" {
		t.Fatalf("entries = %q", entries)
	}
	if next != len(data) {
		t.Errorf("next = %d, want %d", next, len(data))
	}
}

func TestParseDictOperands(t *testing.T) {
	// operand 391 (encoded via 247..250) then operator 17 (CharStrings).
	d := parseDict(append(t2posDict(391), 17))
	if got := dictInt(d, 17, -1); got != 391 {
		t.Errorf("CharStrings offset = %d, want 391", got)
	}
}

// t2posDict encodes a positive int for DICT (same 247-scheme as charstrings).
func t2posDict(v int) []byte {
	v -= 108
	return []byte{byte(247 + v/256), byte(v % 256)}
}

func scaleContours(cs [][]Point, s float64) [][]Point {
	out := make([][]Point, len(cs))
	for i, c := range cs {
		nc := make([]Point, len(c))
		for j, p := range c {
			nc[j] = Point{p.X * s, p.Y * s}
		}
		out[i] = nc
	}
	return out
}
