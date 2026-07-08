// Package imaging provides the pure-Go raster operations the OCR pipeline
// needs: decoding, grayscale conversion, Otsu binarization, deskewing and
// connected-component analysis. It has no dependencies beyond the standard
// library and knows nothing about OCR itself - it is reusable by any stage
// that works on page images.
package imaging

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"  // register decoder
	_ "image/jpeg" // register decoder
	_ "image/png"  // register decoder
	"math"
)

// Decode decodes PNG, JPEG or GIF bytes.
func Decode(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("imaging: decode: %w", err)
	}
	return img, nil
}

// Gray converts any image to 8-bit grayscale.
func Gray(src image.Image) *image.Gray {
	if g, ok := src.(*image.Gray); ok {
		return g
	}
	b := src.Bounds()
	dst := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := src.At(x, y).RGBA()
			// Rec. 601 luma.
			lum := (299*r + 587*g + 114*bl) / 1000
			dst.Pix[(y-b.Min.Y)*dst.Stride+(x-b.Min.X)] = uint8(lum >> 8)
		}
	}
	return dst
}

// Bitmap is a binary image: true = ink (foreground).
type Bitmap struct {
	W, H int
	Pix  []bool // row-major
}

func NewBitmap(w, h int) *Bitmap {
	return &Bitmap{W: w, H: h, Pix: make([]bool, w*h)}
}

func (b *Bitmap) At(x, y int) bool {
	if x < 0 || y < 0 || x >= b.W || y >= b.H {
		return false
	}
	return b.Pix[y*b.W+x]
}

func (b *Bitmap) Set(x, y int, v bool) {
	if x >= 0 && y >= 0 && x < b.W && y < b.H {
		b.Pix[y*b.W+x] = v
	}
}

// Binarize thresholds a grayscale image with Otsu's method. Ink is the
// darker class; images with light text on dark ground are inverted
// automatically (ink must be the minority class on a document).
func Binarize(g *image.Gray) *Bitmap {
	var hist [256]int
	w, h := g.Bounds().Dx(), g.Bounds().Dy()
	for _, p := range g.Pix[:w*h] {
		hist[p]++
	}
	threshold := otsu(hist[:], w*h)

	bm := NewBitmap(w, h)
	ink := 0
	for y := 0; y < h; y++ {
		row := g.Pix[y*g.Stride : y*g.Stride+w]
		for x, p := range row {
			v := p <= threshold
			if v {
				ink++
			}
			bm.Pix[y*w+x] = v
		}
	}
	if ink > w*h/2 {
		for i := range bm.Pix {
			bm.Pix[i] = !bm.Pix[i]
		}
	}
	return bm
}

// otsu finds the threshold maximizing between-class variance.
func otsu(hist []int, total int) uint8 {
	if total == 0 {
		return 128
	}
	var sum float64
	for i, c := range hist {
		sum += float64(i) * float64(c)
	}
	var sumB, wB float64
	var best float64
	var bestT uint8 = 128
	for t := 0; t < 256; t++ {
		wB += float64(hist[t])
		if wB == 0 {
			continue
		}
		wF := float64(total) - wB
		if wF == 0 {
			break
		}
		sumB += float64(t) * float64(hist[t])
		mB := sumB / wB
		mF := (sum - sumB) / wF
		between := wB * wF * (mB - mF) * (mB - mF)
		if between > best {
			best = between
			bestT = uint8(t)
		}
	}
	return bestT
}

// Deskew estimates the dominant text skew in ±maxDeg degrees (projection
// profile search) and returns a corrected copy plus the detected angle
// (the shear that realigned the rows). It returns the input unchanged when
// the detected angle is below 0.2°.
func Deskew(bm *Bitmap, maxDeg float64) (*Bitmap, float64) {
	best, bestScore := 0.0, projectionScore(bm, 0)
	for a := -maxDeg; a <= maxDeg+1e-9; a += 0.25 {
		if a == 0 {
			continue
		}
		if s := projectionScore(bm, a); s > bestScore {
			best, bestScore = a, s
		}
	}
	if math.Abs(best) < 0.2 {
		return bm, 0
	}
	return Rotate(bm, best), best
}

