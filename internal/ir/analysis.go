package ir

import (
	"strings"
	"unicode"
)

// Stats are derived, deterministic statistics about a parsed document. They
// power dashboards, API filtering and quick budgeting for LLM context.
type Stats struct {
	WordCount     int            `json:"word_count"`
	CharCount     int            `json:"char_count"`
	TokenEstimate int            `json:"token_estimate"`
	BlockCount    int            `json:"block_count"`
	BlockCounts   map[string]int `json:"block_counts,omitempty"` // by block type
	TableCount    int            `json:"table_count"`
	FigureCount   int            `json:"figure_count"`
	HeadingCount  int            `json:"heading_count"`
	LinkCount     int            `json:"link_count"`
	HasOCR        bool           `json:"has_ocr"`
	// AvgConfidence is the mean block confidence in [0,1]; 1.0 means every
	// block came from explicit structure rather than heuristics.
	AvgConfidence float64 `json:"avg_confidence"`
}

// Severity classifies a diagnostic.
type Severity string

const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
)

// Diagnostic is a compiler-style finding about the parse: something a caller
// may want to review (low confidence, likely-missed structure, empty content).
type Diagnostic struct {
	Code     string   `json:"code"`
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
	Page     int      `json:"page,omitempty"`
	BlockID  string   `json:"block_id,omitempty"`
}

// OutlineNode is one entry in the document's section tree (its structural
// "AST"), nested by heading level.
type OutlineNode struct {
	Title    string         `json:"title"`
	Level    int            `json:"level"`
	Page     int            `json:"page,omitempty"`
	BlockID  string         `json:"block_id,omitempty"`
	Children []*OutlineNode `json:"children,omitempty"`
}

// Analyze runs the deterministic middle-end passes over a finalized document:
// it computes statistics, builds the section outline, and emits diagnostics.
// Safe to call more than once (results are recomputed).
func (d *Document) Analyze() {
	d.Metadata.Stats = d.computeStats()
	d.Outline = d.buildOutline()
	d.Diagnostics = d.computeDiagnostics()
	d.Edges = d.buildEdges()
}

func (d *Document) computeStats() *Stats {
	s := &Stats{BlockCounts: map[string]int{}}
	var confSum float64
	var confN int
	d.walk(func(b *Block, _ int) {
		s.BlockCount++
		s.BlockCounts[string(b.Type)]++
		if b.Confidence > 0 {
			confSum += b.Confidence
			confN++
		}
		switch b.Type {
		case Table:
			s.TableCount++
		case Image:
			s.FigureCount++
		case Heading:
			s.HeadingCount++
		}
		text := b.Text
		s.CharCount += len(text)
		s.WordCount += len(strings.Fields(text))
		for _, sp := range b.Spans {
			if sp.Link != "" {
				s.LinkCount++
			}
		}
	})
	s.TokenEstimate = (s.CharCount + 3) / 4
	if confN > 0 {
		s.AvgConfidence = round2(confSum / float64(confN))
	}
	if eng, ok := d.Metadata.Custom["ocr_engine"].(string); ok && eng != "" && eng != "off" {
		s.HasOCR = true
	}
	return s
}

// buildOutline turns the flat sequence of Heading blocks into a nested tree by
// level, so consumers get the document's real hierarchy.
func (d *Document) buildOutline() []*OutlineNode {
	var roots []*OutlineNode
	var stack []*OutlineNode // path from root to current
	d.walk(func(b *Block, page int) {
		if b.Type != Heading {
			return
		}
		lvl := b.Level
		if lvl < 1 {
			lvl = 1
		}
		node := &OutlineNode{Title: strings.TrimSpace(b.Text), Level: lvl, Page: page, BlockID: b.ID}
		// Pop deeper-or-equal levels so this node attaches under its parent.
		for len(stack) > 0 && stack[len(stack)-1].Level >= lvl {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			roots = append(roots, node)
		} else {
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, node)
		}
		stack = append(stack, node)
	})
	return roots
}

func (d *Document) computeDiagnostics() []Diagnostic {
	var out []Diagnostic
	var textBlocks int
	for _, p := range d.Pages {
		var pageText int
		for _, b := range p.Blocks {
			walkBlock(b, p.Number, func(bb *Block, page int) {
				if strings.TrimSpace(bb.Text) != "" {
					textBlocks++
					pageText += len(bb.Text)
				}
				if bb.Confidence > 0 && bb.Confidence < 0.6 && strings.TrimSpace(bb.Text) != "" {
					out = append(out, Diagnostic{
						Code: "low_confidence", Severity: SeverityWarning, Page: page, BlockID: bb.ID,
						Message: "Low-confidence " + string(bb.Type) + " — the recovered structure here is uncertain.",
					})
				}
				if bb.Type == Heading && strings.TrimSpace(bb.Text) == "" {
					out = append(out, Diagnostic{
						Code: "empty_heading", Severity: SeverityInfo, Page: page, BlockID: bb.ID,
						Message: "Heading with no text.",
					})
				}
			})
		}
		// A page that carries a raster (scanned) but yielded almost no text is
		// a strong sign OCR is off or failed.
		if p.Preview != nil && pageText < 20 {
			out = append(out, Diagnostic{
				Code: "scanned_no_text", Severity: SeverityWarning, Page: p.Number,
				Message: "Page looks scanned but produced little text — enable OCR (mode/languages) for better results.",
			})
		}
	}
	if textBlocks == 0 {
		out = append(out, Diagnostic{
			Code: "no_text", Severity: SeverityWarning,
			Message: "No text was extracted from this document.",
		})
	}
	return out
}

// walk visits every block (including nested list items and table-cell blocks)
// with its page number, in reading order.
func (d *Document) walk(fn func(b *Block, page int)) {
	for _, p := range d.Pages {
		for _, b := range p.Blocks {
			walkBlock(b, p.Number, fn)
		}
	}
}

func walkBlock(b *Block, page int, fn func(b *Block, page int)) {
	fn(b, page)
	for _, c := range b.Children {
		walkBlock(c, page, fn)
	}
	if b.TableData != nil {
		for _, row := range b.TableData.Rows {
			for _, cell := range row.Cells {
				for _, cb := range cell.Blocks {
					walkBlock(cb, page, fn)
				}
			}
		}
	}
}

func round2(f float64) float64 {
	return float64(int(f*100+0.5)) / 100
}

// Slug turns a heading into a URL/anchor-safe slug (lowercase, hyphenated).
func Slug(s string) string {
	var b strings.Builder
	prevHyphen := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			prevHyphen = false
		case !prevHyphen && b.Len() > 0:
			b.WriteByte('-')
			prevHyphen = true
		}
	}
	return strings.Trim(b.String(), "-")
}
