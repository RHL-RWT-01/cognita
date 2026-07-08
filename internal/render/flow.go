package render

import (
	"fmt"
	"image"

	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/ir"
)

// Flow layout constants, in points.
const (
	flowPageW  = 612.0
	flowPageH  = 792.0
	flowMargin = 60.0
)

// drawFlow typesets a page whose blocks have no geometry (DOCX): blocks
// flow top to bottom with wrapping, indentation and simple table grids.
// The canvas grows beyond one nominal page height when content requires it.
func drawFlow(p *ir.Page, s float64) *image.RGBA {
	f := &flow{s: s, y: flowMargin, page: p}
	for _, b := range p.Blocks {
		f.block(b, 0)
	}
	height := f.y + flowMargin
	if height < flowPageH {
		height = flowPageH
	}
	img := newCanvas(int(flowPageW*s), int(height*s))
	for _, op := range f.ops {
		op(img)
	}
	return img
}

// flow accumulates draw operations while advancing a y cursor (in points).
type flow struct {
	s    float64
	y    float64
	page *ir.Page
	ops  []func(*image.RGBA)
}

func (f *flow) block(b *ir.Block, indent float64) {
	switch b.Type {
	case ir.Header, ir.Footer, ir.PageNumber:
		return
	case ir.List:
		ordered, _ := b.Metadata["ordered"].(bool)
		n := 0
		for _, item := range b.Children {
			if item.Type == ir.List {
				f.block(item, indent+18)
				continue
			}
			n++
			marker := "-"
			if ordered {
				marker = fmt.Sprintf("%d.", n)
			}
			f.text(marker+" "+item.Text, item, indent)
			for _, c := range item.Children {
				if c.Type == ir.List {
					f.block(c, indent+18)
				}
			}
		}
		f.y += 6
		return
	case ir.Table:
		f.table(b, indent)
		return
	case ir.Image:
		f.image(b, indent)
		return
	default:
		if b.Text != "" {
			f.text(b.Text, b, indent)
			f.y += fontSize(b) * 0.6
		}
	}
	for _, c := range b.Children {
		f.block(c, indent)
	}
}

// text wraps and queues one text block at the current cursor.
func (f *flow) text(text string, b *ir.Block, indent float64) {
	size := fontSize(b)
	cell := size / font.EmRows
	leading := size * 1.3
	col := blockColor(b.Type)
	bold := isBold(b)
	maxW := flowPageW - 2*flowMargin - indent
	x := (flowMargin + indent) * f.s

	if b.Type == ir.Heading {
		f.y += size * 0.5 // extra space above headings
	}
	for _, line := range wrap(text, cell, maxW) {
		y, s, ln := f.y*f.s, f.s, line
		f.ops = append(f.ops, func(img *image.RGBA) {
			font.DrawString(img, ln, x, y, cell*s, col, bold)
		})
		f.y += leading
	}
}

// table queues a bordered grid with evenly divided columns.
func (f *flow) table(b *ir.Block, indent float64) {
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
	const size = 9.5
	rowH := size * 1.9
	width := flowPageW - 2*flowMargin - indent
	x0 := flowMargin + indent
	y0 := f.y
	rows := td.Rows

	f.ops = append(f.ops, func(img *image.RGBA) {
		s := f.s
		rect := image.Rect(int(x0*s), int(y0*s), int((x0+width)*s), int((y0+rowH*float64(len(rows)))*s))
		strokeRect(img, rect, colBorder)
		for r := 1; r < len(rows); r++ {
			y := rect.Min.Y + int(float64(r)*rowH*s)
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
		cell := size / font.EmRows * s
		for ri, row := range rows {
			for ci, tc := range row.Cells {
				if ci >= cols {
					break
				}
				tx := float64(rect.Min.X+ci*rect.Dx()/cols) + 4*s
				ty := float64(rect.Min.Y) + (float64(ri)*rowH+4)*s
				font.DrawString(img, firstLine(tc.CellText()), tx, ty, cell, colText, ri == 0)
			}
		}
	})
	f.y += rowH*float64(len(rows)) + 10
}

// image queues an embedded image scaled to the content width.
func (f *flow) image(b *ir.Block, indent float64) {
	maxW := flowPageW - 2*flowMargin - indent
	w, h := maxW*0.6, maxW*0.35 // placeholder proportions
	if b.ImageData != nil && b.ImageData.Width > 0 && b.ImageData.Height > 0 {
		// Pixels to points at 96 dpi, capped to the content width.
		w = float64(b.ImageData.Width) * 0.75
		h = float64(b.ImageData.Height) * 0.75
		if w > maxW {
			h *= maxW / w
			w = maxW
		}
	}
	x0, y0 := flowMargin+indent, f.y
	blk, pg := b, f.page
	f.ops = append(f.ops, func(img *image.RGBA) {
		s := f.s
		rect := image.Rect(int(x0*s), int(y0*s), int((x0+w)*s), int((y0+h)*s))
		drawImageBlock(img, pg, blk, rect)
	})
	f.y += h + 10
}
