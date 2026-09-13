package glyph

import "testing"

func TestRasterizeSquareFullCoverage(t *testing.T) {
	// A 10×10 square from (2,2) to (8,8): interior pixels fully covered,
	// outside pixels empty.
	sq := [][]Point{{{2, 2}, {8, 2}, {8, 8}, {2, 8}}}
	img := Rasterize(sq, 10, 10)

	if got := img.AlphaAt(5, 5).A; got != 255 {
		t.Errorf("interior should be opaque, got %d", got)
	}
	if got := img.AlphaAt(0, 0).A; got != 0 {
		t.Errorf("outside should be empty, got %d", got)
	}
	// A pixel fully inside the [2,8) range on both axes.
	if got := img.AlphaAt(3, 6).A; got != 255 {
		t.Errorf("interior (3,6) should be opaque, got %d", got)
	}
}

func TestRasterizePartialCoverageAtEdge(t *testing.T) {
	// Square with a half-pixel right edge at x=5.5 → column 5 ~half covered.
	sq := [][]Point{{{1, 1}, {5.5, 1}, {5.5, 9}, {1, 9}}}
	img := Rasterize(sq, 10, 10)
	a := img.AlphaAt(5, 5).A
	if a < 100 || a > 160 {
		t.Errorf("half-covered edge pixel should be ~127, got %d", a)
	}
}

func TestRasterizeTriangleRoughlyHalf(t *testing.T) {
	// Right triangle filling half of a 20×20 box.
	tri := [][]Point{{{0, 0}, {20, 0}, {0, 20}}}
	img := Rasterize(tri, 20, 20)
	var sum int
	for _, p := range img.Pix {
		sum += int(p)
	}
	// Half of 400 px * 255 ≈ 51000; allow generous tolerance for AA.
	frac := float64(sum) / float64(400*255)
	if frac < 0.4 || frac > 0.6 {
		t.Errorf("triangle coverage fraction %.2f, expected ~0.5", frac)
	}
}

func TestPathQuadProducesContour(t *testing.T) {
	var p Path
	p.MoveTo(Point{0, 0})
	p.QuadTo(Point{10, 20}, Point{20, 0})
	p.Close()
	cs := p.Contours()
	if len(cs) != 1 || len(cs[0]) < 3 {
		t.Fatalf("expected a flattened contour, got %+v", cs)
	}
}

func TestHoleNonZeroWinding(t *testing.T) {
	// Outer CW square with an inner CCW square → the inner region is a hole
	// under the non-zero rule only if winding cancels. Here both wound same
	// direction would fill; opposite directions leave a hole.
	outer := []Point{{0, 0}, {20, 0}, {20, 20}, {0, 20}} // CW-ish
	inner := []Point{{6, 6}, {6, 14}, {14, 14}, {14, 6}} // reverse order (opposite winding)
	img := Rasterize([][]Point{outer, inner}, 20, 20)
	if got := img.AlphaAt(10, 10).A; got != 0 {
		t.Errorf("hole center should be empty, got %d", got)
	}
	if got := img.AlphaAt(2, 10).A; got != 255 {
		t.Errorf("ring should be filled, got %d", got)
	}
}
