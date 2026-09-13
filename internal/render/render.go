// Package render produces raster images of IR pages - one actual image per
// page of any document, regardless of source format.
//
// Scanned pages and uploaded images keep their original raster (stored as
// Page.Preview by the pipeline); this package returns it verbatim. Born-
// digital pages (PDF, DOCX) are drawn from the IR itself using the embedded
// bitmap font (internal/font): pages whose blocks carry geometry are drawn
// at their true positions, pages without geometry (DOCX) are typeset with a
// simple flow layout. The output is a faithful *preview* of structure and
// content - headings, paragraphs, lists, tables, embedded images - not a
// typographic facsimile.
package render

import (
	"bytes"
	"image"
	"image/color"
	"image/png"

	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/imaging"
	"github.com/cognita/cognita/internal/ir"
)

// Options tunes rendering.
type Options struct {
	// Scale is pixels per point (default 2 - a US-Letter page becomes
	// 1224×1584 px).
	Scale float64
	// Fonts are the document's embedded font programs (ir.Document.Fonts).
	// When present, born-digital pages that carry positioned text runs are
	// rendered with these real typefaces instead of the bitmap font.
	Fonts []*ir.FontProgram
}

func (o Options) withDefaults() Options {
	if o.Scale <= 0 {
		o.Scale = 2
	}
	if o.Scale > 6 {
		o.Scale = 6 // headroom for high-DPI page viewers/zoom
	}
	return o
}

// Result is a rendered page image.
type Result struct {
	MIME string
	Data []byte // encoded image bytes
	// Image is the decoded form when rendering happened in-process; nil
	// when Data is the source's original raster returned verbatim.
	Image *image.RGBA
}

var (
	colBackground = color.RGBA{255, 255, 255, 255}
	colText       = color.RGBA{34, 34, 34, 255}
	colHeading    = color.RGBA{0, 0, 0, 255}
	colFurniture  = color.RGBA{150, 150, 150, 255}
	colBorder     = color.RGBA{120, 120, 120, 255}
	colCaption    = color.RGBA{90, 90, 90, 255}
)

// Page renders one IR page. When the page carries an original raster
// preview (scans, uploaded images) that raster is returned as-is;
// otherwise the page is drawn from its blocks.
func Page(p *ir.Page, opts Options) *Result {
	if p.Preview != nil && len(p.Preview.Data) > 0 {
		mime := p.Preview.MIME
		if mime == "" {
			mime = "application/octet-stream"
		}
		return &Result{MIME: mime, Data: p.Preview.Data}
	}
	opts = opts.withDefaults()
	// Draw at a supersampled scale and box-downsample for anti-aliasing:
	// the 1-bit bitmap font is otherwise jagged at final resolution.
	ss := supersample
	scale := opts.Scale * float64(ss)
	var img *image.RGBA
	switch {
	case hasGeometry(p) && len(p.TextRuns) > 0:
		if faces := buildFaces(opts.Fonts); len(faces) > 0 {
			img = drawFidelity(p, faces, scale)
		} else {
			img = drawGeometric(p, scale)
		}
	case hasGeometry(p):
		img = drawGeometric(p, scale)
	default:
		img = drawFlow(p, scale)
	}
	img = imaging.Downsample(img, ss)
	return &Result{MIME: "image/png", Image: img}
}

// supersample is the anti-aliasing oversampling factor for rendered pages.
const supersample = 2

// Encode returns the page image as encoded bytes plus MIME type: original
// raster bytes verbatim, or the in-process rendering as PNG.
func (r *Result) Encode() ([]byte, string, error) {
	if r.Image == nil {
		return r.Data, r.MIME, nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, r.Image); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}

// hasGeometry reports whether enough blocks carry bounding boxes to draw
// the page at true positions.
func hasGeometry(p *ir.Page) bool {
	if p.Width <= 0 || p.Height <= 0 {
		return false
	}
	with, total := 0, 0
	for _, b := range p.Blocks {
		total++
		if b.BBox != nil {
			with++
		}
	}
	return total > 0 && with*2 >= total
}

