package pdf

import (
	"math"

	"cognita/internal/primitive"
)

// Vector path capture for graphics recovery.
//
// Alongside the decoration/rule tracking in content.go, the interpreter builds
// the full current path (subpaths of user-space points, Béziers flattened) so
// genuine vector art - charts, diagrams, logos - can be recovered instead of
// discarded. Axis-aligned rectangles and horizontal/vertical lines stay purely
// in the Rule/VRule channels; only paths with a curve or a diagonal segment are
// emitted as primitive.Path.

const cubicFlattenSteps = 16

// pathMoveTo starts a new subpath at the given user-space point.
func (in *interpreter) pathMoveTo(x, y float64) {
	in.curSub = append(in.curSub, []primitive.Point{{X: x, Y: y}})
	in.curX, in.curY = x, y
}

// pathLineTo extends the current subpath with a straight segment, marking the
// path as art when the segment is neither horizontal nor vertical.
func (in *interpreter) pathLineTo(x, y float64) {
	if math.Abs(x-in.curX) > 0.05 && math.Abs(y-in.curY) > 0.05 {
		in.hasDiag = true
	}
	in.appendPoint(primitive.Point{X: x, Y: y})
	in.curX, in.curY = x, y
}

// pathCurveTo flattens a cubic Bézier from the current point into the subpath.
func (in *interpreter) pathCurveTo(x1, y1, x2, y2, x3, y3 float64) {
	p0 := primitive.Point{X: in.curX, Y: in.curY}
	c1 := primitive.Point{X: x1, Y: y1}
	c2 := primitive.Point{X: x2, Y: y2}
	p1 := primitive.Point{X: x3, Y: y3}
	for i := 1; i <= cubicFlattenSteps; i++ {
		t := float64(i) / cubicFlattenSteps
		in.appendPoint(cubicAt(p0, c1, c2, p1, t))
	}
	in.hasCurve = true
	in.curX, in.curY = x3, y3
}

// pathRect adds an axis-aligned rectangle subpath.
func (in *interpreter) pathRect(x, y, w, h float64) {
	in.curSub = append(in.curSub, []primitive.Point{
		{X: x, Y: y}, {X: x + w, Y: y}, {X: x + w, Y: y + h}, {X: x, Y: y + h}, {X: x, Y: y},
	})
	in.curX, in.curY = x, y
}

// pathClose closes the current subpath back to its start.
func (in *interpreter) pathClose() {
	if n := len(in.curSub); n > 0 && len(in.curSub[n-1]) > 0 {
		in.curSub[n-1] = append(in.curSub[n-1], in.curSub[n-1][0])
	}
}

// appendPoint adds a point to the current subpath, starting one if needed.
func (in *interpreter) appendPoint(p primitive.Point) {
	if len(in.curSub) == 0 {
		in.curSub = append(in.curSub, []primitive.Point{{X: in.curX, Y: in.curY}})
	}
	n := len(in.curSub) - 1
	in.curSub[n] = append(in.curSub[n], p)
}

// clearPath resets all path state after a painting or no-op operator.
func (in *interpreter) clearPath() {
	in.pathRects = in.pathRects[:0]
	in.pathSegs = in.pathSegs[:0]
	in.curSub = nil
	in.hasCurve = false
	in.hasDiag = false
}

// devicePt maps a user-space point through the CTM into primitive (top-left
// origin) device space.
func (in *interpreter) devicePt(x, y float64) primitive.Point {
	ux, uy := in.gs.ctm.apply(x, y)
	dx, dy := in.deviceXY(ux, uy)
	return primitive.Point{X: dx, Y: dy}
}

// deviceLineWidth is the stroke width in device units (0 => 1px hairline).
func (in *interpreter) deviceLineWidth() float64 {
	s := math.Hypot(in.gs.ctm[0], in.gs.ctm[1])
	w := in.gs.lineWidth * s
	if w <= 0 {
		return 1
	}
	return w
}

// emitRectGrid decomposes a stroked user-space rectangle into its four
// axis-aligned edges as Rules (top/bottom) and VRules (left/right), so table
// cell borders drawn as rectangles become grid lines.
func (in *interpreter) emitRectGrid(r [4]float64) {
	x0, y0, x1, y1 := in.deviceRect(r[0], r[1], r[2], r[3])
	w, h := x1-x0, y1-y0
	if w < 4 || h < 4 {
		return
	}
	lw := in.deviceLineWidth()
	col := in.gs.strokeColor
	in.rules = append(in.rules,
		primitive.Rule{X: x0, Y: y0 - lw/2, W: w, H: lw, Color: col},
		primitive.Rule{X: x0, Y: y1 - lw/2, W: w, H: lw, Color: col})
	in.vrules = append(in.vrules,
		primitive.VRule{X: x0 - lw/2, Y: y0, W: lw, H: h, Color: col},
		primitive.VRule{X: x1 - lw/2, Y: y0, W: lw, H: h, Color: col})
}

// captureVector emits the current path as recovered vector art when it is
// genuine graphics (has a curve or a diagonal segment) rather than an
// axis-aligned rule or box already captured as a decoration.
func (in *interpreter) captureVector(fill, stroke bool) {
	if !in.hasCurve && !in.hasDiag {
		return
	}
	var subs [][]primitive.Point
	total := 0
	for _, sp := range in.curSub {
		if len(sp) < 2 {
			continue
		}
		out := make([]primitive.Point, len(sp))
		for i, p := range sp {
			out[i] = in.devicePt(p.X, p.Y)
		}
		subs = append(subs, out)
		total += len(out)
	}
	if total < 2 {
		return
	}
	in.paths = append(in.paths, primitive.Path{
		Subpaths:    subs,
		Fill:        fill,
		Stroke:      stroke,
		FillColor:   in.gs.fillColor,
		StrokeColor: in.gs.strokeColor,
		Width:       in.deviceLineWidth(),
	})
}

// cubicAt evaluates a cubic Bézier at parameter t.
func cubicAt(p0, c1, c2, p1 primitive.Point, t float64) primitive.Point {
	u := 1 - t
	a := u * u * u
	b := 3 * u * u * t
	c := 3 * u * t * t
	d := t * t * t
	return primitive.Point{
		X: a*p0.X + b*c1.X + c*c2.X + d*p1.X,
		Y: a*p0.Y + b*c1.Y + c*c2.Y + d*p1.Y,
	}
}
