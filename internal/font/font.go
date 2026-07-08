// Package font provides Cognita's embedded bitmap font: a hand-drawn
// glyph set with no external dependencies. It serves two consumers:
//
//   - the built-in OCR engine, which classifies scanned glyphs against
//     these shapes (internal/ocr);
//   - the page renderer, which draws IR text into page preview images
//     (internal/render).
//
// Glyph art lives on a 10-row em grid whose baseline sits under row 6:
// capitals span rows 0-6, lowercase x-height spans rows 2-6, descenders
// reach rows 7-9.
package font

import (
	"image"
	"image/color"
	"image/draw"
	"strings"
)

// EmRows is the height of the em grid glyph art lives on.
const EmRows = 10

// LineRows is the default line pitch in grid rows.
const LineRows = EmRows + 3

// Glyph is one character's bitmap definition.
type Glyph struct {
	// Top is the row offset of the art on the em grid.
	Top int
	// Art rows, separated by '|'; '#' = ink.
	Art string
}

// Glyphs is the embedded glyph set.
var Glyphs = map[rune]Glyph{
	'A': {0, `.####.|#....#|#....#|######|#....#|#....#|#....#`},
	'B': {0, `#####.|#....#|#....#|#####.|#....#|#....#|#####.`},
	'C': {0, `.####.|#....#|#.....|#.....|#.....|#....#|.####.`},
	'D': {0, `#####.|#....#|#....#|#....#|#....#|#....#|#####.`},
	'E': {0, `######|#.....|#.....|#####.|#.....|#.....|######`},
	'F': {0, `######|#.....|#.....|#####.|#.....|#.....|#.....`},
	'G': {0, `.####.|#....#|#.....|#..###|#....#|#....#|.####.`},
	'H': {0, `#....#|#....#|#....#|######|#....#|#....#|#....#`},
	'I': {0, `###|.#.|.#.|.#.|.#.|.#.|###`},
	'J': {0, `..####|....#.|....#.|....#.|....#.|#...#.|.###..`},
	'K': {0, `#....#|#...#.|#..#..|###...|#..#..|#...#.|#....#`},
	'L': {0, `#.....|#.....|#.....|#.....|#.....|#.....|######`},
	'M': {0, `#....#|##..##|#.##.#|#.##.#|#....#|#....#|#....#`},
	'N': {0, `#....#|##...#|#.#..#|#..#.#|#...##|#....#|#....#`},
	'O': {0, `.####.|#....#|#....#|#....#|#....#|#....#|.####.`},
	'P': {0, `#####.|#....#|#....#|#####.|#.....|#.....|#.....`},
	'Q': {0, `.####.|#....#|#....#|#....#|#..#.#|#...#.|.###.#`},
	'R': {0, `#####.|#....#|#....#|#####.|#..#..|#...#.|#....#`},
	'S': {0, `.####.|#....#|#.....|.####.|.....#|#....#|.####.`},
	'T': {0, `#####|..#..|..#..|..#..|..#..|..#..|..#..`},
	'U': {0, `#....#|#....#|#....#|#....#|#....#|#....#|.####.`},
	'V': {0, `#....#|#....#|#....#|#....#|.#..#.|.#..#.|..##..`},
	'W': {0, `#....#|#....#|#....#|#.##.#|#.##.#|##..##|#....#`},
	'X': {0, `#....#|.#..#.|..##..|..##..|..##..|.#..#.|#....#`},
	'Y': {0, `#...#|#...#|.#.#.|..#..|..#..|..#..|..#..`},
	'Z': {0, `######|.....#|....#.|...#..|..#...|.#....|######`},

	'a': {2, `.###.|....#|.####|#...#|.####`},
	'b': {0, `#....|#....|####.|#...#|#...#|#...#|####.`},
	'c': {2, `.###.|#....|#....|#....|.###.`},
	'd': {0, `....#|....#|.####|#...#|#...#|#...#|.####`},
	'e': {2, `.###.|#...#|#####|#....|.###.`},
	'f': {0, `..##|.#..|####|.#..|.#..|.#..|.#..`},
	'g': {2, `.####|#...#|#...#|#...#|.####|....#|....#|.###.`},
	'h': {0, `#....|#....|####.|#...#|#...#|#...#|#...#`},
	'i': {0, `#|.|#|#|#|#|#`},
	'j': {0, `..#|...|..#|..#|..#|..#|..#|..#|##.`},
	'k': {0, `#....|#....|#..#.|#.#..|##...|#.#..|#..#.`},
	'l': {0, `#|#|#|#|#|#|#`},
	'm': {2, `##.##.|#.#..#|#.#..#|#.#..#|#.#..#`},
	'n': {2, `####.|#...#|#...#|#...#|#...#`},
	'o': {2, `.###.|#...#|#...#|#...#|.###.`},
	'p': {2, `####.|#...#|#...#|#...#|####.|#....|#....|#....`},
	'q': {2, `.####|#...#|#...#|#...#|.####|....#|....#|....#`},
	'r': {2, `#.##.|##...|#....|#....|#....`},
	's': {2, `.####|#....|.###.|....#|####.`},
	't': {0, `.#..|.#..|####|.#..|.#..|.#..|..##`},
	'u': {2, `#...#|#...#|#...#|#...#|.####`},
	'v': {2, `#...#|#...#|.#.#.|.#.#.|..#..`},
	'w': {2, `#...#|#...#|#.#.#|#.#.#|.#.#.`},
	'x': {2, `#...#|.#.#.|..#..|.#.#.|#...#`},
	'y': {2, `#...#|#...#|#...#|.#.#.|..#..|..#..|.#...|#....`},
	'z': {2, `#####|...#.|..#..|.#...|#####`},

	'0': {0, `.####.|#....#|#...##|#.##.#|##...#|#....#|.####.`},
	'1': {0, `..#.|.##.|..#.|..#.|..#.|..#.|####`},
	'2': {0, `.####.|#....#|.....#|...##.|..#...|.#....|######`},
	'3': {0, `.####.|#....#|.....#|..###.|.....#|#....#|.####.`},
	'4': {0, `...##.|..#.#.|.#..#.|#...#.|######|....#.|....#.`},
	'5': {0, `######|#.....|#####.|.....#|.....#|#....#|.####.`},
	'6': {0, `.####.|#.....|#.....|#####.|#....#|#....#|.####.`},
	'7': {0, `######|.....#|....#.|...#..|..#...|..#...|..#...`},
	'8': {0, `.####.|#....#|#....#|.####.|#....#|#....#|.####.`},
	'9': {0, `.####.|#....#|#....#|.#####|.....#|.....#|.####.`},

	'.':  {5, `##|##`},
	',':  {5, `.##|.##|.#.|#..`},
	':':  {2, `##|##|..|##|##`},
	';':  {2, `.##|.##|...|.##|.#.|#..`},
	'!':  {0, `#|#|#|#|#|.|#`},
	'?':  {0, `.###.|#...#|....#|...#.|..#..|.....|..#..`},
	'(':  {0, `..#|.#.|#..|#..|#..|.#.|..#`},
	')':  {0, `#..|.#.|..#|..#|..#|.#.|#..`},
	'-':  {3, `####`},
	'\'': {0, `#|#`},
	'/':  {0, `.....#|....#.|...#..|..##..|..#...|.#....|#.....`},
}

