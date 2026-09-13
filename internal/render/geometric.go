package render

import (
	"image"

	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/ir"
)

// drawGeometric renders a page whose blocks carry bounding boxes (PDF,
// OCR'd documents) at their true positions.
func drawGeometric(p *ir.Page, s float64) *image.RGBA {
	img := newCanvas(int(p.Width*s), int(p.Height*s))
	for _, b := range p.Blocks {
		drawGeometricBlock(img, p, b, s, false)
	}
	return img
}

// drawGeometricGraphics renders only the non-text content of a page (images,
// table grids). It is the base layer of the high-fidelity path, over which
// positioned text runs are painted with the document's embedded fonts.
func drawGeometricGraphics(p *ir.Page, s float64) *image.RGBA {
	img := newCanvas(int(p.Width*s), int(p.Height*s))
	for _, b := range p.Blocks {
		drawGeometricBlock(img, p, b, s, true)
	}
	return img
}

// drawGeometricBlock draws one block. When skipText is set, text (block text
// and table cell text) is omitted so it can be drawn from positioned runs.
func drawGeometricBlock(img *image.RGBA, p *ir.Page, b *ir.Block, s float64, skipText bool) {
	if b.BBox != nil {
		rect := image.Rect(
			int(b.BBox.X*s), int(b.BBox.Y*s),
			int((b.BBox.X+b.BBox.W)*s), int((b.BBox.Y+b.BBox.H)*s),
		)
		switch b.Type {
		case ir.Image:
			drawImageBlock(img, p, b, rect)
		case ir.Table:
			drawGeometricTable(img, b, rect, s, skipText)
		default:
			if !skipText {
				drawGeometricText(img, b, rect, s)
			}
		}
	}
	for _, c := range b.Children {
		drawGeometricBlock(img, p, c, s, skipText)
	}
}

// drawGeometricText wraps the block's text into its box and draws it.
func drawGeometricText(img *image.RGBA, b *ir.Block, rect image.Rectangle, s float64) {
	if b.Text == "" {
		return
	}
	size := fontSize(b) * s
	cell := size / font.EmRows
	leading := size * 1.25
	col := blockColor(b.Type)
	bold := isBold(b)

	y := float64(rect.Min.Y)
	maxW := float64(rect.Dx())
	if maxW < size {
		maxW = size * 4
	}
	for _, line := range wrap(b.Text, cell, maxW) {
		// Allow one line of overshoot: wrapping with the preview font will
		// not match the original typesetting exactly.
		if y > float64(rect.Max.Y)+leading {
			break
		}
		font.DrawString(img, line, float64(rect.Min.X), y, cell, col, bold)
		y += leading
	}
}

// drawGeometricTable draws the grid and (unless skipText) cell text inside
// the table's box.
func drawGeometricTable(img *image.RGBA, b *ir.Block, rect image.Rectangle, s float64, skipText bool) {
	td := b.TableData
	if td == nil || len(td.Rows) == 0 {
		return
	}
	cols := 0
	for _, row := range td.Rows {
		if len(row.Cells) > cols {
			cols = len(row.Cells)
		}
	}
	if cols == 0 {
		return
	}
	rows := len(td.Rows)
	strokeRect(img, rect, colBorder)
	for r := 1; r < rows; r++ {
		y := rect.Min.Y + r*rect.Dy()/rows
		for x := rect.Min.X; x < rect.Max.X; x++ {
			setPx(img, x, y, colBorder)
		}
	}
	for c := 1; c < cols; c++ {
		x := rect.Min.X + c*rect.Dx()/cols
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			setPx(img, x, y, colBorder)
		}
	}
	if skipText {
		return
	}
	size := 9.0 * s
	cell := size / font.EmRows
	pad := int(3 * s)
	for ri, row := range td.Rows {
		for ci, tc := range row.Cells {
			if ci >= cols {
				break
			}
			x := rect.Min.X + ci*rect.Dx()/cols + pad
			y := rect.Min.Y + ri*rect.Dy()/rows + pad
			font.DrawString(img, firstLine(tc.CellText()), float64(x), float64(y), cell, colText, ri == 0)
		}
	}
}

func firstLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}
