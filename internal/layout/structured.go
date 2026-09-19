package layout

import (
	"sort"
	"strconv"
	"strings"

	"cognita/internal/ir"
	"cognita/internal/primitive"
)

// structured.go turns a document's own declared logical structure (a tagged
// PDF /StructTreeRoot, surfaced as primitive.Document.StructTree) into IR
// blocks. When a document carries this structure, reading order and semantics
// are read as ground truth instead of guessed geometrically: the struct tree
// is walked in declared order, each element mapped to its IR block, and any
// on-page content the tree does not reference falls back to the heuristic
// engine so partial tagging never loses content. Struct-derived blocks are
// marked source="tag" with confidence 1.0; heuristic ones stay "inferred".

// structCoverageGate is the fraction of a document's non-artifact text (by
// character count) the struct tree must reference for the struct-driven path
// to be trusted. Below it the tags are too sparse or broken (e.g. a producer
// that wraps the whole page in one <P>), and the heuristic engine does better.
const structCoverageGate = 0.6

// useStructTree reports whether the document should be analyzed from its
// declared structure rather than geometrically.
func useStructTree(pd *primitive.Document) bool {
	if pd.StructTree == nil {
		return false
	}
	return structCoverage(pd) >= structCoverageGate
}

// structCoverage is the fraction of non-artifact text characters that the
// struct tree references through (page, MCID) pairs.
func structCoverage(pd *primitive.Document) float64 {
	ref := map[int]map[int]bool{}
	collectRefMCIDs(pd.StructTree, ref)
	var covered, total float64
	for _, p := range pd.Pages {
		set := ref[p.Number]
		for _, f := range p.Fragments {
			if f.Artifact || strings.TrimSpace(f.Text) == "" {
				continue
			}
			n := float64(len([]rune(f.Text)))
			total += n
			if f.MCID >= 0 && set != nil && set[f.MCID] {
				covered += n
			}
		}
	}
	if total == 0 {
		return 0
	}
	return covered / total
}

// collectRefMCIDs records every (page, MCID) the struct tree references.
func collectRefMCIDs(n *primitive.StructNode, out map[int]map[int]bool) {
	if n == nil {
		return
	}
	if n.Page > 0 && len(n.MCIDs) > 0 {
		set := out[n.Page]
		if set == nil {
			set = map[int]bool{}
			out[n.Page] = set
		}
		for _, m := range n.MCIDs {
			set[m] = true
		}
	}
	for _, c := range n.Children {
		collectRefMCIDs(c, out)
	}
}

// analyzeStructured fills doc.Pages[*].Blocks from pd.StructTree.
func analyzeStructured(doc *ir.Document, pd *primitive.Document) {
	sb := newStructBuilder(pd)
	sb.visit(pd.StructTree, 0)
	sb.assemble(doc)
}

type structBuilder struct {
	pd       *primitive.Document
	fragIdx  []map[int][]int // [pageIdx][mcid] -> fragment indices
	used     [][]bool        // [pageIdx][fragIdx]
	imgIdx   []map[int][]int // [pageIdx][mcid] -> image indices
	imgUsed  [][]bool
	out      [][]*ir.Block // struct blocks per page, in reading order
	bodySize float64
	tiers    []float64
	vocab    map[string]bool // hyphenated-compound set for dehyphenation
}

func newStructBuilder(pd *primitive.Document) *structBuilder {
	n := len(pd.Pages)
	sb := &structBuilder{
		pd:      pd,
		fragIdx: make([]map[int][]int, n),
		used:    make([][]bool, n),
		imgIdx:  make([]map[int][]int, n),
		imgUsed: make([][]bool, n),
		out:     make([][]*ir.Block, n),
	}
	pageLines := make([][]*line, n)
	for i, p := range pd.Pages {
		fm := map[int][]int{}
		for fi, f := range p.Fragments {
			if f.MCID >= 0 {
				fm[f.MCID] = append(fm[f.MCID], fi)
			}
		}
		sb.fragIdx[i] = fm
		sb.used[i] = make([]bool, len(p.Fragments))
		im := map[int][]int{}
		for ii, img := range p.Images {
			if img.MCID >= 0 {
				im[img.MCID] = append(im[img.MCID], ii)
			}
		}
		sb.imgIdx[i] = im
		sb.imgUsed[i] = make([]bool, len(p.Images))
		pageLines[i] = buildLines(p.Fragments)
	}
	sb.bodySize = documentBodySize(pageLines)
	sb.tiers = headingTiers(pageLines, sb.bodySize)
	sb.vocab = buildHyphenVocab(pd)
	return sb
}