func newCanvas(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 255, 255, 255, 255
	}
	return img
}

// blockColor picks the ink color for a block type.
func blockColor(t ir.BlockType) color.RGBA {
	switch t {
	case ir.Heading:
		return colHeading
	case ir.Header, ir.Footer, ir.PageNumber:
		return colFurniture
	case ir.Caption:
		return colCaption
	default:
		return colText
	}
}

// fontSize returns a block's font size in points, with sensible defaults
// by type when styling is absent.
func fontSize(b *ir.Block) float64 {
	if b.Style != nil && b.Style.FontSize > 0 {
		return b.Style.FontSize
	}
	switch b.Type {
	case ir.Heading:
		switch {
		case b.Level <= 1:
			return 22
		case b.Level == 2:
			return 17
		default:
			return 14
		}
	case ir.Caption, ir.Footer, ir.Header, ir.PageNumber:
		return 9
	default:
		return 11
	}
}

func isBold(b *ir.Block) bool {
	if b.Type == ir.Heading {
		return true
	}
	return b.Style != nil && b.Style.Bold
}

// wrap splits text into lines that fit maxPx at the given cell size.
func wrap(text string, cell, maxPx float64) []string {
	var lines []string
	for _, hard := range splitLines(text) {
		words := splitWords(hard)
		cur := ""
		curW := 0.0
		for _, w := range words {
			ww := float64(font.MeasureString(w)) * cell
			spaceW := float64(font.Advance(' ')) * cell
			next := curW
			if cur != "" {
				next += spaceW
			}
			if cur != "" && next+ww > maxPx {
				lines = append(lines, cur)
				cur, curW = w, ww
				continue
			}
			if cur != "" {
				cur += " "
				curW = next
			}
			cur += w
			curW += ww
		}
		lines = append(lines, cur)
	}
	return lines
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func splitWords(s string) []string {
	var out []string
	start := -1
	for i, r := range s {
		if r == ' ' || r == '\t' {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}

// imageBytes resolves an Image block's payload: collected documents hold
// the bytes in Page.Images (via ImageRef); pre-collection documents carry
// them on the block itself.
func imageBytes(p *ir.Page, b *ir.Block) []byte {
	if b.ImageData != nil && len(b.ImageData.Data) > 0 {
		return b.ImageData.Data
	}
	if b.ImageRef != "" && p != nil {
		if im := p.ImageByRef(b.ImageRef); im != nil {
			return im.Data
		}
	}
	return nil
}

// drawImageBlock decodes and places an embedded image; on decode failure
// it draws a placeholder frame.
func drawImageBlock(img *image.RGBA, p *ir.Page, b *ir.Block, rect image.Rectangle) {
	if data := imageBytes(p, b); len(data) > 0 {
		if decoded, err := imaging.Decode(data); err == nil {
			imaging.DrawScaled(img, rect, decoded)
			return
		}
	}
	strokeRect(img, rect, colBorder)
	drawDiagonal(img, rect, colBorder)
}

func strokeRect(img *image.RGBA, r image.Rectangle, col color.RGBA) {
	for x := r.Min.X; x < r.Max.X; x++ {
		setPx(img, x, r.Min.Y, col)
		setPx(img, x, r.Max.Y-1, col)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		setPx(img, r.Min.X, y, col)
		setPx(img, r.Max.X-1, y, col)
	}
}

func drawDiagonal(img *image.RGBA, r image.Rectangle, col color.RGBA) {
	dx, dy := r.Dx(), r.Dy()
	steps := max(dx, dy)
	for i := 0; i <= steps; i++ {
		setPx(img, r.Min.X+i*dx/max(steps, 1), r.Min.Y+i*dy/max(steps, 1), col)
	}
}

func setPx(img *image.RGBA, x, y int, col color.RGBA) {
	if (image.Point{x, y}).In(img.Bounds()) {
		img.SetRGBA(x, y, col)
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