// projectionScore measures how sharply ink concentrates into rows when the
// image is sheared by angle deg (variance of the row histogram).
func projectionScore(bm *Bitmap, deg float64) float64 {
	tan := math.Tan(deg * math.Pi / 180)
	rows := make([]int, bm.H+1)
	// Sample a grid, not every pixel: enough signal at 1/4 resolution.
	for y := 0; y < bm.H; y += 2 {
		for x := 0; x < bm.W; x += 2 {
			if bm.Pix[y*bm.W+x] {
				ry := y + int(float64(x)*tan)
				if ry >= 0 && ry < len(rows) {
					rows[ry]++
				}
			}
		}
	}
	var mean float64
	for _, c := range rows {
		mean += float64(c)
	}
	mean /= float64(len(rows))
	var v float64
	for _, c := range rows {
		d := float64(c) - mean
		v += d * d
	}
	return v
}

// Rotate rotates the bitmap by deg degrees around its center (nearest
// neighbor), keeping the original dimensions.
func Rotate(bm *Bitmap, deg float64) *Bitmap {
	rad := deg * math.Pi / 180
	sin, cos := math.Sin(rad), math.Cos(rad)
	cx, cy := float64(bm.W)/2, float64(bm.H)/2
	out := NewBitmap(bm.W, bm.H)
	for y := 0; y < bm.H; y++ {
		for x := 0; x < bm.W; x++ {
			// Inverse mapping.
			dx, dy := float64(x)-cx, float64(y)-cy
			sx := int(cos*dx + sin*dy + cx)
			sy := int(-sin*dx + cos*dy + cy)
			if bm.At(sx, sy) {
				out.Pix[y*bm.W+x] = true
			}
		}
	}
	return out
}

// Box is a pixel-space bounding box (inclusive min, exclusive max).
type Box struct {
	X0, Y0, X1, Y1 int
}

func (b Box) W() int { return b.X1 - b.X0 }
func (b Box) H() int { return b.Y1 - b.Y0 }

func (b Box) union(o Box) Box {
	if o.X0 < b.X0 {
		b.X0 = o.X0
	}
	if o.Y0 < b.Y0 {
		b.Y0 = o.Y0
	}
	if o.X1 > b.X1 {
		b.X1 = o.X1
	}
	if o.Y1 > b.Y1 {
		b.Y1 = o.Y1
	}
	return b
}

// Component is a connected region of ink.
type Component struct {
	Box  Box
	Area int // ink pixel count
}

// Components labels 8-connected ink regions (iterative flood fill, so deep
// regions cannot overflow the stack). Regions smaller than minArea pixels
// are dropped as noise.
func Components(bm *Bitmap, minArea int) []Component {
	visited := make([]bool, len(bm.Pix))
	var out []Component
	var stack []int
	for start, ink := range bm.Pix {
		if !ink || visited[start] {
			continue
		}
		comp := Component{Box: Box{X0: bm.W, Y0: bm.H}}
		stack = append(stack[:0], start)
		visited[start] = true
		for len(stack) > 0 {
			idx := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := idx%bm.W, idx/bm.W
			comp.Area++
			comp.Box = comp.Box.union(Box{x, y, x + 1, y + 1})
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if nx < 0 || ny < 0 || nx >= bm.W || ny >= bm.H {
						continue
					}
					ni := ny*bm.W + nx
					if bm.Pix[ni] && !visited[ni] {
						visited[ni] = true
						stack = append(stack, ni)
					}
				}
			}
		}
		if comp.Area >= minArea {
			out = append(out, comp)
		}
	}
	return out
}

// Crop copies a box out of the bitmap.
func Crop(bm *Bitmap, b Box) *Bitmap {
	out := NewBitmap(b.W(), b.H())
	for y := 0; y < b.H(); y++ {
		for x := 0; x < b.W(); x++ {
			out.Pix[y*b.W()+x] = bm.At(b.X0+x, b.Y0+y)
		}
	}
	return out
}

