// Package chunk splits documents into retrieval-ready chunks for RAG systems.
// Chunks are a DERIVED representation: they are produced from the canonical
// Document projection (internal/canonical), never from a separate parse. The
// splitter is structure-aware — it never splits inside an element except for
// oversized paragraphs (split at sentence boundaries), keeps tables and lists
// intact, grounds each chunk to its section and source blocks, and links
// chunks into a sequence. Because it consumes the canonical IR, it works
// identically for every source format.
package chunk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"cognita/internal/canonical"
	"cognita/internal/ir"
)

// Options tunes the splitter.
type Options struct {
	// MaxChars is the target maximum chunk size in characters (default 2000,
	// roughly 500 tokens).
	MaxChars int
	// Overlap prepends up to this many characters of trailing sentences
	// from the previous chunk (default 0).
	Overlap int
}

func (o Options) withDefaults() Options {
	if o.MaxChars <= 0 {
		o.MaxChars = 2000
	}
	if o.MaxChars < 200 {
		o.MaxChars = 200
	}
	if o.Overlap < 0 {
		o.Overlap = 0
	}
	if o.Overlap > o.MaxChars/2 {
		o.Overlap = o.MaxChars / 2
	}
	return o
}

// Chunk is one retrieval unit — a self-describing RAG record: the text plus
// enough metadata to filter, cite, ground, and expand context around it.
type Chunk struct {
	// ID is deterministic: "c0", "c1", ... in document order.
	ID string `json:"id"`
	// Index is the 0-based position of this chunk in the document.
	Index int `json:"index"`
	// Text is the chunk content, with the heading breadcrumb prepended as
	// context when present.
	Text string `json:"text"`

	// DocumentID / DocumentTitle carry provenance for citation.
	DocumentID    string `json:"document_id,omitempty"`
	DocumentTitle string `json:"document_title,omitempty"`

	// HeadingPath is the chunk's section breadcrumb (outermost section title
	// first), derived from the canonical section hierarchy — not a text scan.
	// Section is the innermost section title; Anchor its slug; SectionID the
	// canonical section element it belongs to.
	HeadingPath []string `json:"heading_path,omitempty"`
	Section     string   `json:"section,omitempty"`
	Anchor      string   `json:"anchor,omitempty"`
	SectionID   string   `json:"section_id,omitempty"`

	// Pages lists the 1-based pages the chunk spans; PageStart/PageEnd bound
	// them; BBox is the union region when the chunk lives on a single page
	// (so it can be highlighted on the page image).
	Pages     []int    `json:"pages,omitempty"`
	PageStart int      `json:"page_start,omitempty"`
	PageEnd   int      `json:"page_end,omitempty"`
	BBox      *ir.BBox `json:"bbox,omitempty"`

	// ElementIDs are the canonical elements this chunk was built from;
	// BlockIDs the underlying source IR blocks; BlockTypes the distinct kinds.
	ElementIDs []string `json:"element_ids,omitempty"`
	BlockIDs   []string `json:"block_ids,omitempty"`
	BlockTypes []string `json:"block_types,omitempty"`
	HasTable   bool     `json:"has_table,omitempty"`
	HasCode    bool     `json:"has_code,omitempty"`

	// Chars/Tokens budget the chunk; OverlapChars is how much leading text is
	// carried from the previous chunk.
	Chars        int `json:"chars"`
	Tokens       int `json:"tokens"`
	OverlapChars int `json:"overlap_chars,omitempty"`

	Language    string `json:"language,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`

	// PrevID / NextID link chunks so a caller can expand context.
	PrevID string `json:"prev_id,omitempty"`
	NextID string `json:"next_id,omitempty"`
}

// Split chunks an IR document by first projecting it to the canonical
// representation, so chunks and the canonical JSON share one source of truth.
func Split(doc *ir.Document, opts Options) []Chunk {
	return SplitCanonical(canonical.Assemble(doc), opts)
}

// SplitCanonical chunks an already-assembled canonical document. Page furniture
// is excluded; headings segment chunks and become section breadcrumbs.
func SplitCanonical(cdoc *canonical.Document, opts Options) []Chunk {
	opts = opts.withDefaults()
	s := &splitter{
		opts:     opts,
		docID:    cdoc.Document.ID,
		docTitle: cdoc.Document.Title,
		language: cdoc.Metadata.Language,
		sections: map[string]*canonical.Element{},
	}
	byID := make(map[string]*canonical.Element, len(cdoc.Elements))
	for _, e := range cdoc.Elements {
		byID[e.ID] = e
		if e.Type == "section" {
			s.sections[e.ID] = e
		}
	}
	for _, p := range cdoc.Pages {
		for _, id := range p.Elements {
			if e := byID[id]; e != nil {
				s.element(e)
			}
		}
	}
	s.flush()
	for i := range s.chunks {
		s.chunks[i].Index = i
		if i > 0 {
			s.chunks[i].PrevID = s.chunks[i-1].ID
		}
		if i < len(s.chunks)-1 {
			s.chunks[i].NextID = s.chunks[i+1].ID
		}
	}
	return s.chunks
}

