package chunk

import (
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func TestChunkMetadata(t *testing.T) {
	doc := &ir.Document{
		ID:       "doc123",
		Metadata: ir.Metadata{Title: "My Doc", Language: "en"},
		Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
			{ID: "p1-b0", Type: ir.Heading, Level: 1, Text: "Section One"},
			{ID: "p1-b1", Type: ir.Paragraph, Text: "Some body text here.", BBox: &ir.BBox{X: 10, Y: 20, W: 100, H: 30}},
			{ID: "p1-b2", Type: ir.Table, TableData: &ir.TableData{Rows: []*ir.TableRow{
				{Cells: []*ir.TableCell{{Blocks: []*ir.Block{{Text: "a"}}}}},
			}}},
		}}},
	}
	chunks := Split(doc, Options{MaxChars: 2000})
	if len(chunks) == 0 {
		t.Fatal("no chunks produced")
	}
	c := chunks[0]

	if c.DocumentID != "doc123" || c.DocumentTitle != "My Doc" {
		t.Errorf("provenance missing: %+v", c)
	}
	if c.Section != "Section One" || c.Anchor != "section-one" {
		t.Errorf("section/anchor wrong: %q / %q", c.Section, c.Anchor)
	}
	if c.Tokens == 0 || c.ContentHash == "" || c.Language != "en" {
		t.Errorf("tokens/hash/language wrong: %+v", c)
	}
	if !c.HasTable {
		t.Error("HasTable should be true")
	}
	if len(c.BlockTypes) == 0 {
		t.Error("BlockTypes should be populated")
	}
	if c.BBox == nil || c.BBox.W != 100 {
		t.Errorf("bbox union wrong: %+v", c.BBox)
	}
	if c.Index != 0 || c.PageStart != 1 {
		t.Errorf("index/page wrong: %+v", c)
	}
}

func TestChunkPrevNextLinks(t *testing.T) {
	// Two headings force two separate chunks.
	doc := &ir.Document{
		ID: "d",
		Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
			{ID: "b0", Type: ir.Heading, Level: 1, Text: "A"},
			{ID: "b1", Type: ir.Paragraph, Text: "first section body"},
			{ID: "b2", Type: ir.Heading, Level: 1, Text: "B"},
			{ID: "b3", Type: ir.Paragraph, Text: "second section body"},
		}}},
	}
	chunks := Split(doc, Options{MaxChars: 2000})
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(chunks))
	}
	if chunks[0].NextID != chunks[1].ID || chunks[1].PrevID != chunks[0].ID {
		t.Errorf("prev/next links wrong: %+v %+v", chunks[0], chunks[1])
	}
	if chunks[0].PrevID != "" || chunks[1].NextID != "" {
		t.Error("ends should have empty prev/next")
	}
}