// visit walks one structure node, emitting IR blocks. depth counts enclosing
// sectioning containers, used to level unnumbered <H> headings.
func (sb *structBuilder) visit(n *primitive.StructNode, depth int) {
	if n == nil {
		return
	}
	switch roleCategory(n.Role) {
	case catList:
		if b, pg := sb.buildList(n, depth); b != nil {
			sb.emit(pg, b)
		}
		return
	case catTable:
		if b, pg := sb.buildTable(n); b != nil {
			sb.emit(pg, b)
		}
		return
	case catFigure:
		sb.buildFigure(n)
		return
	case catHeading:
		sb.emitText(n, ir.Heading, headingLevelForRole(n.Role, depth))
	case catCaption:
		sb.emitText(n, ir.Caption, 0)
	case catCode:
		sb.emitText(n, ir.Code, 0)
	case catQuote:
		sb.emitText(n, ir.Quote, 0)
	case catPara:
		sb.emitText(n, ir.Paragraph, 0)
	case catGroup:
		if isSectionRole(n.Role) {
			depth++
		}
		// A grouping element that also holds direct/inline text emits it as a
		// paragraph before recursing into its block-level children.
		sb.emitText(n, ir.Paragraph, 0)
	}
	for _, c := range n.Children {
		if isInlineRole(c.Role) {
			continue // already folded into this node's text
		}
		sb.visit(c, depth)
	}
}

// emit appends a struct-derived block to a page's reading-order sequence.
func (sb *structBuilder) emit(page int, b *ir.Block) {
	if page < 1 || page > len(sb.out) {
		return
	}
	sb.out[page-1] = append(sb.out[page-1], b)
}

// emitText builds one paragraph-shaped block per page the node's text spans
// (usually one), typed and leveled as given. Text is gathered from the node's
// own marked content plus its inline descendants.
func (sb *structBuilder) emitText(n *primitive.StructNode, typ ir.BlockType, level int) {
	acc := map[int][]primitive.Fragment{}
	sb.collect(n, acc)
	for _, pg := range sortedKeysInt(acc) {
		b := paraFromFrags(acc[pg], sb.vocab)
		if b == nil {
			continue
		}
		b.Type = typ
		if level > 0 {
			b.Level = level
		}
		tagBlock(b)
		sb.emit(pg, b)
	}
}

// collect gathers a node's own marked-content fragments plus those of its
// inline descendants, keyed by page, marking each fragment consumed.
func (sb *structBuilder) collect(n *primitive.StructNode, acc map[int][]primitive.Fragment) {
	sb.gatherOwn(n, acc)
	for _, c := range n.Children {
		if isInlineRole(c.Role) {
			sb.collect(c, acc)
		}
	}
}

// gatherOwn appends a node's own marked-content fragments (its MCIDs on its
// page), marking them consumed.
func (sb *structBuilder) gatherOwn(n *primitive.StructNode, acc map[int][]primitive.Fragment) {
	if n.Page < 1 || n.Page > len(sb.pd.Pages) {
		return
	}
	pi := n.Page - 1
	frags := sb.pd.Pages[pi].Fragments
	for _, m := range n.MCIDs {
		for _, fi := range sb.fragIdx[pi][m] {
			if sb.used[pi][fi] {
				continue
			}
			sb.used[pi][fi] = true
			acc[n.Page] = append(acc[n.Page], frags[fi])
		}
	}
}

// --- lists ------------------------------------------------------------------

