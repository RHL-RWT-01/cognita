package layout

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"cognita/internal/ir"
	"cognita/internal/primitive"
)

// segmentRegions recursively partitions a page's body fragments into
// reading-order regions. Each region is either split at a vertical gutter
// (columns, left before right) or - when a full-height gutter is blocked
// by spanning content such as a title - at a horizontal band gap that
// exposes a gutter in one of the halves. Regions that cannot be split are
// emitted in top-to-bottom order.
func segmentRegions(frags []primitive.Fragment, pageW float64) [][]primitive.Fragment {
	var out [][]primitive.Fragment
	var recurse func(fs []primitive.Fragment, depth int)
	recurse = func(fs []primitive.Fragment, depth int) {
		if len(fs) == 0 {
			return
		}
		if depth >= 6 || len(fs) < 12 {
			out = append(out, fs)
			return
		}
		if left, right, ok := gutterSplit(fs, pageW); ok {
			recurse(left, depth+1)
			recurse(right, depth+1)
			return
		}
		if top, bottom, ok := bandSplitEnablingColumns(fs, pageW); ok {
			recurse(top, depth+1)
			recurse(bottom, depth+1)
			return
		}
		out = append(out, fs)
	}
	recurse(frags, 0)
	return out
}

// gutterSplit finds a vertical gutter (an x-band no fragment crosses)
// through a region. Detection is deliberately conservative: tables also
// have wide internal gaps, so narrow content (median line width below 15%
// of the page) never splits. Wide regions only, so nested recursion stops
// at true column leaves.
func gutterSplit(frags []primitive.Fragment, pageW float64) ([]primitive.Fragment, []primitive.Fragment, bool) {
	if len(frags) < 12 || pageW <= 0 {
		return nil, nil, false
	}
	// A region whose lines hold three or more aligned cells is a wide table,
	// not a multi-column prose layout (real prose columns never produce 3+
	// cells per line). Never cut it into "columns" — extractTables handles it.
	if tableLikeRegion(frags, pageW) {
		return nil, nil, false
	}
	minX, maxX := frags[0].X, frags[0].X+frags[0].Width
	for _, f := range frags[1:] {
		minX = math.Min(minX, f.X)
		maxX = math.Max(maxX, f.X+f.Width)
	}
	width := maxX - minX
	if width < pageW*0.4 {
		return nil, nil, false
	}
	// A real gutter is wide relative to the text size; word spaces that
	// happen to align across lines must not qualify. Academic two-column
	// gutters can be as narrow as ~1.5em total, so the required empty
	// band stays just above word-space width.
	margin := math.Max(pageW*0.008, 0.55*medianFontSize(frags))
	step := math.Max(2, width*0.005)
	bestX, found := 0.0, false
	for x := minX + width*0.3; x <= minX+width*0.7; x += step {
		occupied := false
		for _, f := range frags {
			// The gutter band must be completely empty: fragments that
			// merely end or start inside it (staggered word boundaries)
			// disqualify it just as much as fragments spanning it.
			if f.X < x+margin && f.X+f.Width > x-margin {
				occupied = true
				break
			}
		}
		if !occupied {
			bestX, found = x, true
			break
		}
	}
	if !found {
		return nil, nil, false
	}
	var left, right []primitive.Fragment
	for _, f := range frags {
		if f.X+f.Width <= bestX {
			left = append(left, f)
		} else {
			right = append(right, f)
		}
	}
	if len(left) < 3 || len(right) < 3 {
		return nil, nil, false
	}
	if medianLineWidth(left) < pageW*0.15 || medianLineWidth(right) < pageW*0.15 {
		return nil, nil, false
	}
	if looksTabularSplit(left, right) {
		return nil, nil, false
	}
	return left, right, true
}

// tableLikeRegion reports whether a region reads as a multi-column table:
// at least half its lines split into three or more cells at wide gaps. Such a
// region must never be treated as a page-column split, since prose columns
// yield at most two runs per (baseline-merged) line.
func tableLikeRegion(frags []primitive.Fragment, pageW float64) bool {
	lines := buildLines(frags)
	if len(lines) < 4 {
		return false
	}
	multi := 0
	for _, ln := range lines {
		if cellCount(ln, pageW) >= 3 {
			multi++
		}
	}
	return float64(multi) >= 0.5*float64(len(lines))
}

