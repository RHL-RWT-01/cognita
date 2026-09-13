package ir

import "strings"

// SourceSpan maps a character range of the canonical plain-text serialization
// back to its origin in the document — the block, page and bounding box it came
// from. It is the document's "source map": a decompiled text can be grounded to
// the exact region of the original page.
type SourceSpan struct {
	BlockID string    `json:"block_id"`
	Type    BlockType `json:"type"`
	Page    int       `json:"page"`
	BBox    *BBox     `json:"bbox,omitempty"`
	// Start and End are byte offsets (inclusive-exclusive) into the text
	// returned alongside these spans.
	Start int `json:"start"`
	End   int `json:"end"`
}

// SourceMap returns the document's canonical plain text plus a source map: for
// every text-bearing block, the character range it occupies and where it lives
// on the page. Blocks are visited in reading order; the text and spans are
// produced together so the offsets are always self-consistent.
func (d *Document) SourceMap() (string, []SourceSpan) {
	var b strings.Builder
	var spans []SourceSpan
	d.walk(func(bl *Block, page int) {
		text := strings.TrimSpace(bl.Text)
		if text == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		start := b.Len()
		b.WriteString(text)
		spans = append(spans, SourceSpan{
			BlockID: bl.ID,
			Type:    bl.Type,
			Page:    page,
			BBox:    bl.BBox,
			Start:   start,
			End:     b.Len(),
		})
	})
	return b.String(), spans
}

// BlockByID finds a block by its deterministic ID anywhere in the tree
// (including list items and table cells), returning it and its 1-based page.
func (d *Document) BlockByID(id string) (*Block, int) {
	var found *Block
	var page int
	d.walk(func(b *Block, p int) {
		if found == nil && b.ID == id {
			found, page = b, p
		}
	})
	return found, page
}
