package layout

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"

	"cognita/internal/glyph"
	"cognita/internal/ir"
	"cognita/internal/primitive"
)

// vector.go recovers vector graphics (charts, diagrams, logos) that the PDF
// parser captured as primitive.Path. Nearby paths are clustered into figure
// regions, each rasterized into a PNG through the pure-Go glyph rasterizer and
// emitted as an Image block, so a recovered graphic flows through the same
// pipeline as any embedded raster: placed in reading order, exported, shown in
// the UI, and redrawn.

const (
	vectorClusterGap = 6.0    // pt: paths closer than this merge into one figure
	vectorMinSize    = 8.0    // pt: ignore figures smaller than this
	vectorRenderPx   = 1600.0 // cap on a figure's rendered pixel dimension
)

// addVectorFigures inserts recovered vector graphics into each page's blocks by
// position. Called after structural analysis so figures slot into reading order.
func addVectorFigures(doc *ir.Document, pd *primitive.Document) {
	for i, p := range pd.Pages {
		figs := vectorFigureBlocks(p)
		if len(figs) > 0 {
			doc.Pages[i].Blocks = mergeByY(doc.Pages[i].Blocks, figs)
		}
	}
}

// vectorFigureBlocks clusters a page's vector paths and rasterizes each cluster
// into an Image block.
func vectorFigureBlocks(p *primitive.Page) []*ir.Block {
	if len(p.Paths) == 0 {
		return nil
	}
	var blocks []*ir.Block
	for _, c := range clusterPaths(p.Paths) {
		x0, y0, x1, y1 := c.bounds[0], c.bounds[1], c.bounds[2], c.bounds[3]
		w, h := x1-x0, y1-y0
		if w < vectorMinSize || h < vectorMinSize {
			continue
		}
		// A path covering almost the whole page is a background, not a figure.
		if p.Width > 0 && p.Height > 0 && w > 0.92*p.Width && h > 0.92*p.Height {
			continue
		}
		data, pxW, pxH := rasterizeCluster(c.paths, x0, y0, w, h)
		if data == nil {
			continue
		}
		blocks = append(blocks, &ir.Block{
			Type:       ir.Image,
			BBox:       &ir.BBox{X: x0, Y: y0, W: w, H: h},
			Confidence: 0.7,
			Metadata:   map[string]any{"source": "inferred", "graphic": "vector"},
			ImageData: &ir.ImageData{
				Name:   "vector-graphic",
				MIME:   "image/png",
				Width:  pxW,
				Height: pxH,
				Data:   data,
			},
		})
	}
	return blocks
}

type pathCluster struct {
	paths  []primitive.Path
	bounds [4]float64 // x0, y0, x1, y1
}

// clusterPaths groups paths whose bounding boxes lie within vectorClusterGap of
// one another (union-find), so the strokes and fills of one graphic merge into
// a single figure.
func clusterPaths(paths []primitive.Path) []pathCluster {
	n := len(paths)
	bb := make([][4]float64, n)
	for i, p := range paths {
		bb[i] = pathBounds(p)
	}
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(a int) int {
		for parent[a] != a {
			parent[a] = parent[parent[a]]
			a = parent[a]
		}
		return a
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if boxesNear(bb[i], bb[j], vectorClusterGap) {
				parent[find(i)] = find(j)
			}
		}
	}
	groups := map[int]*pathCluster{}
	var order []int
	for i := 0; i < n; i++ {
		r := find(i)
		g := groups[r]
		if g == nil {
			g = &pathCluster{bounds: bb[i]}
			groups[r] = g
			order = append(order, r)
		}
		g.paths = append(g.paths, paths[i])
		g.bounds = unionBox(g.bounds, bb[i])
	}
	out := make([]pathCluster, 0, len(order))
	for _, r := range order {
		out = append(out, *groups[r])
	}
	return out
}

func pathBounds(p primitive.Path) [4]float64 {
	x0, y0 := math.Inf(1), math.Inf(1)
	x1, y1 := math.Inf(-1), math.Inf(-1)
	for _, sp := range p.Subpaths {
		for _, pt := range sp {
			x0, y0 = math.Min(x0, pt.X), math.Min(y0, pt.Y)
			x1, y1 = math.Max(x1, pt.X), math.Max(y1, pt.Y)
		}
	}
	return [4]float64{x0, y0, x1, y1}
}

func unionBox(a, b [4]float64) [4]float64 {
	return [4]float64{math.Min(a[0], b[0]), math.Min(a[1], b[1]), math.Max(a[2], b[2]), math.Max(a[3], b[3])}
}