// buildList turns an <L> element into a List block whose items are its <LI>
// children; nested lists inside an item become child List blocks. Returns the
// block and the page of its first item.
func (sb *structBuilder) buildList(n *primitive.StructNode, depth int) (*ir.Block, int) {
	var items []*ir.Block
	ordered := false
	page := 0
	for _, c := range n.Children {
		switch roleCategory(c.Role) {
		case catListItem:
			item, ord, pg := sb.buildListItem(c, depth)
			if item == nil {
				continue
			}
			if page == 0 {
				page = pg
			}
			ordered = ordered || ord
			items = append(items, item)
		case catList:
			// A nested list directly under a list (no wrapping item).
			if b, pg := sb.buildList(c, depth+1); b != nil {
				if page == 0 {
					page = pg
				}
				items = append(items, b)
			}
		}
	}
	if len(items) == 0 {
		return nil, 0
	}
	list := &ir.Block{
		Type:       ir.List,
		Level:      depth,
		Children:   items,
		Confidence: 1.0,
		Metadata:   map[string]any{"ordered": ordered, "source": "tag"},
	}
	list.BBox = unionChildBBox(items)
	return list, pageOrOne(page)
}

// buildListItem builds one <LI> as a ListItem block. Its label (<Lbl>) decides
// ordered-vs-bullet and is dropped from the body text; nested lists become
// child blocks.
func (sb *structBuilder) buildListItem(n *primitive.StructNode, depth int) (*ir.Block, bool, int) {
	acc := map[int][]primitive.Fragment{}
	var nested []*primitive.StructNode
	ordered := false
	sb.gatherItem(n, acc, &nested, &ordered)

	var item *ir.Block
	for _, pg := range sortedKeysInt(acc) {
		b := paraFromFrags(acc[pg], sb.vocab)
		if b == nil {
			continue
		}
		b.Type = ir.ListItem
		b.Level = depth
		tagBlock(b)
		if item == nil {
			item = b
		} else {
			// Rare multi-page item: keep the overflow as a child paragraph.
			item.Children = append(item.Children, b)
		}
	}
	page := 0
	if item != nil && item.BBox != nil {
		page = firstPage(acc)
	}
	if item == nil {
		if len(nested) == 0 {
			return nil, ordered, 0
		}
		item = &ir.Block{Type: ir.ListItem, Level: depth, Confidence: 1.0,
			Metadata: map[string]any{"source": "tag"}}
	}
	for _, nl := range nested {
		if b, pg := sb.buildList(nl, depth+1); b != nil {
			if page == 0 {
				page = pg
			}
			item.Children = append(item.Children, b)
		}
	}
	return item, ordered, pageOrOne(page)
}

// gatherItem walks an <LI> subtree collecting body text (skipping the label),
// deferring nested lists, and reporting whether the label reads as an ordered
// enumerator.
func (sb *structBuilder) gatherItem(n *primitive.StructNode, acc map[int][]primitive.Fragment, nested *[]*primitive.StructNode, ordered *bool) {
	sb.gatherOwn(n, acc)
	for _, c := range n.Children {
		switch roleCategory(c.Role) {
		case catLbl:
			if labelIsOrdered(sb.labelText(c)) {
				*ordered = true
			}
		case catList:
			*nested = append(*nested, c)
		default:
			sb.gatherItem(c, acc, nested, ordered)
		}
	}
}

// labelText extracts the plain text of a list label element.
func (sb *structBuilder) labelText(n *primitive.StructNode) string {
	acc := map[int][]primitive.Fragment{}
	sb.collect(n, acc)
	var sb2 strings.Builder
	for _, pg := range sortedKeysInt(acc) {
		for _, f := range acc[pg] {
			sb2.WriteString(f.Text)
		}
	}
	return strings.TrimSpace(sb2.String())
}

func labelIsOrdered(label string) bool {
	if label == "" {
		return false
	}
	if bulletRe.MatchString(label) {
		return false
	}
	// A label is an enumerator if it matches the ordered marker pattern, with
	// or without a trailing delimiter.
	return enumRe.MatchString(label) || enumRe.MatchString(label+".") || enumRe.MatchString(label+" ")
}

