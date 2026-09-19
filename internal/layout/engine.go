// Package layout implements structure recovery over positioned primitives.
//
// The layout engine is the bridge between coordinate-based parsers (PDF,
// future OCR) and the IR: it consumes primitive fragments/images - knowing
// nothing about the source format - and produces structured blocks by
// grouping fragments into lines, lines into blocks, and classifying blocks
// (headings, lists, code, page furniture, tables). Every heuristic decision
// carries a confidence score below 1.0; explicit facts keep 1.0.
package layout

import (
	"sort"
	"strings"
	"time"

	"cognita/internal/ir"
	"cognita/internal/primitive"
)

// Engine converts primitive documents into IR. Safe for concurrent use.
type Engine struct{}

// New returns a layout engine with default heuristics.
func New() *Engine { return &Engine{} }

// Analyze runs the full layout pipeline over a primitive document.
func (e *Engine) Analyze(pd *primitive.Document) (*ir.Document, error) {
	doc := &ir.Document{
		Metadata:  mapMetadata(pd.Metadata),
		Pages:     make([]*ir.Page, 0, len(pd.Pages)),
		Fonts:     mapFontPrograms(pd.Fonts),
		Bookmarks: mapBookmarks(pd.Bookmarks),
	}
	// The high-fidelity text layer is only worth carrying when the source
	// embedded fonts to render it with.
	keepRuns := len(doc.Fonts) > 0

	// Decorations must be applied before any structure analysis so
	// underline/strikethrough/highlight styling reaches the fragments.
	for _, p := range pd.Pages {
		applyDecorations(p)
	}

	// Build every page's skeleton (geometry, preview, text layer, links);
	// blocks are filled either from the document's own declared structure
	// (tagged PDF) or by geometric structure recovery.
	for _, p := range pd.Pages {
		page := &ir.Page{
			Number: p.Number,
			Width:  p.Width,
			Height: p.Height,
			Unit:   "pt",
		}
		if pv := p.Preview; pv != nil {
			page.Preview = &ir.ImageData{
				Name:   pv.Name,
				MIME:   pv.MIME,
				Width:  pv.PixelWidth,
				Height: pv.PixelHeight,
				Data:   pv.Data,
			}
		}
		if keepRuns {
			page.TextRuns = textRuns(p.Fragments)
		}
		page.Links = mapLinks(p.Links)
		doc.Pages = append(doc.Pages, page)
	}

	if useStructTree(pd) {
		analyzeStructured(doc, pd)
	} else {
		e.analyzeHeuristic(doc, pd)
	}

	// Recovered vector graphics (charts/diagrams/logos) are inserted into
	// reading order regardless of which structural path ran.
	addVectorFigures(doc, pd)

	doc.Metadata.PageCount = len(doc.Pages)
	doc.AssignIDs()
	return doc, nil
}

// analyzeHeuristic fills each page's blocks by geometric structure recovery -
// the path for untagged documents, which is every format except tagged PDF.
func (e *Engine) analyzeHeuristic(doc *ir.Document, pd *primitive.Document) {
	// Line-group every page first: header/footer detection needs the whole
	// document before pages can be classified.
	pageLines := make([][]*line, len(pd.Pages))
	for i, p := range pd.Pages {
		pageLines[i] = buildLines(p.Fragments)
	}
	bodySize := documentBodySize(pageLines)
	tiers := headingTiers(pageLines, bodySize)
	furniture := detectFurniture(pd.Pages, pageLines, bodySize)
	vocab := buildHyphenVocab(pd)

	for i, p := range pd.Pages {
		blocks := e.analyzePage(p, pageLines[i], bodySize, tiers, furniture, vocab)
		markSource(blocks, "inferred")
		doc.Pages[i].Blocks = blocks
	}
}

// mapFontPrograms converts primitive font programs into their IR form.
func mapFontPrograms(fp []primitive.FontProgram) []*ir.FontProgram {
	if len(fp) == 0 {
		return nil
	}
	out := make([]*ir.FontProgram, 0, len(fp))
	for _, f := range fp {
		if len(f.Data) == 0 || f.Ref == "" {
			continue
		}
		out = append(out, &ir.FontProgram{Ref: f.Ref, Format: f.Format, Data: f.Data})
	}
	return out
}

// mapBookmarks converts the primitive bookmark forest into its IR form.
func mapBookmarks(bs []primitive.Bookmark) []*ir.Bookmark {
	if len(bs) == 0 {
		return nil
	}
	out := make([]*ir.Bookmark, 0, len(bs))
	for _, b := range bs {
		out = append(out, &ir.Bookmark{
			Title:    b.Title,
			Page:     b.Page,
			Children: mapBookmarks(b.Children),
		})
	}
	return out
}