// cellCount counts the runs a line splits into at wide horizontal gaps (a
// proxy for table columns on that row).
func cellCount(ln *line, pageW float64) int {
	if len(ln.frags) == 0 {
		return 0
	}
	frags := make([]primitive.Fragment, len(ln.frags))
	copy(frags, ln.frags)
	sort.Slice(frags, func(i, j int) bool { return frags[i].X < frags[j].X })
	gap := math.Max(2*ln.fontSize, 0.03*pageW)
	cells := 1
	prevEnd := frags[0].X + frags[0].Width
	for _, f := range frags[1:] {
		if f.X-prevEnd > gap {
			cells++
		}
		if e := f.X + f.Width; e > prevEnd {
			prevEnd = e
		}
	}
	return cells
}

var leaderDotsRe = regexp.MustCompile(`(\.\s*){3,}\s*$`)

// looksTabularSplit reports whether a candidate column split actually cuts
// through one table: rows whose left half ends in leader dots continue
// across the gap, and a side made (mostly) of bare numbers is a table's
// value columns, not a prose column.
func looksTabularSplit(left, right []primitive.Fragment) bool {
	leftLines := buildLines(left)
	rightLines := buildLines(right)
	dotted := 0
	for _, ln := range leftLines {
		if leaderDotsRe.MatchString(ln.text) {
			dotted++
		}
	}
	if len(leftLines) > 0 && float64(dotted) >= 0.25*float64(len(leftLines)) {
		return true
	}
	return numericLineFraction(rightLines) > 0.6 || numericLineFraction(leftLines) > 0.6
}

// numericLineFraction is the fraction of lines that read as numeric table
// content: digits present and letters nearly absent.
func numericLineFraction(lines []*line) float64 {
	if len(lines) == 0 {
		return 0
	}
	numeric := 0
	for _, ln := range lines {
		letters, digits, total := 0, 0, 0
		for _, r := range ln.text {
			if r == ' ' {
				continue
			}
			total++
			switch {
			case unicode.IsLetter(r):
				letters++
			case unicode.IsDigit(r):
				digits++
			}
		}
		if total > 0 && digits > 0 && float64(letters) < 0.25*float64(total) {
			numeric++
		}
	}
	return float64(numeric) / float64(len(lines))
}

// bandSplitEnablingColumns tries horizontal cuts at the widest line gaps,
// accepting the first cut that (possibly after further band cuts) exposes
// a column gutter in either half - a title above two columns and a
// spanning footnote below them both need to be sliced away before the
// gutter shows. Cuts that never enable columns are refused: a plain
// vertical gap does not change reading order but would fracture tables
// spanning it.
func bandSplitEnablingColumns(frags []primitive.Fragment, pageW float64) ([]primitive.Fragment, []primitive.Fragment, bool) {
	for _, c := range bandCuts(frags, 8) {
		if canSplitIntoColumns(c.top, pageW, 3) || canSplitIntoColumns(c.bottom, pageW, 3) {
			return c.top, c.bottom, true
		}
	}
	return nil, nil, false
}

// canSplitIntoColumns reports whether a fragment set gutter-splits now or
// after up to depth further band cuts.
func canSplitIntoColumns(frags []primitive.Fragment, pageW float64, depth int) bool {
	if _, _, ok := gutterSplit(frags, pageW); ok {
		return true
	}
	if depth <= 0 {
		return false
	}
	for _, c := range bandCuts(frags, 4) {
		if canSplitIntoColumns(c.top, pageW, depth-1) || canSplitIntoColumns(c.bottom, pageW, depth-1) {
			return true
		}
	}
	return false
}

// bandCut is one candidate horizontal cut of a region.
type bandCut struct {
	top, bottom []primitive.Fragment
}

// bandCuts returns up to maxCuts candidate horizontal cuts at the widest
// line gaps of a region, widest first.
func bandCuts(frags []primitive.Fragment, maxCuts int) []bandCut {
	lines := buildLines(frags)
	if len(lines) < 6 {
		return nil
	}
	heights := make([]float64, len(lines))
	for i, ln := range lines {
		heights[i] = ln.h
	}
	sort.Float64s(heights)
	medH := heights[len(heights)/2]

	type gap struct {
		index int // split before this line
		size  float64
	}
	var gaps []gap
	for i := 1; i < len(lines); i++ {
		g := lines[i].y - (lines[i-1].y + lines[i-1].h)
		if g > 0.6*medH {
			gaps = append(gaps, gap{i, g})
		}
	}
	sort.SliceStable(gaps, func(i, j int) bool { return gaps[i].size > gaps[j].size })
	if len(gaps) > maxCuts {
		gaps = gaps[:maxCuts]
	}
	cuts := make([]bandCut, 0, len(gaps))
	for _, g := range gaps {
		var top, bottom []primitive.Fragment
		for _, ln := range lines[:g.index] {
			top = append(top, ln.frags...)
		}
		for _, ln := range lines[g.index:] {
			bottom = append(bottom, ln.frags...)
		}
		cuts = append(cuts, bandCut{top, bottom})
	}
	return cuts
}

