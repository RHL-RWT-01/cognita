package layout

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"cognita/internal/ir"
	"cognita/internal/primitive"
)

// documentBodySize estimates the body-text font size: the character-count
// weighted mode of font sizes across all lines of the document.
func documentBodySize(pageLines [][]*line) float64 {
	weight := map[float64]int{}
	var sizes []float64
	for _, lines := range pageLines {
		for _, ln := range lines {
			if ln.fontSize <= 0 {
				continue
			}
			if _, seen := weight[ln.fontSize]; !seen {
				sizes = append(sizes, ln.fontSize)
			}
			weight[ln.fontSize] += len(ln.text)
		}
	}
	if len(sizes) == 0 {
		return 0
	}
	sort.Float64s(sizes)
	best, bestW := sizes[0], -1
	for _, s := range sizes {
		if weight[s] > bestW {
			best, bestW = s, weight[s]
		}
	}
	return best
}

// headingTiers collects the document-wide heading size tiers: distinct
// font sizes materially above body size, merged when nearly equal, largest
// first. Document-wide tiers keep heading levels consistent across pages.
func headingTiers(pageLines [][]*line, bodySize float64) []float64 {
	if bodySize <= 0 {
		return nil
	}
	sizeSet := map[float64]bool{}
	for _, lines := range pageLines {
		for _, ln := range lines {
			if ln.fontSize > bodySize*1.15 {
				sizeSet[ln.fontSize] = true
			}
		}
	}
	sizes := make([]float64, 0, len(sizeSet))
	for s := range sizeSet {
		sizes = append(sizes, s)
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(sizes)))
	// Merge sizes within 0.6pt of the tier representative: producers often
	// emit the same visual heading at fractionally different sizes.
	var tiers []float64
	for _, s := range sizes {
		if len(tiers) == 0 || tiers[len(tiers)-1]-s > 0.6 {
			tiers = append(tiers, s)
		}
	}
	if len(tiers) > 6 {
		tiers = tiers[:6]
	}
	return tiers
}

// classifyBlocks refines paragraph blocks into headings and code blocks.
func classifyBlocks(blocks []*ir.Block, bodySize float64, tiers []float64) []*ir.Block {
	for _, b := range blocks {
		if b.Type != ir.Paragraph {
			continue
		}
		if isMonospace(styleFont(b)) {
			b.Type = ir.Code
			b.Confidence = 0.8
			continue
		}
		s := blockSize(b)
		words := len(strings.Fields(b.Text))
		lines, _ := b.Metadata["lines"].(int)
		trimmed := strings.TrimSpace(b.Text)
		// Data-like text (bare numbers, percentages, or number-heavy table
		// rows) must never be promoted to a heading, however it is styled —
		// extracted content is not structure.
		if looksLikeData(trimmed) {
			continue
		}
		switch {
		case bodySize > 0 && s > bodySize*1.15 && lines <= 3 && words <= 30:
			b.Type = ir.Heading
			b.Level = headingLevel(s, tiers)
			b.Confidence = 0.85
		case b.Style != nil && b.Style.Bold && lines == 1 && words > 0 && words <= 12 && !strings.HasSuffix(trimmed, "."):
			b.Type = ir.Heading
			b.Level = headingLevel(s, tiers)
			b.Confidence = 0.7
		case lines == 1 && words > 0 && words <= 10 && len(trimmed) >= 4 && isAllCapsText(trimmed) &&
			bodySize > 0 && s >= bodySize*0.95 && !strings.HasSuffix(trimmed, "."):
			// Short ALL-CAPS lines at body size read as section headings.
			b.Type = ir.Heading
			b.Level = headingLevel(s, tiers)
			b.Confidence = 0.65
		}
	}
	return blocks
}

func headingLevel(size float64, tiers []float64) int {
	for i, t := range tiers {
		if size >= t-0.61 {
			if i >= 5 {
				return 6
			}
			return i + 1
		}
	}
	if len(tiers) >= 6 {
		return 6
	}
	return len(tiers) + 1
}

// numericTokenRe matches a token that is a bare number, percentage, or
// currency amount (e.g. "7,540,309", "0.2", "21%", "-4.5", "$1.2").
var numericTokenRe = regexp.MustCompile(`^[\$€£]?[-+]?[\d][\d.,]*%?$`)

// looksLikeData reports whether a line reads as extracted data rather than a
// heading: it has no alphabetic word at all (e.g. "21%", "0.2 2.4 8.4"), or it
// carries three or more numeric tokens (a table row of values). Real headings
// occasionally include a number ("2024 Results", "Table 3") but are neither
// number-only nor number-dominated.
func looksLikeData(s string) bool {
	toks := strings.Fields(s)
	if len(toks) == 0 {
		return false
	}
	numeric := 0
	hasWord := false
	for _, t := range toks {
		if numericTokenRe.MatchString(t) {
			numeric++
			continue
		}
		for _, r := range t {
			if unicode.IsLetter(r) {
				hasWord = true
				break
			}
		}
	}
	if !hasWord {
		return true
	}
	return numeric >= 3
}