// mapLinks converts primitive link annotations into IR links.
func mapLinks(ls []primitive.Link) []*ir.Link {
	if len(ls) == 0 {
		return nil
	}
	out := make([]*ir.Link, 0, len(ls))
	for _, l := range ls {
		out = append(out, &ir.Link{
			BBox: &ir.BBox{X: l.X, Y: l.Y, W: l.W, H: l.H},
			URI:  l.URI,
			Page: l.Page,
		})
	}
	return out
}

// textRuns captures each positioned fragment as a high-fidelity text run.
func textRuns(frags []primitive.Fragment) []*ir.TextRun {
	if len(frags) == 0 {
		return nil
	}
	out := make([]*ir.TextRun, 0, len(frags))
	for _, f := range frags {
		if f.Text == "" {
			continue
		}
		out = append(out, &ir.TextRun{
			X:        f.X,
			Baseline: f.Baseline,
			FontSize: f.FontSize,
			FontRef:  f.FontRef,
			Color:    f.Color,
			Text:     f.Text,
		})
	}
	return out
}

// analyzePage produces the ordered blocks of one page.
func (e *Engine) analyzePage(p *primitive.Page, lines []*line, bodySize float64, tiers []float64, furniture *furnitureIndex, vocab map[string]bool) []*ir.Block {
	var headers, footers, body []*ir.Block

	// Peel off page furniture before structural grouping.
	var bodyLines []*line
	kinds := make([]ir.BlockType, len(lines))
	for i, ln := range lines {
		kinds[i] = furniture.classify(p, ln)
	}
	extendHeaderRun(p, lines, kinds)
	markTrailingPageFooter(lines, kinds)
	extendFooterRunUpward(p, lines, kinds)
	for i, ln := range lines {
		switch kinds[i] {
		case ir.Header:
			headers = append(headers, furnitureBlock(ln, ir.Header))
		case ir.Footer:
			footers = append(footers, furnitureBlock(ln, ir.Footer))
		case ir.PageNumber:
			footers = append(footers, furnitureBlock(ln, ir.PageNumber))
		default:
			bodyLines = append(bodyLines, ln)
		}
	}

	// Columns are split at fragment level: side-by-side columns share
	// baselines, so lines must be rebuilt per column.
	var bodyFrags []primitive.Fragment
	for _, ln := range bodyLines {
		bodyFrags = append(bodyFrags, ln.frags...)
	}
	regions := segmentRegions(bodyFrags, p.Width)
	for ri, col := range regions {
		colLines := buildLines(col)
		tables, rest := extractTables(colLines, p.VRules)
		blocks := groupBlocks(rest, vocab)
		blocks = classifyBlocks(blocks, bodySize, tiers)
		blocks = groupLists(blocks)
		blocks = mergeByY(blocks, tables)
		// Record the physical column each block came from, but only when the
		// page actually splits into multiple regions (a real multi-column page).
		if len(regions) > 1 {
			for _, b := range blocks {
				setRegion(b, ri)
			}
		}
		body = append(body, blocks...)
	}
	body = insertImages(body, p.Images)
	// Semantic refinements over the assembled body: associate figure/table
	// captions and detect footnotes. Both only retype existing blocks.
	detectCaptions(body)
	detectFootnotes(body, p.Height, bodySize)

	out := make([]*ir.Block, 0, len(headers)+len(body)+len(footers))
	out = append(out, headers...)
	out = append(out, body...)
	out = append(out, footers...)
	for _, b := range out {
		stripInternalMetadata(b)
	}
	return out
}

// setRegion tags a block with the 0-based index of the physical column
// (region) it belongs to, so the canonical layer can surface columns.
func setRegion(b *ir.Block, region int) {
	if b.Metadata == nil {
		b.Metadata = map[string]any{}
	}
	b.Metadata["region"] = region
}

// stripInternalMetadata removes working keys the pipeline stashed on blocks
// before the IR leaves the engine.
func stripInternalMetadata(b *ir.Block) {
	delete(b.Metadata, "lines")
	if len(b.Metadata) == 0 {
		b.Metadata = nil
	}
	for _, c := range b.Children {
		stripInternalMetadata(c)
	}
	if b.TableData != nil {
		for _, row := range b.TableData.Rows {
			for _, cell := range row.Cells {
				for _, cb := range cell.Blocks {
					stripInternalMetadata(cb)
				}
			}
		}
	}
}