func medianFontSize(frags []primitive.Fragment) float64 {
	sizes := make([]float64, 0, len(frags))
	for _, f := range frags {
		if f.FontSize > 0 {
			sizes = append(sizes, f.FontSize)
		}
	}
	if len(sizes) == 0 {
		return 0
	}
	sort.Float64s(sizes)
	return sizes[len(sizes)/2]
}

func medianLineWidth(frags []primitive.Fragment) float64 {
	lines := buildLines(frags)
	if len(lines) == 0 {
		return 0
	}
	widths := make([]float64, len(lines))
	for i, ln := range lines {
		widths[i] = ln.w
	}
	sort.Float64s(widths)
	return widths[len(widths)/2]
}

func wrapFrags(frags []primitive.Fragment) [][]primitive.Fragment {
	if len(frags) == 0 {
		return nil
	}
	return [][]primitive.Fragment{frags}
}

// textBlock is an intermediate grouping of lines before classification.
type textBlock struct {
	lines []*line
	// vocab is the document's hyphenated-compound set, used to decide whether a
	// break hyphen at a line wrap is a real compound (kept) or a syllable split
	// (dropped). May be nil.
	vocab map[string]bool
}

// groupBlocks merges consecutive lines into blocks and converts them to IR
// paragraphs (classification refines the type later). A new block starts on
// a large vertical gap, a material font-size change, or a marker-shaped
// line start (so list items don't merge into one paragraph).
func groupBlocks(lines []*line, vocab map[string]bool) []*ir.Block {
	if len(lines) == 0 {
		return nil
	}
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].y != lines[j].y {
			return lines[i].y < lines[j].y
		}
		return lines[i].x < lines[j].x
	})

	// Title-line isolation only applies when such lines are the exception:
	// documents typeset entirely in capitals (telegrams, old scans) or
	// fully centered (invitations) must keep normal paragraph grouping.
	minX, maxX := lines[0].x, lines[0].x+lines[0].w
	for _, ln := range lines[1:] {
		minX = minf(minX, ln.x)
		maxX = maxf(maxX, ln.x+ln.w)
	}
	capsCount, centeredCount, boldCount := 0, 0, 0
	for _, ln := range lines {
		if isTitleCapsLine(ln) {
			capsCount++
		}
		if isCenteredTitleLine(ln, minX, maxX) {
			centeredCount++
		}
		if isShortBoldLine(ln) {
			boldCount++
		}
	}
	isolateCaps := capsCount > 0 && float64(capsCount) <= 0.3*float64(len(lines))
	isolateCentered := centeredCount > 0 && float64(centeredCount) <= 0.4*float64(len(lines))
	isolateBold := boldCount > 0 && float64(boldCount) <= 0.3*float64(len(lines))
	isTitleLine := func(ln *line) bool {
		return isolateCaps && isTitleCapsLine(ln) ||
			isolateCentered && isCenteredTitleLine(ln, minX, maxX) ||
			isolateBold && isShortBoldLine(ln)
	}

	var groups []*textBlock
	cur := &textBlock{lines: []*line{lines[0]}, vocab: vocab}
	curLeft := lines[0].x
	for _, ln := range lines[1:] {
		prev := cur.lines[len(cur.lines)-1]
		gap := ln.y - (prev.y + prev.h)
		lineH := maxf(prev.h, ln.h)
		sizeJump := prev.fontSize > 0 && absf(ln.fontSize-prev.fontSize) > 0.15*prev.fontSize
		titleBreak := isTitleLine(ln) || isTitleLine(prev)
		// A first-line indent starts a new paragraph even without extra
		// vertical spacing (the common academic convention).
		indent := ln.x - curLeft
		indentBreak := ln.fontSize > 0 && indent > 0.6*ln.fontSize && indent < 3.5*ln.fontSize &&
			len(cur.lines) > 0 && !endsWithBreakHyphen(prev.text)
		if gap > 0.8*lineH || sizeJump || titleBreak || indentBreak || listMarker(ln.text) != "" || listMarker(prev.text) != "" && listMarker(ln.text) == "" && gap > 0.3*lineH {
			groups = append(groups, cur)
			cur = &textBlock{vocab: vocab}
			curLeft = ln.x
		}
		curLeft = minf(curLeft, ln.x)
		cur.lines = append(cur.lines, ln)
	}
	groups = append(groups, cur)

	blocks := make([]*ir.Block, 0, len(groups))
	for _, g := range groups {
		if b := g.toBlock(); b != nil {
			blocks = append(blocks, b)
		}
	}
	return blocks
}