// isAllCapsText reports whether the text contains letters and none of them
// are lowercase.
func isAllCapsText(s string) bool {
	hasLetter := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			hasLetter = true
			if unicode.IsLower(r) {
				return false
			}
		}
	}
	return hasLetter
}

func blockSize(b *ir.Block) float64 {
	if b.Style != nil {
		return b.Style.FontSize
	}
	return 0
}

func styleFont(b *ir.Block) string {
	if b.Style != nil {
		return b.Style.FontName
	}
	return ""
}

// --- lists -----------------------------------------------------------------

var (
	bulletRe = regexp.MustCompile(`^([•◦▪‣·]|[-–*])\s+`)
	enumRe   = regexp.MustCompile(`^(\d{1,3}[.)]|[a-z][.)]|[ivxlIVXL]{1,5}[.)]|\(\d{1,3}\)|\([a-z]\))\s+`)
)

// listMarker returns the marker prefix if the text starts like a list item.
func listMarker(text string) string {
	if m := bulletRe.FindString(text); m != "" {
		return m
	}
	if m := enumRe.FindString(text); m != "" {
		// Guard against prose like "2024. It was..." - enumerators are short.
		return m
	}
	return ""
}

// groupLists merges consecutive marker-prefixed blocks into List blocks
// with ListItem children, using X offset to infer nesting.
func groupLists(blocks []*ir.Block) []*ir.Block {
	var out []*ir.Block
	i := 0
	for i < len(blocks) {
		marker := ""
		if blocks[i].Type == ir.Paragraph {
			marker = listMarker(blocks[i].Text)
		}
		if marker == "" {
			out = append(out, blocks[i])
			i++
			continue
		}
		ordered := enumRe.MatchString(blocks[i].Text) && !bulletRe.MatchString(blocks[i].Text)
		j := i
		var items []*ir.Block
		for j < len(blocks) && blocks[j].Type == ir.Paragraph {
			m := listMarker(blocks[j].Text)
			if m == "" {
				break
			}
			item := blocks[j]
			item.Type = ir.ListItem
			orig := item.Text
			after := strings.TrimLeft(strings.TrimPrefix(orig, strings.TrimRight(m, " ")), " ")
			item.Text = strings.TrimSpace(after)
			if removed := len(orig) - len(after); removed > 0 && len(item.Spans) > 0 {
				item.Spans = trimSpanBytes(item.Spans, removed)
			}
			if len(item.Spans) == 0 {
				item.Spans = []ir.Span{{Text: item.Text, Style: item.Style}}
			}
			item.Confidence = 0.8
			items = append(items, item)
			j++
		}
		list := &ir.Block{
			Type:       ir.List,
			Children:   nestByIndent(items),
			Confidence: 0.8,
			Metadata:   map[string]any{"ordered": ordered},
		}
		out = append(out, list)
		i = j
	}
	return out
}

// trimSpanBytes drops the first n bytes of text across a span sequence,
// removing spans that become empty.
func trimSpanBytes(spans []ir.Span, n int) []ir.Span {
	out := make([]ir.Span, 0, len(spans))
	for _, s := range spans {
		if n >= len(s.Text) {
			n -= len(s.Text)
			continue
		}
		if n > 0 {
			s.Text = s.Text[n:]
			n = 0
		}
		out = append(out, s)
	}
	return out
}

// nestByIndent turns a flat run of list items into a nested structure using
// their X offsets: items indented > half a font size beyond the previous
// tier become a child list of the preceding item.
func nestByIndent(items []*ir.Block) []*ir.Block {
	if len(items) < 2 {
		return items
	}
	baseX := items[0].BBox
	var top []*ir.Block
	for _, it := range items {
		if baseX != nil && it.BBox != nil && it.BBox.X > baseX.X+6 && len(top) > 0 {
			parent := top[len(top)-1]
			var sub *ir.Block
			if n := len(parent.Children); n > 0 && parent.Children[n-1].Type == ir.List {
				sub = parent.Children[n-1]
			} else {
				sub = &ir.Block{Type: ir.List, Confidence: 0.8, Metadata: map[string]any{"ordered": false}, Level: 1}
				parent.Children = append(parent.Children, sub)
			}
			it.Level = 1
			sub.Children = append(sub.Children, it)
			continue
		}
		top = append(top, it)
	}
	return top
}

// --- page furniture ----------------------------------------------------------

var pageNumRe = regexp.MustCompile(`^(?i)(page\s+)?[-–—]?\s*(\d{1,4}|[ivxlcdm]{1,7})\s*[-–—]?(\s+of\s+\d{1,4})?$`)

// furnitureIndex knows which normalized texts repeat across pages in the
// margin bands, marking them as running headers/footers.
type furnitureIndex struct {
	repeated map[string]int
	pages    int
	bodySize float64
}