// mapMetadata lifts well-known primitive metadata keys into typed fields.
func mapMetadata(m map[string]string) ir.Metadata {
	md := ir.Metadata{}
	custom := map[string]any{}
	for _, k := range sortedKeys(m) {
		v := m[k]
		if v == "" {
			continue
		}
		switch k {
		case "title":
			md.Title = v
		case "author":
			md.Author = v
		case "subject":
			md.Subject = v
		case "keywords":
			md.Keywords = v
		case "creator":
			md.Creator = v
		case "producer":
			md.Producer = v
		case "language":
			md.Language = v
		case "created":
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				md.CreatedAt = &t
			} else {
				custom[k] = v
			}
		case "modified":
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				md.ModifiedAt = &t
			} else {
				custom[k] = v
			}
		default:
			custom[k] = v
		}
	}
	if len(custom) > 0 {
		md.Custom = custom
	}
	return md
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// extendHeaderRun grows a detected page header downward: letterheads and
// classification banners are often several stacked short lines, of which
// only the first sits inside the extreme top band. A body line directly
// below a header line joins the header while it stays short, close,
// within the top 12% of the page and visually consistent with the header
// (a style change marks the start of real content, e.g. an underlined
// section heading below a plain letterhead). Lines must be in reading
// order.
func extendHeaderRun(p *primitive.Page, lines []*line, kinds []ir.BlockType) {
	if p.Height <= 0 {
		return
	}
	for i := 1; i < len(lines); i++ {
		if kinds[i] != "" || kinds[i-1] != ir.Header {
			continue
		}
		ln, prev := lines[i], lines[i-1]
		short := len(strings.Fields(ln.text)) <= 16
		inBand := ln.y+ln.h <= p.Height*0.12
		close := ln.y-(prev.y+prev.h) < 1.6*maxf(prev.h, ln.h)
		if short && inBand && close && sameLineLook(prev, ln) {
			kinds[i] = ir.Header
		}
	}
}

// extendFooterRunUpward grows a detected page footer upward: multi-line
// footers (file stamps, disclaimers) often have only their last line in
// the extreme bottom band. Mirrors extendHeaderRun.
func extendFooterRunUpward(p *primitive.Page, lines []*line, kinds []ir.BlockType) {
	if p.Height <= 0 {
		return
	}
	for i := len(lines) - 2; i >= 0; i-- {
		below := kinds[i+1]
		if kinds[i] != "" || (below != ir.Footer && below != ir.PageNumber) {
			continue
		}
		ln, next := lines[i], lines[i+1]
		short := len(strings.Fields(ln.text)) <= 16
		inBand := ln.y >= p.Height*0.88
		close := next.y-(ln.y+ln.h) < 1.6*maxf(next.h, ln.h)
		if short && inBand && close && sameLineLook(next, ln) {
			kinds[i] = ir.Footer
		}
	}
}

// markTrailingPageFooter classifies the page's last text line as a footer
// when it carries "Page N [of M]" phrasing. Pages whose content stops well
// above the bottom margin still end with their footer line, so absolute
// position bands cannot catch it.
func markTrailingPageFooter(lines []*line, kinds []ir.BlockType) {
	last, lastY := -1, 0.0
	for i, ln := range lines {
		if kinds[i] != "" {
			continue
		}
		if last == -1 || ln.y > lastY {
			last, lastY = i, ln.y
		}
	}
	if last == -1 {
		return
	}
	ln := lines[last]
	if len(strings.Fields(ln.text)) <= 16 && pageOfRe.MatchString(ln.text) {
		kinds[last] = ir.Footer
	}
}

// sameLineLook reports whether line b can continue a header run that line
// a belongs to. A line that gains underline reads as a section heading
// (start of content), as does a materially different font size; losing
// emphasis is normal within stacked letterhead lines.
func sameLineLook(a, b *line) bool {
	if lineUnderlined(b) && !lineUnderlined(a) {
		return false
	}
	if a.fontSize > 0 && b.fontSize > 0 && absf(a.fontSize-b.fontSize) > 0.15*maxf(a.fontSize, b.fontSize) {
		return false
	}
	return true
}

// lineUnderlined reports whether the majority of a line's characters are
// underlined.
func lineUnderlined(l *line) bool {
	total, under := 0, 0
	for _, f := range l.frags {
		total += len(f.Text)
		if f.Underline {
			under += len(f.Text)
		}
	}
	return total > 0 && under*2 > total
}

// furnitureBlock wraps a header/footer/page-number line as an IR block.
func furnitureBlock(ln *line, t ir.BlockType) *ir.Block {
	b := lineBlock(ln)
	b.Type = t
	b.Confidence = 0.8
	return b
}

// lineBlock converts a single line into a paragraph-shaped block.
func lineBlock(ln *line) *ir.Block {
	spans := ln.spans
	if len(spans) == 0 {
		spans = []ir.Span{{Text: ln.text, Style: ln.style()}}
	}
	return &ir.Block{
		Type:       ir.Paragraph,
		Text:       ln.text,
		Spans:      spans,
		Style:      ln.style(),
		BBox:       ln.bbox(),
		Confidence: 1.0,
	}
}

func isBlank(s string) bool { return strings.TrimSpace(s) == "" }
