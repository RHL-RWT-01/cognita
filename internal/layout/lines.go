package layout

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/primitive"
)

// noSpaceScript reports whether r belongs to a writing system that does not
// separate words with spaces. Gaps between OCR word boxes in these scripts are
// word-internal and must not be turned into spaces during line assembly.
func noSpaceScript(r rune) bool {
	switch {
	case r >= 0x0E00 && r <= 0x0EFF: // Thai, Lao
		return true
	case r >= 0x1000 && r <= 0x109F: // Myanmar
		return true
	case r >= 0x1780 && r <= 0x17FF: // Khmer
		return true
	case r >= 0x3040 && r <= 0x30FF: // Hiragana, Katakana
		return true
	case r >= 0x3400 && r <= 0x9FFF: // CJK unified ideographs
		return true
	case r >= 0xAC00 && r <= 0xD7A3: // Hangul syllables
		return true
	}
	return false
}

// noSpaceBoundary reports whether the join between two fragments falls inside a
// no-space script (both adjacent characters belong to one).
func noSpaceBoundary(prev, next string) bool {
	pr, _ := utf8.DecodeLastRuneInString(prev)
	nr, _ := utf8.DecodeRuneInString(next)
	return noSpaceScript(pr) && noSpaceScript(nr)
}

// line is a horizontal run of fragments sharing a baseline.
type line struct {
	frags    []primitive.Fragment
	text     string
	spans    []ir.Span // styled runs, concatenating to text
	x, y     float64   // top-left of the union bbox
	w, h     float64
	baseline float64
	// Dominant style, weighted by character count.
	fontName string
	fontSize float64
	bold     bool
	italic   bool
}

func (l *line) bbox() *ir.BBox { return &ir.BBox{X: l.x, Y: l.y, W: l.w, H: l.h} }

func (l *line) style() *ir.Style {
	return &ir.Style{FontName: l.fontName, FontSize: l.fontSize, Bold: l.bold, Italic: l.italic}
}

// buildLines clusters fragments into lines by baseline proximity, orders
// fragments left-to-right within each line, and joins their text, inserting
// a space when the horizontal gap between fragments is wide enough to mean
// a word boundary.
func buildLines(frags []primitive.Fragment) []*line {
	var usable []primitive.Fragment
	for _, f := range frags {
		if !isBlank(f.Text) || strings.Contains(f.Text, " ") {
			usable = append(usable, f)
		}
	}
	if len(usable) == 0 {
		return nil
	}
	// Stable order: by baseline, then X, so clustering is deterministic.
	sort.SliceStable(usable, func(i, j int) bool {
		if usable[i].Baseline != usable[j].Baseline {
			return usable[i].Baseline < usable[j].Baseline
		}
		return usable[i].X < usable[j].X
	})

	var lines []*line
	var cur []primitive.Fragment
	for _, f := range usable {
		if len(cur) > 0 && !sameLine(cur[len(cur)-1], f) {
			lines = append(lines, assembleLine(cur))
			cur = nil
		}
		cur = append(cur, f)
	}
	if len(cur) > 0 {
		lines = append(lines, assembleLine(cur))
	}
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].y != lines[j].y {
			return lines[i].y < lines[j].y
		}
		return lines[i].x < lines[j].x
	})
	return lines
}

// dedupeOverprint removes fake-bold and shadow double-strikes: fragments
// that repeat the same text at nearly the same position as the fragment
// just kept. Fragments are assumed sorted by X.
func dedupeOverprint(frags []primitive.Fragment) []primitive.Fragment {
	if len(frags) < 2 {
		return frags
	}
	out := frags[:1]
	for _, f := range frags[1:] {
		prev := out[len(out)-1]
		tol := maxf(0.5, 0.2*maxf(prev.FontSize, f.FontSize))
		if f.Text == prev.Text && f.Text != "" &&
			absf(f.X-prev.X) <= tol && absf(f.Baseline-prev.Baseline) <= tol {
			continue
		}
		out = append(out, f)
	}
	return out
}

