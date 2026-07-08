package ocr

import (
	"context"
	"image"
	"math"
	"sort"

	"github.com/cognita/cognita/internal/imaging"
)

// Builtin is the zero-dependency OCR engine: Otsu binarization, projection
// deskew, connected-component glyph segmentation and template
// classification against the embedded font. It is built for clean
// machine-printed text and is fully deterministic; for production-quality
// recognition of arbitrary scans, install Tesseract and let engine "auto"
// pick it up.
type Builtin struct{}

// NewBuiltin returns the built-in engine.
func NewBuiltin() *Builtin { return &Builtin{} }

func (b *Builtin) Name() string { return "builtin" }

// Recognize runs the full pipeline on one image.
// Languages reports the built-in engine's effective language set. Its glyph
// templates are Latin only, so it recognizes English-like text.
func (b *Builtin) Languages(context.Context) ([]string, error) {
	return []string{"eng"}, nil
}

func (b *Builtin) Recognize(ctx context.Context, img image.Image) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gray := imaging.Gray(img)
	bm := imaging.Binarize(gray)
	bm, _ = imaging.Deskew(bm, 4)

	res := &Result{Width: bm.W, Height: bm.H}
	for _, band := range textLines(bm) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res.Words = append(res.Words, recognizeLine(bm, band)...)
	}
	return res, nil
}

// lineBand is a horizontal strip of the page containing one text line.
type lineBand struct{ y0, y1 int }

// textLines finds text lines via the horizontal ink projection: maximal
// runs of rows containing ink.
func textLines(bm *imaging.Bitmap) []lineBand {
	rows := make([]int, bm.H)
	for y := 0; y < bm.H; y++ {
		for x := 0; x < bm.W; x++ {
			if bm.Pix[y*bm.W+x] {
				rows[y]++
			}
		}
	}
	var bands []lineBand
	inBand := false
	start := 0
	for y, c := range rows {
		if c > 0 && !inBand {
			inBand, start = true, y
		}
		if c == 0 && inBand {
			inBand = false
			bands = append(bands, lineBand{start, y})
		}
	}
	if inBand {
		bands = append(bands, lineBand{start, bm.H})
	}
	return bands
}

// glyph is one segmented character candidate.
type glyph struct {
	box  imaging.Box
	r    rune
	conf float64
}

// recognizeLine segments one line band into glyphs, classifies them and
// groups them into words by gap analysis.
func recognizeLine(bm *imaging.Bitmap, band lineBand) []Word {
	strip := imaging.Crop(bm, imaging.Box{X0: 0, Y0: band.y0, X1: bm.W, Y1: band.y1})
	comps := imaging.Components(strip, 2)
	if len(comps) == 0 {
		return nil
	}
	boxes := mergeVerticalParts(comps)
	sort.Slice(boxes, func(i, j int) bool { return boxes[i].X0 < boxes[j].X0 })

	// Cap height: tallest glyph in the line anchors size heuristics.
	capH := 0
	for _, b := range boxes {
		if b.H() > capH {
			capH = b.H()
		}
	}

	glyphs := make([]glyph, 0, len(boxes))
	for _, b := range boxes {
		r, conf := classify(imaging.Crop(strip, b), b, band, capH)
		glyphs = append(glyphs, glyph{box: b, r: r, conf: conf})
	}

	gap := wordGapThreshold(glyphs, capH)
	var words []Word
	var cur []glyph
	flush := func() {
		if w, ok := buildWord(cur, band.y0); ok {
			words = append(words, w)
		}
		cur = cur[:0]
	}
	for i, g := range glyphs {
		if i > 0 && float64(g.box.X0-glyphs[i-1].box.X1) > gap {
			flush()
		}
		cur = append(cur, g)
	}
	flush()
	return words
}

