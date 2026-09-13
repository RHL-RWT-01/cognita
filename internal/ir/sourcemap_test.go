package ir

import "testing"

func TestSourceMapOffsetsResolveToBlocks(t *testing.T) {
	doc := &Document{
		Pages: []*Page{{Number: 1, Blocks: []*Block{
			{ID: "p1-b0", Type: Heading, Text: "Title", BBox: &BBox{X: 1, Y: 2, W: 3, H: 4}},
			{ID: "p1-b1", Type: Paragraph, Text: "Hello world."},
		}}},
	}
	text, spans := doc.SourceMap()
	if len(spans) != 2 {
		t.Fatalf("expected 2 spans, got %d", len(spans))
	}
	// Every span's [start,end) must slice back to exactly its block text.
	for _, sp := range spans {
		got := text[sp.Start:sp.End]
		b, page := doc.BlockByID(sp.BlockID)
		if b == nil {
			t.Fatalf("span references missing block %s", sp.BlockID)
		}
		if got != b.Text {
			t.Errorf("offset slice %q != block text %q", got, b.Text)
		}
		if page != sp.Page {
			t.Errorf("page mismatch for %s", sp.BlockID)
		}
	}
	if spans[0].BBox == nil || spans[0].BBox.W != 3 {
		t.Error("bbox not carried into span")
	}
}

func TestBlockByIDInTableCells(t *testing.T) {
	doc := &Document{Pages: []*Page{{Number: 2, Blocks: []*Block{
		{ID: "p2-b0", Type: Table, TableData: &TableData{Rows: []*TableRow{
			{Cells: []*TableCell{{Blocks: []*Block{{ID: "p2-b0-c0", Type: Paragraph, Text: "cell"}}}}},
		}}},
	}}}}
	b, page := doc.BlockByID("p2-b0-c0")
	if b == nil || b.Text != "cell" || page != 2 {
		t.Fatalf("nested block not found: %+v page=%d", b, page)
	}
}
