// Package chunk splits IR documents into retrieval-ready chunks for RAG
// systems. Unlike naive fixed-window chunking, it is structure-aware: it
// never splits inside a block except for oversized paragraphs (split at
// sentence boundaries), keeps tables and list items intact, carries the
// heading path as a breadcrumb, and records the source pages and block IDs
// so answers can be grounded back to the document. It consumes only the IR
// and therefore works identically for every source format.
package chunk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/cognita/cognita/internal/ir"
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

	// HeadingPath is the stack of headings in force where the chunk starts,
	// outermost first; Section is its innermost heading; Anchor its slug.
	HeadingPath []string `json:"heading_path,omitempty"`
	Section     string   `json:"section,omitempty"`
	Anchor      string   `json:"anchor,omitempty"`

	// Pages lists the 1-based pages the chunk spans; PageStart/PageEnd bound
	// them; BBox is the union region when the chunk lives on a single page
	// (so it can be highlighted on the page image).
	Pages     []int    `json:"pages,omitempty"`
	PageStart int      `json:"page_start,omitempty"`
	PageEnd   int      `json:"page_end,omitempty"`
	BBox      *ir.BBox `json:"bbox,omitempty"`

	// BlockIDs are the source IR blocks; BlockTypes the distinct kinds present.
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

// Split chunks a document. Page furniture (headers, footers, page numbers)
// is excluded; headings both segment chunks and become breadcrumbs.
func Split(doc *ir.Document, opts Options) []Chunk {
	opts = opts.withDefaults()
	s := &splitter{
		opts:     opts,
		docID:    doc.ID,
		docTitle: doc.Metadata.Title,
		language: doc.Metadata.Language,
	}
	for _, page := range doc.Pages {
		for _, b := range page.Blocks {
			s.block(b, page.Number)
		}
	}
	s.flush()
	// Link chunks into a sequence so callers can expand context.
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

type pendingBlock struct {
	text  string
	id    string
	page  int
	btype ir.BlockType
	bbox  *ir.BBox
}

type splitter struct {
	opts     Options
	docID    string
	docTitle string
	language string
	chunks   []Chunk
	pending  []pendingBlock
	pendingN int      // total chars pending
	headings []string // heading text by level index
	carry    string   // overlap text carried into the next chunk
}

// block routes one block (recursively for containers) into the splitter.
func (s *splitter) block(b *ir.Block, page int) {
	switch b.Type {
	case ir.Header, ir.Footer, ir.PageNumber:
		return
	case ir.Heading:
		// A heading closes the current chunk and updates the breadcrumb.
		s.flush()
		s.setHeading(b.Level, b.Text)
		return
	case ir.List:
		for _, item := range b.Children {
			s.block(item, page)
		}
		return
	case ir.ListItem:
		s.add("- "+strings.ReplaceAll(b.Text, "\n", " "), b, page)
		for _, c := range b.Children {
			s.block(c, page)
		}
		return
	case ir.Table:
		s.add(tableText(b), b, page)
		return
	case ir.Image:
		return // no retrievable text
	default:
		text := strings.TrimSpace(b.Text)
		if text == "" {
			return
		}
		if len(text) > s.opts.MaxChars {
			for _, part := range splitSentences(text, s.opts.MaxChars) {
				s.add(part, b, page)
			}
			return
		}
		s.add(text, b, page)
	}
}

// add appends one text unit, flushing first when it would overflow.
func (s *splitter) add(text string, b *ir.Block, page int) {
	if text == "" {
		return
	}
	if s.pendingN > 0 && s.pendingN+len(text) > s.opts.MaxChars {
		s.flush()
	}
	s.pending = append(s.pending, pendingBlock{text: text, id: b.ID, page: page, btype: b.Type, bbox: b.BBox})
	s.pendingN += len(text)
}

// flush emits the pending blocks as one chunk.
func (s *splitter) flush() {
	if len(s.pending) == 0 {
		return
	}
	var sb strings.Builder
	path := s.headingPath()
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
	var ids []string
	var pages []int
	var types []string
	seenType := map[ir.BlockType]bool{}
	var hasTable, hasCode bool
	for i, p := range s.pending {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(p.text)
		ids = append(ids, p.id)
		if len(pages) == 0 || pages[len(pages)-1] != p.page {
			pages = append(pages, p.page)
		}
		if !seenType[p.btype] {
			seenType[p.btype] = true
			types = append(types, string(p.btype))
		}
		switch p.btype {
		case ir.Table:
			hasTable = true
		case ir.Code:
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
		Pages:         pages,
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

// unionBBox returns the bounding box enclosing the pending blocks when they
// all lie on one page (so it maps to that page's image); otherwise nil.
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

func (s *splitter) setHeading(level int, text string) {
	if level < 1 {
		level = 1
	}
	if level > len(s.headings)+1 {
		level = len(s.headings) + 1
	}
	s.headings = append(s.headings[:level-1], text)
}

func (s *splitter) headingPath() []string {
	if len(s.headings) == 0 {
		return nil
	}
	out := make([]string, len(s.headings))
	copy(out, s.headings)
	return out
}

// tableText flattens a table into tab-separated rows.
func tableText(b *ir.Block) string {
	if b.TableData == nil {
		return ""
	}
	var rows []string
	for _, row := range b.TableData.Rows {
		cells := make([]string, len(row.Cells))
		for i, c := range row.Cells {
			cells[i] = strings.ReplaceAll(c.CellText(), "\n", " ")
		}
		rows = append(rows, strings.Join(cells, "\t"))
	}
	return strings.Join(rows, "\n")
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
	// Start at the first sentence boundary inside the tail.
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
