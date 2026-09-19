package layout

import (
	"testing"

	"cognita/internal/ir"
)

func TestDetectCaptionsLinksTableLabel(t *testing.T) {
	blocks := []*ir.Block{
		{Type: ir.Paragraph, Text: "Table 2: Change in retrieval time", BBox: &ir.BBox{X: 72, Y: 100, W: 300, H: 14}},
		{Type: ir.Table, BBox: &ir.BBox{X: 72, Y: 118, W: 300, H: 120}, TableData: &ir.TableData{}},
		{Type: ir.Paragraph, Text: "Table 2 shows the results in detail here.", BBox: &ir.BBox{X: 72, Y: 300, W: 300, H: 14}},
	}
	detectCaptions(blocks)
	if blocks[0].Type != ir.Caption {
		t.Errorf("labelled line adjacent to table should be a caption, got %s", blocks[0].Type)
	}
	// Prose "Table 2 shows ..." (no delimiter, not adjacent) must stay a paragraph.
	if blocks[2].Type != ir.Paragraph {
		t.Errorf("prose mentioning a table was wrongly retyped: %s", blocks[2].Type)
	}
}

func TestDetectFootnotes(t *testing.T) {
	pageH := 792.0
	bodySize := 11.0
	blocks := []*ir.Block{
		{Type: ir.Paragraph, Text: "Body paragraph in the middle of the page.", BBox: &ir.BBox{X: 72, Y: 300, W: 400, H: 14}, Style: &ir.Style{FontSize: 11}},
		{Type: ir.Paragraph, Text: "1 Information is collected and reported annually.", BBox: &ir.BBox{X: 72, Y: 740, W: 400, H: 10}, Style: &ir.Style{FontSize: 8}},
	}
	detectFootnotes(blocks, pageH, bodySize)
	if blocks[0].Type != ir.Paragraph {
		t.Errorf("mid-page body wrongly retyped: %s", blocks[0].Type)
	}
	if blocks[1].Type != ir.Footnote {
		t.Fatalf("bottom small marked line should be a footnote, got %s", blocks[1].Type)
	}
	if m, _ := blocks[1].Metadata["marker"].(string); m != "1" {
		t.Errorf("footnote marker = %q, want 1", m)
	}
}