var digitsRe = regexp.MustCompile(`\d+`)

func normalizeFurniture(s string) string {
	return strings.ToLower(strings.TrimSpace(digitsRe.ReplaceAllString(s, "#")))
}

// detectFurniture scans margin bands (top/bottom 8% of each page) and
// counts how often each normalized line text appears across pages.
func detectFurniture(pages []*primitive.Page, pageLines [][]*line, bodySize float64) *furnitureIndex {
	idx := &furnitureIndex{repeated: map[string]int{}, pages: len(pages), bodySize: bodySize}
	for i, p := range pages {
		if p.Height <= 0 {
			continue
		}
		seen := map[string]bool{}
		for _, ln := range pageLines[i] {
			if !inMarginBand(p, ln) {
				continue
			}
			key := normalizeFurniture(ln.text)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			idx.repeated[key]++
		}
	}
	return idx
}

func inMarginBand(p *primitive.Page, ln *line) bool {
	band := p.Height * 0.08
	return ln.y+ln.h <= band || ln.y >= p.Height-band
}

var pageOfRe = regexp.MustCompile(`(?i)\bpage\s+\d{1,4}(\s+of\s+\d{1,4})?\b`)

// classify returns Header, Footer, PageNumber for furniture lines, or ""
// for body lines.
func (fi *furnitureIndex) classify(p *primitive.Page, ln *line) ir.BlockType {
	if p.Height <= 0 {
		return ""
	}
	words := len(strings.Fields(ln.text))
	if inMarginBand(p, ln) {
		top := ln.y+ln.h <= p.Height*0.08
		if pageNumRe.MatchString(strings.TrimSpace(ln.text)) && words <= 4 {
			return ir.PageNumber
		}
		threshold := fi.pages * 2 / 5
		if threshold < 2 {
			threshold = 2
		}
		if fi.repeated[normalizeFurniture(ln.text)] >= threshold {
			if top {
				return ir.Header
			}
			return ir.Footer
		}
	}
	// Positional fallback: repetition can never confirm furniture on
	// single-page documents (and misses one-off footers). Short lines
	// hugging the extreme margins are furniture; footers additionally
	// reveal themselves by "Page N of M" phrasing anywhere near the
	// bottom of the page.
	small := fi.bodySize <= 0 || ln.fontSize <= fi.bodySize*1.05
	headerSized := fi.bodySize <= 0 || ln.fontSize <= fi.bodySize*1.35
	if ln.y+ln.h <= p.Height*0.075 && words <= 12 && headerSized {
		return ir.Header
	}
	// Vertical margin stamps (arXiv identifiers, watermark sidebars) are
	// tall, narrow runs hugging the left or right edge.
	if p.Width > 0 && ln.h > 0.25*p.Height && ln.w < 0.06*p.Width &&
		(ln.x < 0.08*p.Width || ln.x+ln.w > 0.92*p.Width) {
		return ir.Header
	}
	if ln.y >= p.Height*0.95 && words <= 16 && small {
		return ir.Footer
	}
	if ln.y >= p.Height*0.85 && words <= 16 && pageOfRe.MatchString(ln.text) {
		return ir.Footer
	}
	return ""
}

// --- images & captions --------------------------------------------------------

var captionRe = regexp.MustCompile(`^(?i)(figure|fig\.|table|chart|diagram)\b`)

// insertImages places image blocks into the body flow by Y position and
// marks an adjacent short text block as its caption.
func insertImages(blocks []*ir.Block, images []primitive.Image) []*ir.Block {
	if len(images) == 0 {
		return blocks
	}
	imgs := make([]primitive.Image, len(images))
	copy(imgs, images)
	sort.SliceStable(imgs, func(i, j int) bool { return imgs[i].Y < imgs[j].Y })

	for _, im := range imgs {
		b := &ir.Block{
			Type:       ir.Image,
			BBox:       &ir.BBox{X: im.X, Y: im.Y, W: im.Width, H: im.Height},
			Confidence: 1.0,
			ImageData: &ir.ImageData{
				Name:   im.Name,
				MIME:   im.MIME,
				Width:  im.PixelWidth,
				Height: im.PixelHeight,
				Data:   im.Data,
			},
		}
		pos := len(blocks)
		for i, ex := range blocks {
			if ex.BBox != nil && ex.BBox.Y > im.Y {
				pos = i
				break
			}
		}
		blocks = append(blocks[:pos], append([]*ir.Block{b}, blocks[pos:]...)...)
		// Caption: the following block, if it looks like one and sits close.
		if pos+1 < len(blocks) {
			next := blocks[pos+1]
			if next.Type == ir.Paragraph && next.BBox != nil &&
				next.BBox.Y-(im.Y+im.Height) < 30 && captionRe.MatchString(next.Text) {
				next.Type = ir.Caption
				next.Confidence = 0.75
			}
		}
	}
	return blocks
}