// mergeVerticalParts joins components that overlap horizontally (the dot
// of an i/j with its stem, the two strokes of a colon) into one glyph box.
func mergeVerticalParts(comps []imaging.Component) []imaging.Box {
	boxes := make([]imaging.Box, len(comps))
	for i, c := range comps {
		boxes[i] = c.Box
	}
	sort.Slice(boxes, func(i, j int) bool { return boxes[i].X0 < boxes[j].X0 })
	var out []imaging.Box
	for _, b := range boxes {
		merged := false
		for i := range out {
			if hOverlap(out[i], b) >= 0.6 {
				out[i] = unionBox(out[i], b)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, b)
		}
	}
	return out
}

// hOverlap is the horizontal overlap as a fraction of the narrower box.
func hOverlap(a, b imaging.Box) float64 {
	lo := math.Max(float64(a.X0), float64(b.X0))
	hi := math.Min(float64(a.X1), float64(b.X1))
	if hi <= lo {
		return 0
	}
	narrow := math.Min(float64(a.W()), float64(b.W()))
	return (hi - lo) / narrow
}

func unionBox(a, b imaging.Box) imaging.Box {
	if b.X0 < a.X0 {
		a.X0 = b.X0
	}
	if b.Y0 < a.Y0 {
		a.Y0 = b.Y0
	}
	if b.X1 > a.X1 {
		a.X1 = b.X1
	}
	if b.Y1 > a.Y1 {
		a.Y1 = b.Y1
	}
	return a
}

// classify matches one glyph bitmap against the template set.
func classify(bm *imaging.Bitmap, box imaging.Box, band lineBand, capH int) (rune, float64) {
	grid := imaging.ScaleToGrid(bm, gridW, gridH)
	aspect := float64(bm.W) / float64(bm.H)

	best, bestScore := rune(0), -1.0
	for _, t := range templates {
		s := similarity(grid, t.grid)
		// Penalize aspect-ratio mismatch; shape alone confuses l/. etc.
		ratio := aspect / t.aspect
		if ratio < 1 {
			ratio = 1 / ratio
		}
		s -= 0.10 * math.Min(ratio-1, 2)
		if s > bestScore {
			best, bestScore = t.r, s
		}
	}
	if best == 0 {
		return 0, 0
	}
	best = resolveCase(best, box, capH)
	return best, math.Max(0, math.Min(1, bestScore))
}

// resolveCase disambiguates shape-identical pairs (c/C, o/O, ...) by glyph
// height relative to the line's cap height.
func resolveCase(r rune, box imaging.Box, capH int) rune {
	upper, lowerIsR := caseAmbiguous[r]
	var lower rune
	if lowerIsR {
		lower = r
	} else {
		// r may be the uppercase member of a pair.
		for lo, up := range caseAmbiguous {
			if up == r {
				lower, upper = lo, r
				break
			}
		}
		if upper == 0 || lower == 0 {
			return r
		}
	}
	if capH > 0 && float64(box.H()) >= 0.85*float64(capH) {
		return upper
	}
	return lower
}

// similarity compares two density grids: 1 − mean absolute difference.
func similarity(a, b []float64) float64 {
	var d float64
	for i := range a {
		d += math.Abs(a[i] - b[i])
	}
	return 1 - d/float64(len(a))
}

// wordGapThreshold picks the inter-glyph gap that separates words: a
// fraction of the cap height, robust across render scales and DPIs.
func wordGapThreshold(glyphs []glyph, capH int) float64 {
	return math.Max(2, 0.35*float64(capH))
}

// buildWord assembles consecutive glyphs into a Word, dropping glyphs that
// failed classification.
func buildWord(glyphs []glyph, yOff int) (Word, bool) {
	var text []rune
	var confSum float64
	box := imaging.Box{X0: math.MaxInt32, Y0: math.MaxInt32, X1: -1, Y1: -1}
	n := 0
	for _, g := range glyphs {
		if g.r == 0 {
			continue
		}
		text = append(text, g.r)
		confSum += g.conf
		box = unionBox(box, g.box)
		n++
	}
	if n == 0 {
		return Word{}, false
	}
	return Word{
		Text:       string(text),
		X:          float64(box.X0),
		Y:          float64(yOff + box.Y0),
		W:          float64(box.W()),
		H:          float64(box.H()),
		Confidence: confSum / float64(n),
	}, true
}