// --- tables -----------------------------------------------------------------

// buildTable turns a <Table> element into a Table block. Rows come from <TR>
// children (directly, or inside <THead>/<TBody>/<TFoot> groups); cells from
// <TH>/<TD> with declared /ColSpan and /RowSpan.
func (sb *structBuilder) buildTable(n *primitive.StructNode) (*ir.Block, int) {
	var rows []*ir.TableRow
	var isHeader []bool
	page := 0

	addTR := func(tr *primitive.StructNode, forceHeader bool) {
		row, allHead, pg := sb.buildRow(tr)
		if row == nil {
			return
		}
		if page == 0 {
			page = pg
		}
		rows = append(rows, row)
		isHeader = append(isHeader, forceHeader || allHead)
	}

	for _, c := range n.Children {
		switch roleCategory(c.Role) {
		case catTableHead, catTableBody, catTableFoot:
			head := roleCategory(c.Role) == catTableHead
			for _, tr := range c.Children {
				if roleCategory(tr.Role) == catTR {
					addTR(tr, head)
				}
			}
		case catTR:
			addTR(c, false)
		}
	}
	if len(rows) == 0 {
		return nil, 0
	}
	headerRows := 0
	for _, h := range isHeader {
		if !h {
			break
		}
		headerRows++
	}
	table := &ir.Block{
		Type:       ir.Table,
		Confidence: 1.0,
		TableData:  &ir.TableData{Rows: rows, HeaderRows: headerRows},
		Metadata:   map[string]any{"source": "tag"},
	}
	table.BBox = tableBBox(rows)
	return table, pageOrOne(page)
}

// buildRow builds one <TR>. Returns the row, whether every cell is a header
// cell, and the row's page.
func (sb *structBuilder) buildRow(tr *primitive.StructNode) (*ir.TableRow, bool, int) {
	var cells []*ir.TableCell
	allHead := true
	page := 0
	for _, c := range tr.Children {
		cat := roleCategory(c.Role)
		if cat != catTH && cat != catTD {
			continue
		}
		if cat != catTH {
			allHead = false
		}
		acc := map[int][]primitive.Fragment{}
		sb.collect(c, acc)
		cell := &ir.TableCell{
			ColSpan: attrSpan(c, "ColSpan"),
			RowSpan: attrSpan(c, "RowSpan"),
		}
		for _, pg := range sortedKeysInt(acc) {
			if page == 0 {
				page = pg
			}
			if b := paraFromFrags(acc[pg], sb.vocab); b != nil {
				tagBlock(b)
				cell.Blocks = append(cell.Blocks, b)
			}
		}
		cells = append(cells, cell)
	}
	if len(cells) == 0 {
		return nil, false, 0
	}
	return &ir.TableRow{Cells: cells}, allHead, page
}

// --- figures ----------------------------------------------------------------

// buildFigure emits a <Figure> element: the raster image(s) it references, with
// the element's /Alt as alternate text. A figure with no raster (vector or
// text) falls back to a paragraph so its content is not lost.
func (sb *structBuilder) buildFigure(n *primitive.StructNode) {
	alt := ""
	if n.Attrs != nil {
		alt = n.Attrs["Alt"]
	}
	emitted := false
	if n.Page >= 1 && n.Page <= len(sb.pd.Pages) {
		pi := n.Page - 1
		imgs := sb.pd.Pages[pi].Images
		for _, m := range n.MCIDs {
			for _, ii := range sb.imgIdx[pi][m] {
				if sb.imgUsed[pi][ii] {
					continue
				}
				sb.imgUsed[pi][ii] = true
				sb.emit(n.Page, imageBlock(imgs[ii], alt))
				emitted = true
			}
		}
	}
	if emitted {
		return
	}
	// No raster: keep any text (e.g. a formula typeset as glyphs), else drop.
	acc := map[int][]primitive.Fragment{}
	sb.collect(n, acc)
	for _, pg := range sortedKeysInt(acc) {
		if b := paraFromFrags(acc[pg], sb.vocab); b != nil {
			b.Type = ir.Paragraph
			if alt != "" {
				b.Metadata = setMeta(b.Metadata, "alt", alt)
			}
			tagBlock(b)
			sb.emit(pg, b)
		}
	}
}