type pendingUnit struct {
	text      string
	elemID    string
	blockIDs  []string
	page      int
	etype     string
	bbox      *ir.BBox
	sectionID string
}

type splitter struct {
	opts     Options
	docID    string
	docTitle string
	language string
	sections map[string]*canonical.Element
	chunks   []Chunk
	pending  []pendingUnit
	pendingN int
	carry    string
}

// element routes one canonical element into the splitter.
func (s *splitter) element(e *canonical.Element) {
	switch e.Type {
	case "section", "header", "footer", "page_number":
		return // sections are structural; furniture is not retrievable body
	case "heading":
		s.flush() // a new heading starts a new chunk; breadcrumb comes from sections
		return
	case "table":
		s.add(tableRetrievalText(e), e)
	case "list":
		s.add(listText(e.List, 0), e)
	case "figure", "image":
		if e.Caption != "" {
			s.add(e.Caption, e)
		}
	default:
		text := strings.TrimSpace(e.Text)
		if text == "" {
			return
		}
		if len(text) > s.opts.MaxChars {
			for _, part := range splitSentences(text, s.opts.MaxChars) {
				s.add(part, e)
			}
			return
		}
		s.add(text, e)
	}
}

// add appends one text unit, flushing first when it would overflow.
func (s *splitter) add(text string, e *canonical.Element) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if s.pendingN > 0 && s.pendingN+len(text) > s.opts.MaxChars {
		s.flush()
	}
	var blockIDs []string
	if e.Source != nil {
		blockIDs = e.Source.BlockIDs
	}
	s.pending = append(s.pending, pendingUnit{
		text: text, elemID: e.ID, blockIDs: blockIDs, page: e.Page,
		etype: e.Type, bbox: e.BBox, sectionID: e.SectionID,
	})
	s.pendingN += len(text)
}

// flush emits the pending units as one chunk.
func (s *splitter) flush() {
	if len(s.pending) == 0 {
		return
	}
	sectionID := s.pending[0].sectionID
	path := s.breadcrumb(sectionID)

	var sb strings.Builder
	if len(path) > 0 {
		sb.WriteString(strings.Join(path, " > "))
		sb.WriteString("\n\n")
	}
	overlapChars := 0
	if s.carry != "" {
		sb.WriteString(s.carry)
		sb.WriteString(" ")
		overlapChars = len(s.carry)
	}

	var elemIDs, ids, types []string
	var pages []int
	seenType := map[string]bool{}
	seenBlock := map[string]bool{}
	var hasTable, hasCode bool
	for i, p := range s.pending {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(p.text)
		elemIDs = append(elemIDs, p.elemID)
		for _, bid := range p.blockIDs {
			if !seenBlock[bid] {
				seenBlock[bid] = true
				ids = append(ids, bid)
			}
		}
		if len(pages) == 0 || pages[len(pages)-1] != p.page {
			pages = append(pages, p.page)
		}
		if !seenType[p.etype] {
			seenType[p.etype] = true
			types = append(types, p.etype)
		}
		switch p.etype {
		case "table":
			hasTable = true
		case "code":
			hasCode = true
		}
	}
	text := sb.String()
	sum := sha256.Sum256([]byte(text))

	c := Chunk{
		ID:            fmt.Sprintf("c%d", len(s.chunks)),
		Text:          text,
		DocumentID:    s.docID,
		DocumentTitle: s.docTitle,
		HeadingPath:   path,
		SectionID:     sectionID,
		Pages:         pages,
		ElementIDs:    elemIDs,
		BlockIDs:      ids,
		BlockTypes:    types,
		HasTable:      hasTable,
		HasCode:       hasCode,
		Chars:         len(text),
		Tokens:        (len(text) + 3) / 4,
		OverlapChars:  overlapChars,
		Language:      s.language,
		ContentHash:   hex.EncodeToString(sum[:8]),
	}
	if len(path) > 0 {
		c.Section = path[len(path)-1]
		c.Anchor = ir.Slug(c.Section)
	}
	if len(pages) > 0 {
		c.PageStart = pages[0]
		c.PageEnd = pages[len(pages)-1]
	}
	c.BBox = s.unionBBox()
	s.chunks = append(s.chunks, c)

	if s.opts.Overlap > 0 {
		s.carry = tailSentences(s.pending[len(s.pending)-1].text, s.opts.Overlap)
	}
	s.pending = nil
	s.pendingN = 0
}