// toBlock flattens a group of lines into one paragraph-shaped block,
// merging hyphenated line breaks and preserving styled span runs.
func (g *textBlock) toBlock() *ir.Block {
	if len(g.lines) == 0 {
		return nil
	}
	mono := isMonospace(g.lines[0].fontName)
	var sb strings.Builder
	var spans []ir.Span
	appendJoin := func(t string) {
		sb.WriteString(t)
		if n := len(spans); n > 0 {
			spans[n-1].Text += t
		}
	}
	appendSpans := func(ss []ir.Span) {
		for _, s := range ss {
			if n := len(spans); n > 0 && sameVisibleStyle(spans[n-1].Style, s.Style) && spans[n-1].Link == s.Link {
				spans[n-1].Text += s.Text
				continue
			}
			spans = append(spans, s)
		}
	}
	for i, ln := range g.lines {
		if i > 0 {
			prevText := sb.String()
			if !mono && endsWithBreakHyphen(prevText) && startsLower(ln.text) {
				// Word split across a line wrap. Drop the hyphen for a syllable
				// break; keep it for a real compound attested elsewhere. Either
				// way the two halves join with no intervening space.
				if dropBreakHyphen(prevText, ln.text, g.vocab) {
					trimmed := trimTrailingHyphen(prevText)
					sb.Reset()
					sb.WriteString(trimmed)
					if n := len(spans); n > 0 {
						spans[n-1].Text = trimTrailingHyphen(spans[n-1].Text)
					}
				}
			} else if mono {
				appendJoin("\n")
			} else {
				appendJoin(" ")
			}
		}
		sb.WriteString(ln.text)
		appendSpans(ln.spans)
	}

	first := g.lines[0]
	bb := *first.bbox()
	for _, ln := range g.lines[1:] {
		right := maxf(bb.X+bb.W, ln.x+ln.w)
		bottom := maxf(bb.Y+bb.H, ln.y+ln.h)
		bb.X = minf(bb.X, ln.x)
		bb.Y = minf(bb.Y, ln.y)
		bb.W = right - bb.X
		bb.H = bottom - bb.Y
	}
	text := sb.String()
	if isBlank(text) {
		return nil
	}
	style := first.style()
	if len(spans) == 0 {
		spans = []ir.Span{{Text: text, Style: style}}
	}
	meta := map[string]any{"lines": len(g.lines)}
	return &ir.Block{
		Type:       ir.Paragraph,
		Text:       text,
		Spans:      spans,
		Style:      style,
		BBox:       &bb,
		Confidence: 1.0,
		Metadata:   meta,
	}
}

// isCenteredTitleLine reports whether a line reads as a standalone
// centered title: emphasized, short and centered within the region while
// clearly narrower than it.
func isCenteredTitleLine(ln *line, minX, maxX float64) bool {
	regionW := maxX - minX
	if regionW <= 0 || ln.w >= 0.75*regionW {
		return false
	}
	if !ln.bold && !isAllCapsText(ln.text) {
		return false
	}
	if words := len(strings.Fields(ln.text)); words < 1 || words > 14 {
		return false
	}
	if len(strings.TrimSpace(ln.text)) < 4 {
		return false
	}
	lineCenter := ln.x + ln.w/2
	regionCenter := (minX + maxX) / 2
	return absf(lineCenter-regionCenter) <= 0.06*regionW
}

// isShortBoldLine reports whether a line reads as a standalone bold
// heading: fully bold, short and not ending like a sentence.
func isShortBoldLine(ln *line) bool {
	if !ln.bold {
		return false
	}
	t := strings.TrimSpace(ln.text)
	if len(t) < 3 || strings.HasSuffix(t, ".") || strings.HasSuffix(t, ",") || strings.HasSuffix(t, ";") {
		return false
	}
	words := len(strings.Fields(t))
	return words >= 1 && words <= 12
}

// isTitleCapsLine reports whether a line reads as a standalone ALL-CAPS
// title: short, letter-bearing and free of lowercase.
func isTitleCapsLine(ln *line) bool {
	t := strings.TrimSpace(ln.text)
	if len(t) < 4 {
		return false
	}
	if words := len(strings.Fields(t)); words < 1 || words > 10 {
		return false
	}
	return isAllCapsText(t)
}

func startsLower(s string) bool {
	for _, r := range s {
		return unicode.IsLower(r)
	}
	return false
}

func isMonospace(font string) bool {
	f := strings.ToLower(font)
	return strings.Contains(f, "courier") || strings.Contains(f, "mono") || strings.Contains(f, "consolas")
}