// --- assembly ---------------------------------------------------------------

// assemble finalizes each page: struct blocks in reading order, with untagged
// leftover content recovered heuristically and slotted in by position, unused
// images placed, and /Artifact content surfaced as declared furniture.
func (sb *structBuilder) assemble(doc *ir.Document) {
	for pi, p := range sb.pd.Pages {
		body := sb.out[pi]

		var leftover, artifacts []primitive.Fragment
		for fi, f := range p.Fragments {
			if sb.used[pi][fi] || strings.TrimSpace(f.Text) == "" {
				continue
			}
			if f.Artifact {
				artifacts = append(artifacts, f)
			} else {
				leftover = append(leftover, f)
			}
		}
		if len(leftover) > 0 {
			lb := groupBlocks(buildLines(leftover), sb.vocab)
			lb = classifyBlocks(lb, sb.bodySize, sb.tiers)
			lb = groupLists(lb)
			markSource(lb, "inferred")
			body = mergeByY(body, lb)
		}

		var imgs []primitive.Image
		for ii, im := range p.Images {
			if !sb.imgUsed[pi][ii] {
				imgs = append(imgs, im)
			}
		}
		body = insertImages(body, imgs)

		headers, footers := sb.furniture(p, artifacts)
		blocks := make([]*ir.Block, 0, len(headers)+len(body)+len(footers))
		blocks = append(blocks, headers...)
		blocks = append(blocks, body...)
		blocks = append(blocks, footers...)
		for _, b := range blocks {
			stripInternalMetadata(b)
		}
		doc.Pages[pi].Blocks = blocks
	}
}

// furniture classifies /Artifact lines into declared headers and footers by
// page band; artifacts elsewhere (watermarks, backgrounds) are dropped.
func (sb *structBuilder) furniture(p *primitive.Page, arts []primitive.Fragment) (headers, footers []*ir.Block) {
	if len(arts) == 0 || p.Height <= 0 {
		return nil, nil
	}
	for _, ln := range buildLines(arts) {
		switch {
		case ln.y+ln.h <= p.Height*0.15:
			headers = append(headers, furnitureFromLine(ln, ir.Header))
		case ln.y >= p.Height*0.85:
			footers = append(footers, furnitureFromLine(ln, ir.Footer))
		}
	}
	return headers, footers
}

func furnitureFromLine(ln *line, t ir.BlockType) *ir.Block {
	b := lineBlock(ln)
	b.Type = t
	tagBlock(b)
	return b
}

// --- helpers ----------------------------------------------------------------

// paraFromFrags renders a set of fragments into a single paragraph-shaped
// block, reusing the line/paragraph assembly (dehyphenation, styled spans).
func paraFromFrags(frags []primitive.Fragment, vocab map[string]bool) *ir.Block {
	lines := buildLines(frags)
	if len(lines) == 0 {
		return nil
	}
	return (&textBlock{lines: lines, vocab: vocab}).toBlock()
}

func imageBlock(im primitive.Image, alt string) *ir.Block {
	b := &ir.Block{
		Type:       ir.Image,
		BBox:       &ir.BBox{X: im.X, Y: im.Y, W: im.Width, H: im.Height},
		Confidence: 1.0,
		Metadata:   map[string]any{"source": "tag"},
		ImageData: &ir.ImageData{
			Name:    im.Name,
			MIME:    im.MIME,
			Width:   im.PixelWidth,
			Height:  im.PixelHeight,
			Data:    im.Data,
			AltText: alt,
		},
	}
	return b
}

// tagBlock marks a block as declared-structure derived.
func tagBlock(b *ir.Block) {
	b.Confidence = 1.0
	b.Metadata = setMeta(b.Metadata, "source", "tag")
}