// DrawScaled draws src into the dst rectangle (nearest neighbor), alpha-
// blending translucent sources over the existing canvas. It is the
// dependency-free scaler the page renderer uses to place embedded images
// (including masked cutouts with transparency) into previews.
func DrawScaled(dst *image.RGBA, dstRect image.Rectangle, src image.Image) {
	sb := src.Bounds()
	dw, dh := dstRect.Dx(), dstRect.Dy()
	if dw <= 0 || dh <= 0 || sb.Dx() == 0 || sb.Dy() == 0 {
		return
	}
	for y := 0; y < dh; y++ {
		sy := sb.Min.Y + y*sb.Dy()/dh
		for x := 0; x < dw; x++ {
			sx := sb.Min.X + x*sb.Dx()/dw
			px, py := dstRect.Min.X+x, dstRect.Min.Y+y
			if !(image.Point{px, py}).In(dst.Bounds()) {
				continue
			}
			sr, sg, sbl, sa := src.At(sx, sy).RGBA() // premultiplied, 16-bit
			switch sa {
			case 0:
				// fully transparent: leave the canvas untouched
			case 0xFFFF:
				o := dst.PixOffset(px, py)
				dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] =
					uint8(sr>>8), uint8(sg>>8), uint8(sbl>>8), 255
			default:
				o := dst.PixOffset(px, py)
				inv := 0xFFFF - sa
				dst.Pix[o] = uint8((sr + uint32(dst.Pix[o])*0x101*inv/0xFFFF) >> 8)
				dst.Pix[o+1] = uint8((sg + uint32(dst.Pix[o+1])*0x101*inv/0xFFFF) >> 8)
				dst.Pix[o+2] = uint8((sbl + uint32(dst.Pix[o+2])*0x101*inv/0xFFFF) >> 8)
				dst.Pix[o+3] = 255
			}
		}
	}
}

// Downsample shrinks an RGBA image by an integer factor using a box
// filter, averaging each factor×factor block. It is the dependency-free
// anti-aliasing step for rendered page previews: draw at N× scale, then
// downsample by N to get smooth edges.
func Downsample(src *image.RGBA, factor int) *image.RGBA {
	if factor <= 1 {
		return src
	}
	sb := src.Bounds()
	w, h := sb.Dx()/factor, sb.Dy()/factor
	if w <= 0 || h <= 0 {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	n := uint32(factor * factor)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a uint32
			for dy := 0; dy < factor; dy++ {
				row := (y*factor + dy) * src.Stride
				for dx := 0; dx < factor; dx++ {
					o := row + (x*factor+dx)*4
					r += uint32(src.Pix[o])
					g += uint32(src.Pix[o+1])
					b += uint32(src.Pix[o+2])
					a += uint32(src.Pix[o+3])
				}
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o] = uint8(r / n)
			dst.Pix[o+1] = uint8(g / n)
			dst.Pix[o+2] = uint8(b / n)
			dst.Pix[o+3] = uint8(a / n)
		}
	}
	return dst
}

// Upscale magnifies a bitmap by an integer factor (nearest neighbor).
func Upscale(bm *Bitmap, factor int) *Bitmap {
	if factor <= 1 {
		return bm
	}
	out := NewBitmap(bm.W*factor, bm.H*factor)
	for y := 0; y < out.H; y++ {
		for x := 0; x < out.W; x++ {
			out.Pix[y*out.W+x] = bm.Pix[(y/factor)*bm.W+(x/factor)]
		}
	}
	return out
}

// ScaleToGrid downsamples a bitmap onto a w×h density grid in [0,1]: the
// normalized glyph representation used for template matching.
func ScaleToGrid(bm *Bitmap, w, h int) []float64 {
	grid := make([]float64, w*h)
	if bm.W == 0 || bm.H == 0 {
		return grid
	}
	for gy := 0; gy < h; gy++ {
		y0 := gy * bm.H / h
		y1 := (gy + 1) * bm.H / h
		if y1 == y0 {
			y1 = y0 + 1
		}
		for gx := 0; gx < w; gx++ {
			x0 := gx * bm.W / w
			x1 := (gx + 1) * bm.W / w
			if x1 == x0 {
				x1 = x0 + 1
			}
			ink, n := 0, 0
			for y := y0; y < y1 && y < bm.H; y++ {
				for x := x0; x < x1 && x < bm.W; x++ {
					n++
					if bm.Pix[y*bm.W+x] {
						ink++
					}
				}
			}
			if n > 0 {
				grid[gy*w+gx] = float64(ink) / float64(n)
			}
		}
	}
	return grid
}