// breadcrumb returns the section titles from the outermost ancestor down to the
// given section, derived structurally from the canonical hierarchy.
func (s *splitter) breadcrumb(sectionID string) []string {
	var titles []string
	seen := map[string]bool{}
	for id := sectionID; id != ""; {
		sec := s.sections[id]
		if sec == nil || seen[id] {
			break
		}
		seen[id] = true
		if t := strings.TrimSpace(sec.Title); t != "" {
			titles = append(titles, t)
		}
		id = sec.ParentID
	}
	// Collected innermost-first; reverse to outermost-first.
	for i, j := 0, len(titles)-1; i < j; i, j = i+1, j-1 {
		titles[i], titles[j] = titles[j], titles[i]
	}
	return titles
}

// unionBBox returns the bounding box enclosing the pending units when they all
// lie on one page (so it maps to that page's image); otherwise nil.
func (s *splitter) unionBBox() *ir.BBox {
	var page int
	var x0, y0, x1, y1 float64
	found := false
	for _, p := range s.pending {
		if p.bbox == nil {
			continue
		}
		if !found {
			page = p.page
			x0, y0 = p.bbox.X, p.bbox.Y
			x1, y1 = p.bbox.X+p.bbox.W, p.bbox.Y+p.bbox.H
			found = true
			continue
		}
		if p.page != page {
			return nil // spans pages — a single bbox is meaningless
		}
		x0 = min(x0, p.bbox.X)
		y0 = min(y0, p.bbox.Y)
		x1 = max(x1, p.bbox.X+p.bbox.W)
		y1 = max(y1, p.bbox.Y+p.bbox.H)
	}
	if !found {
		return nil
	}
	return &ir.BBox{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// tableRetrievalText linearizes a structured table into a retrieval-friendly
// form ("Column: value" per cell, grouped by row) instead of flattening it into
// undifferentiated prose. The structured table is retained separately in the IR.
func tableRetrievalText(e *canonical.Element) string {
	if e.Table == nil || len(e.Table.Rows) == 0 {
		return ""
	}
	cols := e.Table.Columns
	name := func(i int) string {
		if i < len(cols) && cols[i].Name != "" {
			return cols[i].Name
		}
		return ""
	}
	start := 0
	if e.Table.HeaderRows > 0 {
		start = e.Table.HeaderRows // header rows become the keys, not rows of text
	}
	var rows []string
	for ri := start; ri < len(e.Table.Rows); ri++ {
		row := e.Table.Rows[ri]
		var lines []string
		for _, c := range row.Cells {
			val := strings.ReplaceAll(strings.TrimSpace(c.Text), "\n", " ")
			if val == "" {
				continue
			}
			key := name(c.Column)
			if key == "" || c.Column == 0 {
				lines = append(lines, val) // row label / unlabeled column
			} else {
				lines = append(lines, key+": "+val)
			}
		}
		if len(lines) > 0 {
			rows = append(rows, strings.Join(lines, "\n"))
		}
	}
	return strings.Join(rows, "\n\n")
}

// listText renders a (possibly nested) list as indented bullet lines.
func listText(l *canonical.List, depth int) string {
	if l == nil {
		return ""
	}
	var b strings.Builder
	writeItems(&b, l.Items, depth)
	return strings.TrimRight(b.String(), "\n")
}

func writeItems(b *strings.Builder, items []canonical.ListItem, depth int) {
	indent := strings.Repeat("  ", depth)
	for _, it := range items {
		b.WriteString(indent)
		b.WriteString("- ")
		b.WriteString(strings.ReplaceAll(strings.TrimSpace(it.Text), "\n", " "))
		b.WriteByte('\n')
		if len(it.Children) > 0 {
			writeItems(b, it.Children, depth+1)
		}
	}
}

// splitSentences breaks text into pieces of at most maxChars, preferring
// sentence boundaries and falling back to word boundaries.
func splitSentences(text string, maxChars int) []string {
	var out []string
	for len(text) > maxChars {
		cut := lastBoundary(text[:maxChars])
		if cut <= 0 {
			cut = maxChars
		}
		out = append(out, strings.TrimSpace(text[:cut]))
		text = strings.TrimSpace(text[cut:])
	}
	if text != "" {
		out = append(out, text)
	}
	return out
}

// lastBoundary finds the last sentence end (". ", "? ", "! ") in s, or the
// last space when no sentence end exists.
func lastBoundary(s string) int {
	best := -1
	for _, sep := range []string{". ", "? ", "! ", ".\n", "?\n", "!\n"} {
		if i := strings.LastIndex(s, sep); i > best {
			best = i + len(sep)
		}
	}
	if best > 0 {
		return best
	}
	return strings.LastIndexByte(s, ' ')
}

// tailSentences returns up to maxChars of complete trailing sentences.
func tailSentences(text string, maxChars int) string {
	if len(text) <= maxChars {
		return text
	}
	tail := text[len(text)-maxChars:]
	for _, sep := range []string{". ", "? ", "! "} {
		if i := strings.Index(tail, sep); i >= 0 {
			return strings.TrimSpace(tail[i+len(sep):])
		}
	}
	if i := strings.IndexByte(tail, ' '); i >= 0 {
		return strings.TrimSpace(tail[i+1:])
	}
	return strings.TrimSpace(tail)
}