// sameLine reports whether two fragments belong to one text line: close
// baselines (typeset text) or strong vertical box overlap (OCR words,
// whose box bottoms shift with descenders). The overlap clause only
// applies to comparably sized boxes: a rotated margin stamp overlaps
// half the page's lines without belonging to any of them.
func sameLine(a, b primitive.Fragment) bool {
	// Wildly different box heights never share a line regardless of
	// baseline: a rotated margin stamp's baseline coincides with some
	// body line but its box towers over it.
	shorter := minf(a.Height, b.Height)
	taller := maxf(a.Height, b.Height)
	if taller > 0 && shorter < 0.25*taller {
		return false
	}
	tol := 0.4 * maxf(a.FontSize, b.FontSize)
	if tol <= 0 {
		tol = 2
	}
	if absf(b.Baseline-a.Baseline) <= tol {
		return true
	}
	overlap := minf(a.Y+a.Height, b.Y+b.Height) - maxf(a.Y, b.Y)
	return shorter > 0 && overlap > 0.5*shorter && shorter >= 0.4*taller
}

func assembleLine(frags []primitive.Fragment) *line {
	sort.SliceStable(frags, func(i, j int) bool { return frags[i].X < frags[j].X })
	frags = dedupeOverprint(frags)

	l := &line{frags: frags}

	// Dominant style by character count (needed before span assembly so
	// super/subscripts can be judged against the line's baseline).
	weight := map[styleKey]int{}
	for _, f := range frags {
		k := styleKey{f.FontName, f.FontSize, f.Bold, f.Italic}
		weight[k] += len(f.Text)
	}
	var best styleKey
	bestW := -1
	for _, f := range frags { // iterate frags, not map, for determinism
		k := styleKey{f.FontName, f.FontSize, f.Bold, f.Italic}
		if weight[k] > bestW {
			best, bestW = k, weight[k]
		}
	}
	l.fontName, l.fontSize, l.bold, l.italic = best.name, best.size, best.bold, best.italic

	// Line baseline: the character-weighted dominant baseline (tolerant of
	// raised superscripts and sunken subscripts).
	l.baseline = dominantBaseline(frags, l.fontSize)

	var sb strings.Builder
	for i, f := range frags {
		wide := false
		if i > 0 {
			prev := frags[i-1]
			gap := f.X - (prev.X + prev.Width)
			needsSpace := gap > 0.2*maxf(prev.FontSize, f.FontSize)
			// Scripts without inter-word spaces (Thai, Lao, Khmer, CJK, ...)
			// must not gain spaces from the gaps between OCR word boxes, which
			// would shred words. Only a very wide gap (a real column break)
			// still separates them.
			if needsSpace && noSpaceBoundary(prev.Text, f.Text) {
				needsSpace = gap > 1.2*maxf(prev.FontSize, f.FontSize)
			}
			// Marker glyphs (EU change triangles, list dingbats) read as
			// separate tokens even when set tight against the text.
			if !needsSpace && gap > -0.1*maxf(prev.FontSize, f.FontSize) &&
				(endsWithMarkerGlyph(prev.Text) || startsWithMarkerGlyph(f.Text)) {
				needsSpace = true
			}
			// Wide gaps separate visually distinct runs (labels, columns,
			// tab stops): styled spans must not merge across them, so
			// emphasis markers hug each run.
			wide = gap > 0.8*maxf(prev.FontSize, f.FontSize)
			already := strings.HasSuffix(sb.String(), " ") || strings.HasPrefix(f.Text, " ")
			if needsSpace && !already {
				sb.WriteString(" ")
				l.appendSpan(" ", nil, false)
			}
		}
		sb.WriteString(f.Text)
		l.appendSpan(f.Text, l.fragStyle(f), wide)
	}
	l.text = strings.TrimSpace(sb.String())
	l.trimSpans()

	// Union bbox.
	l.x, l.y = frags[0].X, frags[0].Y
	right, bottom := frags[0].X+frags[0].Width, frags[0].Y+frags[0].Height
	for _, f := range frags[1:] {
		l.x = minf(l.x, f.X)
		l.y = minf(l.y, f.Y)
		right = maxf(right, f.X+f.Width)
		bottom = maxf(bottom, f.Y+f.Height)
	}
	l.w, l.h = right-l.x, bottom-l.y
	return l
}