// Rows parses a glyph's art into rows of booleans.
func Rows(g Glyph) [][]bool {
	rows := strings.Split(g.Art, "|")
	out := make([][]bool, len(rows))
	for i, r := range rows {
		row := make([]bool, len(r))
		for j := range r {
			row[j] = r[j] == '#'
		}
		out[i] = row
	}
	return out
}

// Width is a glyph's art width in cells.
func Width(g Glyph) int {
	w := 0
	for _, r := range strings.Split(g.Art, "|") {
		if len(r) > w {
			w = len(r)
		}
	}
	return w
}

const (
	colGap    = 1 // cells between glyphs
	spaceCols = 3 // cells for a space
)

// Advance returns a rune's horizontal advance in cells (glyph + gap).
// Unknown runes advance like a space so layout stays stable.
func Advance(r rune) int {
	if r == ' ' {
		return spaceCols
	}
	if g, ok := Glyphs[r]; ok {
		return Width(g) + colGap
	}
	return spaceCols
}

// MeasureString returns the width in cells of a single-line string.
func MeasureString(s string) int {
	w := 0
	for _, r := range s {
		w += Advance(r)
	}
	return w
}

// DrawString draws one line of text onto dst. (x, y) is the top-left of
// the em box in pixels; cell is the pixel size of one font cell (a text
// "size" of S points corresponds to cell = S/EmRows at 1x). Bold widens
// each ink cell by one pixel. It returns the x coordinate after the last
// glyph.
func DrawString(dst draw.Image, text string, x, y float64, cell float64, col color.Color, bold bool) float64 {
	if cell <= 0 {
		cell = 1
	}
	for _, r := range text {
		if r == ' ' {
			x += spaceCols * cell
			continue
		}
		g, ok := Glyphs[r]
		if !ok {
			x += spaceCols * cell
			continue
		}
		for ry, row := range Rows(g) {
			for rx, ink := range row {
				if !ink {
					continue
				}
				x0 := int(x + float64(rx)*cell)
				y0 := int(y + float64(g.Top+ry)*cell)
				x1 := int(x + float64(rx+1)*cell)
				y1 := int(y + float64(g.Top+ry+1)*cell)
				if x1 == x0 {
					x1 = x0 + 1
				}
				if y1 == y0 {
					y1 = y0 + 1
				}
				if bold {
					x1++
				}
				fillRect(dst, x0, y0, x1, y1, col)
			}
		}
		x += float64(Width(g)+colGap) * cell
	}
	return x
}

func fillRect(dst draw.Image, x0, y0, x1, y1 int, col color.Color) {
	b := dst.Bounds()
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			dst.Set(x, y, col)
		}
	}
}

// RenderText rasterizes multi-line text at an integer scale (pixels per
// cell), white background, black ink. It is the closed-loop counterpart of
// the OCR engine: what RenderText draws, the builtin engine must read.
func RenderText(text string, scale int) *image.Gray {
	if scale < 1 {
		scale = 1
	}
	lines := strings.Split(text, "\n")
	const margin = 2 // cells around the page
	width := 0
	for _, ln := range lines {
		if w := MeasureString(ln); w > width {
			width = w
		}
	}
	pxW := (width + 2*margin) * scale
	pxH := (len(lines)*LineRows + 2*margin) * scale
	img := image.NewGray(image.Rect(0, 0, pxW, pxH))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for li, ln := range lines {
		DrawString(img, ln,
			float64(margin*scale), float64((margin+li*LineRows)*scale),
			float64(scale), color.Gray{Y: 0}, false)
	}
	return img
}