func boxesNear(a, b [4]float64, gap float64) bool {
	return a[0]-gap <= b[2] && b[0]-gap <= a[2] && a[1]-gap <= b[3] && b[1]-gap <= a[3]
}

// rasterizeCluster draws a cluster's paths into a transparent PNG sized to the
// cluster bounds. Returns the PNG bytes and pixel dimensions.
func rasterizeCluster(paths []primitive.Path, ox, oy, w, h float64) ([]byte, int, int) {
	scale := 2.0
	if w*scale > vectorRenderPx {
		scale = vectorRenderPx / w
	}
	if h*scale > vectorRenderPx {
		scale = math.Min(scale, vectorRenderPx/h)
	}
	if scale < 0.5 {
		scale = 0.5
	}
	pxW := int(math.Ceil(w * scale))
	pxH := int(math.Ceil(h * scale))
	if pxW < 1 || pxH < 1 {
		return nil, 0, 0
	}
	img := image.NewRGBA(image.Rect(0, 0, pxW, pxH))

	local := func(p primitive.Point) glyph.Point {
		return glyph.Point{X: (p.X - ox) * scale, Y: (p.Y - oy) * scale}
	}
	for _, p := range paths {
		if p.Fill {
			contours := make([][]glyph.Point, 0, len(p.Subpaths))
			for _, sp := range p.Subpaths {
				c := make([]glyph.Point, len(sp))
				for i, pt := range sp {
					c[i] = local(pt)
				}
				contours = append(contours, c)
			}
			mask := glyph.Rasterize(contours, pxW, pxH)
			compositeMask(img, mask, parseHex(p.FillColor, color.RGBA{0, 0, 0, 255}))
		}
		if p.Stroke {
			col := parseHex(p.StrokeColor, color.RGBA{0, 0, 0, 255})
			bw := int(math.Round(p.Width * scale))
			if bw < 1 {
				bw = 1
			}
			for _, sp := range p.Subpaths {
				for i := 1; i < len(sp); i++ {
					a, b := local(sp[i-1]), local(sp[i])
					drawThickLine(img, int(a.X), int(a.Y), int(b.X), int(b.Y), bw, col)
				}
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0
	}
	return buf.Bytes(), pxW, pxH
}

// compositeMask alpha-composites a single color through an anti-aliased mask.
func compositeMask(img *image.RGBA, mask *image.Alpha, col color.RGBA) {
	if mask == nil {
		return
	}
	b := img.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			a := mask.AlphaAt(x, y).A
			if a == 0 {
				continue
			}
			blendPx(img, x, y, col, a)
		}
	}
}

// drawThickLine draws a line with a square brush of side bw.
func drawThickLine(img *image.RGBA, x0, y0, x1, y1, bw int, col color.RGBA) {
	dx := abs(x1 - x0)
	dy := -abs(y1 - y0)
	sx, sy := 1, 1
	if x0 > x1 {
		sx = -1
	}
	if y0 > y1 {
		sy = -1
	}
	err := dx + dy
	r := bw / 2
	for {
		for yy := -r; yy <= r; yy++ {
			for xx := -r; xx <= r; xx++ {
				blendPx(img, x0+xx, y0+yy, col, 255)
			}
		}
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func blendPx(img *image.RGBA, x, y int, col color.RGBA, a uint8) {
	b := img.Bounds()
	if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
		return
	}
	i := img.PixOffset(x, y)
	af := float64(a) / 255
	dst := img.Pix[i : i+4 : i+4]
	dst[0] = uint8(float64(col.R)*af + float64(dst[0])*(1-af))
	dst[1] = uint8(float64(col.G)*af + float64(dst[1])*(1-af))
	dst[2] = uint8(float64(col.B)*af + float64(dst[2])*(1-af))
	if na := uint8(255*af + float64(dst[3])*(1-af)); na > dst[3] {
		dst[3] = na
	}
}

// parseHex parses "#rrggbb" into an opaque color, or returns def.
func parseHex(hex string, def color.RGBA) color.RGBA {
	if len(hex) != 7 || hex[0] != '#' {
		return def
	}
	v := func(a, b byte) uint8 {
		hexNyb := func(c byte) int {
			switch {
			case c >= '0' && c <= '9':
				return int(c - '0')
			case c >= 'a' && c <= 'f':
				return int(c-'a') + 10
			case c >= 'A' && c <= 'F':
				return int(c-'A') + 10
			}
			return 0
		}
		return uint8(hexNyb(a)*16 + hexNyb(b))
	}
	return color.RGBA{v(hex[1], hex[2]), v(hex[3], hex[4]), v(hex[5], hex[6]), 255}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