// dominantBaseline picks the character-weighted most common baseline,
// clustering within a small tolerance so kerning jitter does not fragment
// the vote.
func dominantBaseline(frags []primitive.Fragment, fontSize float64) float64 {
	tol := maxf(0.15*fontSize, 0.5)
	type cluster struct {
		base   float64
		weight int
	}
	var clusters []cluster
	for _, f := range frags {
		placed := false
		for i := range clusters {
			if absf(clusters[i].base-f.Baseline) <= tol {
				clusters[i].weight += len(f.Text)
				placed = true
				break
			}
		}
		if !placed {
			clusters = append(clusters, cluster{f.Baseline, len(f.Text)})
		}
	}
	best := clusters[0]
	for _, c := range clusters[1:] {
		if c.weight > best.weight {
			best = c
		}
	}
	return best.base
}

// fragStyle derives the IR style of one fragment, marking super/subscripts
// by their size and baseline offset from the line baseline.
func (l *line) fragStyle(f primitive.Fragment) *ir.Style {
	st := &ir.Style{
		FontName:      f.FontName,
		FontSize:      f.FontSize,
		Bold:          f.Bold,
		Italic:        f.Italic,
		Underline:     f.Underline,
		Strikethrough: f.Strikethrough,
		Highlight:     f.Highlight,
		Color:         f.Color,
	}
	// Super/subscripts are short (footnote refs, ordinals, formula
	// indices); long small-font runs are captions or marginalia.
	short := len([]rune(strings.TrimSpace(f.Text))) <= 6
	if short && l.fontSize > 0 && f.FontSize > 0 && f.FontSize <= 0.83*l.fontSize {
		if f.Baseline <= l.baseline-0.12*l.fontSize {
			st.Superscript = true
		} else if f.Baseline >= l.baseline+0.08*l.fontSize {
			st.Subscript = true
		}
	}
	return st
}

// appendSpan adds text to the span list, merging with the previous span
// when the visible styling is identical. A nil style joins the previous
// span (whitespace between same-styled runs). forceNew suppresses merging
// so that runs separated by wide gaps keep their own styling markers.
func (l *line) appendSpan(text string, st *ir.Style, forceNew bool) {
	if text == "" {
		return
	}
	if n := len(l.spans); n > 0 && !forceNew {
		prev := &l.spans[n-1]
		if st == nil || sameVisibleStyle(prev.Style, st) {
			prev.Text += text
			return
		}
	}
	if st == nil {
		st = l.style()
	}
	l.spans = append(l.spans, ir.Span{Text: text, Style: st})
}

// trimSpans trims the leading/trailing whitespace that line assembly may
// have introduced so spans concatenate exactly to the trimmed line text.
func (l *line) trimSpans() {
	for len(l.spans) > 0 {
		l.spans[0].Text = strings.TrimLeft(l.spans[0].Text, " ")
		if l.spans[0].Text != "" {
			break
		}
		l.spans = l.spans[1:]
	}
	for len(l.spans) > 0 {
		last := len(l.spans) - 1
		l.spans[last].Text = strings.TrimRight(l.spans[last].Text, " ")
		if l.spans[last].Text != "" {
			break
		}
		l.spans = l.spans[:last]
	}
}

// isMarkerGlyph reports whether r is a geometric/dingbat marker character
// (change-bars, list bullets) that reads as its own token.
func isMarkerGlyph(r rune) bool {
	return (r >= 0x25A0 && r <= 0x25FF) || // geometric shapes: ■ ► ▼ ◄
		(r >= 0x2190 && r <= 0x21FF) || // arrows
		(r >= 0x2700 && r <= 0x27BF) // dingbats
}

func endsWithMarkerGlyph(s string) bool {
	var last rune
	for _, r := range s {
		last = r
	}
	return last != 0 && isMarkerGlyph(last)
}

func startsWithMarkerGlyph(s string) bool {
	for _, r := range s {
		return isMarkerGlyph(r)
	}
	return false
}

// sameVisibleStyle compares the attributes that affect rendered output
// (font identity is irrelevant once bold/italic are known).
func sameVisibleStyle(a, b *ir.Style) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Bold == b.Bold && a.Italic == b.Italic &&
		a.Underline == b.Underline && a.Strikethrough == b.Strikethrough &&
		a.Superscript == b.Superscript && a.Subscript == b.Subscript &&
		a.Highlight == b.Highlight
}

type styleKey struct {
	name   string
	size   float64
	bold   bool
	italic bool
}

func absf(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
