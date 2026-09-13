package ir

import "testing"

// transformDoc is a small document with furniture, headings and content for
// exercising the transform passes.
func transformDoc() *Document {
	d := &Document{
		Pages: []*Page{
			{Number: 1, Blocks: []*Block{
				{Type: Header, Text: "confidential header"},
				{Type: Heading, Level: 1, Text: "Intro"},
				{Type: Paragraph, Text: "Email me at alice@example.com please."},
				{Type: Table, TableData: &TableData{Rows: []*TableRow{
					{Cells: []*TableCell{{Blocks: []*Block{{Type: Paragraph, Text: "cell one"}}}}},
				}}},
				{Type: PageNumber, Text: "1"},
			}},
			{Number: 2, Blocks: []*Block{
				{Type: Heading, Level: 1, Text: "Appendix"},
				{Type: Paragraph, Text: "Contact bob@example.com for data."},
				{Type: Footer, Text: "page footer"},
			}},
		},
	}
	d.AssignIDs()
	return d
}

func blockTypes(d *Document) map[BlockType]int {
	counts := map[BlockType]int{}
	for _, p := range d.Pages {
		var walk func(b *Block)
		walk = func(b *Block) {
			counts[b.Type]++
			for _, c := range b.Children {
				walk(c)
			}
		}
		for _, b := range p.Blocks {
			walk(b)
		}
	}
	return counts
}

func TestTransformDoesNotMutateOriginal(t *testing.T) {
	d := transformDoc()
	before := blockTypes(d)
	if _, err := d.Transform([]Transform{{Op: "drop_furniture"}}); err != nil {
		t.Fatalf("Transform: %v", err)
	}
	after := blockTypes(d)
	if before[Header] != after[Header] || before[Footer] != after[Footer] {
		t.Errorf("original was mutated: before=%v after=%v", before, after)
	}
}

func TestTransformDropFurniture(t *testing.T) {
	d := transformDoc()
	out, err := d.Transform([]Transform{{Op: "drop_furniture"}})
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	c := blockTypes(out)
	if c[Header] != 0 || c[Footer] != 0 || c[PageNumber] != 0 {
		t.Errorf("furniture survived: %v", c)
	}
	if c[Heading] != 2 || c[Paragraph] < 2 {
		t.Errorf("content was dropped: %v", c)
	}
}

func TestTransformKeepTypes(t *testing.T) {
	d := transformDoc()
	out, err := d.Transform([]Transform{{Op: "keep_types", Types: []BlockType{Heading}}})
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	c := blockTypes(out)
	if c[Heading] != 2 {
		t.Errorf("expected 2 headings, got %v", c)
	}
	if c[Paragraph] != 0 || c[Header] != 0 {
		t.Errorf("non-heading top-level blocks should be gone: %v", c)
	}
}

func TestTransformKeepPages(t *testing.T) {
	d := transformDoc()
	out, err := d.Transform([]Transform{{Op: "keep_pages", Pages: []int{2}}})
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	if len(out.Pages) != 1 || out.Pages[0].Number != 2 {
		t.Fatalf("expected only page 2, got %d pages", len(out.Pages))
	}
}

func TestTransformFilter(t *testing.T) {
	d := transformDoc()
	out, err := d.Transform([]Transform{{Op: "filter", Selector: &Selector{Contains: "appendix"}}})
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	// Only the "Appendix" heading matches "appendix".
	texts := allText(out)
	if !containsStr(texts, "Appendix") {
		t.Errorf("filtered doc should contain Appendix; got %v", texts)
	}
	if containsStr(texts, "Intro") {
		t.Errorf("filtered doc should not contain Intro; got %v", texts)
	}
}

func TestTransformRedact(t *testing.T) {
	d := transformDoc()
	out, err := d.Transform([]Transform{{
		Op:          "redact",
		Pattern:     `[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`,
		Replacement: "[EMAIL]",
	}})
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	for _, txt := range allText(out) {
		if containsSub(txt, "@example.com") {
			t.Errorf("email survived redaction: %q", txt)
		}
	}
	if !anyContains(allText(out), "[EMAIL]") {
		t.Errorf("expected redaction marker in output")
	}
}

func TestTransformRedactBadPattern(t *testing.T) {
	d := transformDoc()
	if _, err := d.Transform([]Transform{{Op: "redact", Pattern: "("}}); err == nil {
		t.Error("expected error for invalid regex")
	}
}

func TestTransformUnknownOp(t *testing.T) {
	d := transformDoc()
	if _, err := d.Transform([]Transform{{Op: "explode"}}); err == nil {
		t.Error("expected error for unknown op")
	}
}

func TestTransformReassignsIDs(t *testing.T) {
	d := transformDoc()
	out, err := d.Transform([]Transform{{Op: "drop_furniture"}})
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	// After dropping the page-1 header, the first block's ID is p1-b0 again.
	if out.Pages[0].Blocks[0].ID != "p1-b0" {
		t.Errorf("IDs not reassigned: first block id = %q", out.Pages[0].Blocks[0].ID)
	}
}

// helpers

func allText(d *Document) []string {
	var out []string
	for _, p := range d.Pages {
		var walk func(b *Block)
		walk = func(b *Block) {
			if b.Text != "" {
				out = append(out, b.Text)
			}
			for _, c := range b.Children {
				walk(c)
			}
			if b.TableData != nil {
				for _, row := range b.TableData.Rows {
					for _, cell := range row.Cells {
						for _, cb := range cell.Blocks {
							walk(cb)
						}
					}
				}
			}
		}
		for _, b := range p.Blocks {
			walk(b)
		}
	}
	return out
}

func containsStr(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

func containsSub(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func anyContains(hay []string, sub string) bool {
	for _, s := range hay {
		if containsSub(s, sub) {
			return true
		}
	}
	return false
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