// markSource records provenance on a block sequence (and list items) without
// overwriting a source already set.
func markSource(blocks []*ir.Block, src string) {
	for _, b := range blocks {
		if b.Metadata == nil || b.Metadata["source"] == nil {
			b.Metadata = setMeta(b.Metadata, "source", src)
		}
	}
}

func setMeta(m map[string]any, k string, v any) map[string]any {
	if m == nil {
		m = map[string]any{}
	}
	m[k] = v
	return m
}

func attrSpan(n *primitive.StructNode, key string) int {
	if n.Attrs == nil {
		return 0
	}
	if v, err := strconv.Atoi(n.Attrs[key]); err == nil && v > 1 {
		return v
	}
	return 0
}

func unionChildBBox(blocks []*ir.Block) *ir.BBox {
	var bb *ir.BBox
	for _, b := range blocks {
		bb = mergeBBox(bb, b.BBox)
	}
	return bb
}

func tableBBox(rows []*ir.TableRow) *ir.BBox {
	var bb *ir.BBox
	for _, r := range rows {
		for _, c := range r.Cells {
			for _, b := range c.Blocks {
				bb = mergeBBox(bb, b.BBox)
			}
		}
	}
	return bb
}

func mergeBBox(a, b *ir.BBox) *ir.BBox {
	if b == nil {
		return a
	}
	if a == nil {
		cp := *b
		return &cp
	}
	right := maxf(a.X+a.W, b.X+b.W)
	bottom := maxf(a.Y+a.H, b.Y+b.H)
	a.X = minf(a.X, b.X)
	a.Y = minf(a.Y, b.Y)
	a.W = right - a.X
	a.H = bottom - a.Y
	return a
}

func sortedKeysInt(m map[int][]primitive.Fragment) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}

func firstPage(m map[int][]primitive.Fragment) int {
	ks := sortedKeysInt(m)
	if len(ks) == 0 {
		return 0
	}
	return ks[0]
}

func pageOrOne(p int) int {
	if p < 1 {
		return 1
	}
	return p
}

// --- role taxonomy ----------------------------------------------------------

type roleCat int

const (
	catGroup roleCat = iota
	catPara
	catHeading
	catList
	catListItem
	catLbl
	catTable
	catTR
	catTH
	catTD
	catTableHead
	catTableBody
	catTableFoot
	catFigure
	catCaption
	catCode
	catQuote
	catInline
)

// roleCategory classifies a normalized structure role.
func roleCategory(role string) roleCat {
	switch role {
	case "H", "H1", "H2", "H3", "H4", "H5", "H6", "H7", "H8", "H9", "Title":
		return catHeading
	case "P", "Note":
		return catPara
	case "L":
		return catList
	case "LI":
		return catListItem
	case "Lbl":
		return catLbl
	case "Table":
		return catTable
	case "TR":
		return catTR
	case "TH":
		return catTH
	case "TD":
		return catTD
	case "THead":
		return catTableHead
	case "TBody":
		return catTableBody
	case "TFoot":
		return catTableFoot
	case "Figure", "Formula":
		return catFigure
	case "Caption":
		return catCaption
	case "Code":
		return catCode
	case "Quote", "BlockQuote":
		return catQuote
	case "Span", "Link", "Em", "Strong", "Sub", "Sup",
		"Reference", "BibEntry", "Annot", "Ruby", "RB", "RT", "RP",
		"Warichu", "WT", "WP", "LBody", "":
		return catInline
	default:
		return catGroup
	}
}

func isInlineRole(role string) bool { return roleCategory(role) == catInline }

func isSectionRole(role string) bool {
	switch role {
	case "Part", "Art", "Sect", "Div":
		return true
	}
	return false
}

// headingLevelForRole derives a heading level: explicit H1..H6 map directly;
// a bare <H> takes the sectioning depth (clamped to 1..6).
func headingLevelForRole(role string, depth int) int {
	if len(role) == 2 && role[0] == 'H' && role[1] >= '1' && role[1] <= '9' {
		lvl := int(role[1] - '0')
		if lvl > 6 {
			return 6
		}
		return lvl
	}
	if depth < 1 {
		return 1
	}
	if depth > 6 {
		return 6
	}
	return depth
}
