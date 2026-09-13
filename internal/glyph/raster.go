// Package glyph is the foundation of Cognita's pure-Go font renderer: a vector
// path builder and an anti-aliased outline rasterizer. It has no third-party
// dependencies (standard library only), preserving the engine's zero-dependency
// posture — the goal is to render embedded document fonts faithfully so page
// previews reconstruct the original, not a bitmap approximation.
//
// This first increment provides the rasterizer core (path → anti-aliased alpha
// mask). Glyph-outline extraction from embedded TrueType/CFF programs and
// per-glyph page layout build on top of it.
package glyph

import (
	"image"
	"math"
)

// Point is a coordinate in the rasterizer's pixel space (Y grows downward).
type Point struct{ X, Y float64 }

// Path accumulates contours from move/line/quad/cubic segments, flattening
// curves to polylines. It mirrors the primitives glyph programs emit.
type Path struct {
	contours [][]Point
	cur      []Point
	start    Point
}

// MoveTo begins a new contour at pt.
func (p *Path) MoveTo(pt Point) {
	p.flush()
	p.start = pt
	p.cur = []Point{pt}
}

// LineTo adds a straight segment to pt.
func (p *Path) LineTo(pt Point) {
	if p.cur == nil {
		p.MoveTo(pt)
		return
	}
	p.cur = append(p.cur, pt)
}

// QuadTo adds a quadratic Bézier from the current point via control c to pt.
func (p *Path) QuadTo(c, pt Point) {
	if p.cur == nil {
		p.MoveTo(pt)
		return
	}
	p0 := p.cur[len(p.cur)-1]
	n := quadSteps(p0, c, pt)
	for i := 1; i <= n; i++ {
		t := float64(i) / float64(n)
		mt := 1 - t
		p.cur = append(p.cur, Point{
			X: mt*mt*p0.X + 2*mt*t*c.X + t*t*pt.X,
			Y: mt*mt*p0.Y + 2*mt*t*c.Y + t*t*pt.Y,
		})
	}
}

// CubicTo adds a cubic Bézier (for CFF/Type2 outlines) via controls c1,c2 to pt.
func (p *Path) CubicTo(c1, c2, pt Point) {
	if p.cur == nil {
		p.MoveTo(pt)
		return
	}
	p0 := p.cur[len(p.cur)-1]
	n := cubicSteps(p0, c1, c2, pt)
	for i := 1; i <= n; i++ {
		t := float64(i) / float64(n)
		mt := 1 - t
		a, b, cc, d := mt*mt*mt, 3*mt*mt*t, 3*mt*t*t, t*t*t
		p.cur = append(p.cur, Point{
			X: a*p0.X + b*c1.X + cc*c2.X + d*pt.X,
			Y: a*p0.Y + b*c1.Y + cc*c2.Y + d*pt.Y,
		})
	}
}

// Close finishes the current contour (it is implicitly closed by Rasterize).
func (p *Path) Close() { p.flush() }

func (p *Path) flush() {
	if len(p.cur) >= 2 {
		p.contours = append(p.contours, p.cur)
	}
	p.cur = nil
}

// Contours returns all completed contours as polylines.
func (p *Path) Contours() [][]Point {
	p.flush()
	return p.contours
}

func quadSteps(p0, c, p1 Point) int {
	d := dist(p0, c) + dist(c, p1)
	n := int(d / 3)
	if n < 2 {
		n = 2
	}
	if n > 64 {
		n = 64
	}
	return n
}

func cubicSteps(p0, c1, c2, p1 Point) int {
	d := dist(p0, c1) + dist(c1, c2) + dist(c2, p1)
	n := int(d / 3)
	if n < 3 {
		n = 3
	}
	if n > 96 {
		n = 96
	}
	return n
}

func dist(a, b Point) float64 { return math.Hypot(a.X-b.X, a.Y-b.Y) }

type rasterEdge struct {
	ymin, ymax float64
	x, dxdy    float64 // x at ymin, and dx/dy
	dir        int     // winding direction
}

// Rasterize fills the contours into a w×h anti-aliased alpha mask using the
// non-zero winding rule. Contours are treated as closed. Anti-aliasing uses
// vertical supersampling with analytic horizontal coverage.
func Rasterize(contours [][]Point, w, h int) *image.Alpha {
	img := image.NewAlpha(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return img
	}
	var edges []rasterEdge
	for _, c := range contours {
		n := len(c)
		if n < 2 {
			continue
		}
		for i := 0; i < n; i++ {
			a, b := c[i], c[(i+1)%n]
			if a.Y == b.Y {
				continue
			}
			dir := 1
			if a.Y > b.Y {
				a, b = b, a
				dir = -1
			}
			edges = append(edges, rasterEdge{ymin: a.Y, ymax: b.Y, x: a.X, dxdy: (b.X - a.X) / (b.Y - a.Y), dir: dir})
		}
	}
	if len(edges) == 0 {
		return img
	}

	const ss = 4 // vertical samples per pixel row
	cov := make([]float64, w*h)
	xs := make([]struct {
		x   float64
		dir int
	}, 0, 16)
	for py := 0; py < h; py++ {
		for s := 0; s < ss; s++ {
			y := float64(py) + (float64(s)+0.5)/ss
			xs = xs[:0]
			for _, e := range edges {
				if y >= e.ymin && y < e.ymax {
					xs = append(xs, struct {
						x   float64
						dir int
					}{e.x + (y-e.ymin)*e.dxdy, e.dir})
				}
			}
			if len(xs) < 2 {
				continue
			}
			sortCrossings(xs)
			wind := 0
			row := cov[py*w : py*w+w]
			for i := 0; i < len(xs)-1; i++ {
				wind += xs[i].dir
				if wind != 0 {
					addSpan(row, xs[i].x, xs[i+1].x, 1.0/ss, w)
				}
			}
		}
	}
	for i, c := range cov {
		if c <= 0 {
			continue
		}
		if c > 1 {
			c = 1
		}
		img.Pix[i] = uint8(c*255 + 0.5)
	}
	return img
}

// addSpan adds `weight` coverage across [xa,xb) into one pixel row, with
// fractional coverage at the partially-covered end pixels.
func addSpan(row []float64, xa, xb, weight float64, w int) {
	if xb <= xa {
		return
	}
	if xa < 0 {
		xa = 0
	}
	if xb > float64(w) {
		xb = float64(w)
	}
	ix0 := int(math.Floor(xa))
	ix1 := int(math.Ceil(xb))
	for px := ix0; px < ix1 && px < w; px++ {
		if px < 0 {
			continue
		}
		l := math.Max(xa, float64(px))
		r := math.Min(xb, float64(px+1))
		if r > l {
			row[px] += (r - l) * weight
		}
	}
}

func sortCrossings(xs []struct {
	x   float64
	dir int
}) {
	// Small slices (glyph scanlines): insertion sort by x.
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j].x < xs[j-1].x; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}
