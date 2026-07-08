package ocr

import (
	"strings"

	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/imaging"
)

// The built-in engine classifies glyphs by matching them against the
// embedded bitmap font (internal/font). The same font backs
// font.RenderText, which the tests use to produce images - a closed loop
// that exercises the full binarize to segment to classify pipeline.

// caseAmbiguous pairs look identical after size normalization; the
// classifier resolves them by glyph height (see builtin.go).
var caseAmbiguous = map[rune]rune{
	'c': 'C', 'o': 'O', 's': 'S', 'u': 'U', 'v': 'V',
	'w': 'W', 'x': 'X', 'z': 'Z',
}

// template is a precomputed matching target for one glyph.
type template struct {
	r    rune
	grid []float64 // gridW×gridH ink density of the trimmed glyph
	// aspect is the trimmed glyph's width/height ratio.
	aspect float64
	// tall marks glyphs that reach the cap line (capitals, digits,
	// ascenders); used with descender to resolve case-ambiguous shapes.
	tall      bool
	descender bool
}

const gridW, gridH = 8, 8

var templates = buildTemplates()

func buildTemplates() []template {
	out := make([]template, 0, len(font.Glyphs))
	for r, g := range font.Glyphs {
		// Upscale before grid sampling: sampling a bitmap smaller than the
		// grid duplicates rows unevenly and distorts the density profile,
		// which is fatal for near-identical shapes (i vs l).
		bm := imaging.Upscale(glyphBitmap(g), 4)
		out = append(out, template{
			r:         r,
			grid:      imaging.ScaleToGrid(bm, gridW, gridH),
			aspect:    float64(bm.W) / float64(bm.H),
			tall:      g.Top <= 1,
			descender: g.Top+len(strings.Split(g.Art, "|")) > 7,
		})
	}
	return out
}

// glyphBitmap renders a glyph's art (trimmed to its extent) as a bitmap.
func glyphBitmap(g font.Glyph) *imaging.Bitmap {
	rows := font.Rows(g)
	w := font.Width(g)
	bm := imaging.NewBitmap(w, len(rows))
	for y, row := range rows {
		for x, ink := range row {
			bm.Set(x, y, ink)
		}
	}
	return bm
}
