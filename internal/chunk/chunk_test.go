package chunk

import (
	"strings"
	"testing"

	"cognita/internal/ir"
)

func doc(blocks ...*ir.Block) *ir.Document {
	d := &ir.Document{Pages: []*ir.Page{{Number: 1, Blocks: blocks}}}
	d.AssignIDs()
	return d
}

func para(text string) *ir.Block { return &ir.Block{Type: ir.Paragraph, Text: text} }

func heading(level int, text string) *ir.Block {
	return &ir.Block{Type: ir.Heading, Level: level, Text: text}
}

func TestHeadingsSegmentAndBreadcrumb(t *testing.T) {
	d := doc(
		heading(1, "Manual"),
		heading(2, "Install"),
		para("Run the installer."),
		heading(2, "Configure"),
		para("Edit the config file."),
	)
	chunks := Split(d, Options{})
	if len(chunks) != 2 {
		t.Fatalf("want 2 chunks, got %d: %+v", len(chunks), chunks)
	}
	if got := chunks[0].HeadingPath; len(got) != 2 || got[0] != "Manual" || got[1] != "Install" {
		t.Errorf("chunk 0 path: %v", got)
	}
	if !strings.HasPrefix(chunks[0].Text, "Manual > Install") {
		t.Errorf("breadcrumb missing:\n%s", chunks[0].Text)
	}
	if got := chunks[1].HeadingPath; len(got) != 2 || got[1] != "Configure" {
		t.Errorf("chunk 1 path: %v", got)
	}
	// Sibling h2 must replace, not stack.
	if strings.Contains(chunks[1].Text, "Install") {
		t.Errorf("stale heading leaked:\n%s", chunks[1].Text)
	}
}

func TestSizeBudgetAndBlockIntegrity(t *testing.T) {
	long := strings.Repeat("word ", 60) // ~300 chars
	d := doc(para(long), para(long), para(long))
	chunks := Split(d, Options{MaxChars: 700})
	if len(chunks) != 2 {
		t.Fatalf("want 2 chunks (2+1 paragraphs), got %d", len(chunks))
	}
	// No paragraph may be split: each chunk's block list maps to whole blocks.
	if len(chunks[0].BlockIDs) != 2 || len(chunks[1].BlockIDs) != 1 {
		t.Errorf("block distribution: %v / %v", chunks[0].BlockIDs, chunks[1].BlockIDs)
	}
}

func TestOversizedParagraphSplitsAtSentences(t *testing.T) {
	text := strings.Repeat("This is a sentence about the topic. ", 40) // ~1440 chars
	d := doc(para(strings.TrimSpace(text)))
	chunks := Split(d, Options{MaxChars: 500})
	if len(chunks) < 3 {
		t.Fatalf("want ≥3 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		body := c.Text
		if !strings.HasSuffix(strings.TrimSpace(body), ".") {
			t.Errorf("chunk %d does not end at a sentence: ...%q", i, body[len(body)-20:])
		}
	}
}

func TestTableAndListText(t *testing.T) {
	cell := func(s string) *ir.TableCell {
		return &ir.TableCell{Blocks: []*ir.Block{{Type: ir.Paragraph, Text: s}}}
	}
	d := doc(
		&ir.Block{Type: ir.List, Children: []*ir.Block{
			{Type: ir.ListItem, Text: "first"},
			{Type: ir.ListItem, Text: "second"},
		}},
		&ir.Block{Type: ir.Table, TableData: &ir.TableData{Rows: []*ir.TableRow{
			{Cells: []*ir.TableCell{cell("k"), cell("v")}},
		}}},
	)
	chunks := Split(d, Options{})
	if len(chunks) != 1 {
		t.Fatalf("chunks: %+v", chunks)
	}
	// Lists render as bullets; the table is linearized (not tab-flattened) and
	// flagged, with both cell values present.
	txt := chunks[0].Text
	if !strings.Contains(txt, "- first") || !strings.Contains(txt, "- second") {
		t.Errorf("list not rendered as bullets:\n%s", txt)
	}
	if !strings.Contains(txt, "k") || !strings.Contains(txt, "v") || !chunks[0].HasTable {
		t.Errorf("table content/flag missing:\n%s", txt)
	}
}

func TestFurnitureExcluded(t *testing.T) {
	d := doc(
		&ir.Block{Type: ir.Header, Text: "CONFIDENTIAL"},
		para("Body."),
		&ir.Block{Type: ir.PageNumber, Text: "3"},
	)
	chunks := Split(d, Options{})
	if len(chunks) != 1 || strings.Contains(chunks[0].Text, "CONFIDENTIAL") {
		t.Errorf("furniture leaked: %+v", chunks)
	}
}

func TestOverlapCarry(t *testing.T) {
	a := "First topic sentence one. First topic sentence two."
	b := strings.Repeat("Filler sentence for the second chunk. ", 10)
	d := doc(para(a), para(strings.TrimSpace(b)))
	chunks := Split(d, Options{MaxChars: 200, Overlap: 60})
	if len(chunks) < 2 {
		t.Fatalf("want ≥2 chunks, got %d", len(chunks))
	}
	if !strings.Contains(chunks[1].Text, "First topic sentence two.") {
		t.Errorf("overlap missing from chunk 1:\n%s", chunks[1].Text)
	}
}

func TestDeterministicIDsAndPages(t *testing.T) {
	d := doc(para("Page one text."))
	d.Pages = append(d.Pages, &ir.Page{Number: 2, Blocks: []*ir.Block{para("Page two text.")}})
	d.AssignIDs()
	chunks := Split(d, Options{})
	if len(chunks) != 1 {
		t.Fatalf("chunks: %+v", chunks)
	}
	if chunks[0].ID != "c0" {
		t.Errorf("id: %s", chunks[0].ID)
	}
	if len(chunks[0].Pages) != 2 || chunks[0].Pages[0] != 1 || chunks[0].Pages[1] != 2 {
		t.Errorf("pages: %v", chunks[0].Pages)
	}
}

func TestEmptyDocument(t *testing.T) {
	if chunks := Split(&ir.Document{}, Options{}); len(chunks) != 0 {
		t.Errorf("empty doc produced chunks: %+v", chunks)
	}
}

func TestChunkSectionGroundingFromCanonical(t *testing.T) {
	d := doc(
		&ir.Block{Type: ir.Heading, Level: 1, Text: "Energy"},
		&ir.Block{Type: ir.Paragraph, Text: "Body paragraph here."},
	)
	chunks := Split(d, Options{})
	if len(chunks) != 1 {
		t.Fatalf("chunks: %+v", chunks)
	}
	c := chunks[0]
	// Breadcrumb comes from the real section hierarchy, not a text scan.
	if len(c.HeadingPath) != 1 || c.HeadingPath[0] != "Energy" || c.Section != "Energy" {
		t.Errorf("heading path = %v, section = %q", c.HeadingPath, c.Section)
	}
	if c.SectionID == "" {
		t.Error("chunk missing section_id grounding")
	}
	if len(c.ElementIDs) == 0 || len(c.BlockIDs) == 0 {
		t.Errorf("chunk missing element/block ids: elems=%v blocks=%v", c.ElementIDs, c.BlockIDs)
	}
}
