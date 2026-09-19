package ir

import "testing"

func sampleDoc() *Document {
	return &Document{
		Pages: []*Page{
			{Number: 1, Blocks: []*Block{
				{ID: "p1-b0", Type: Heading, Level: 1, Text: "Overview", Confidence: 1},
				{ID: "p1-b1", Type: Paragraph, Text: "Revenue grew this year.", Confidence: 1, BBox: &BBox{X: 1, Y: 1, W: 2, H: 2}},
				{ID: "p1-b2", Type: Heading, Level: 1, Text: "Financials", Confidence: 1},
				{ID: "p1-b3", Type: Paragraph, Text: "Total revenue was strong.", Confidence: 0.5},
				{ID: "p1-b4", Type: Table, Confidence: 0.9, TableData: &TableData{}},
			}},
			{Number: 2, Blocks: []*Block{
				{ID: "p2-b0", Type: Paragraph, Text: "See Figure 1 for details.", Confidence: 1},
				// Image and its caption sit in the same column, caption just below.
				{ID: "p2-b1", Type: Image, Confidence: 1, BBox: &BBox{X: 72, Y: 100, W: 300, H: 200}},
				{ID: "p2-b2", Type: Caption, Text: "Figure 1: revenue chart", Confidence: 1, BBox: &BBox{X: 72, Y: 306, W: 300, H: 14}},
			}},
		},
	}
}

func TestQueryByType(t *testing.T) {
	d := sampleDoc()
	m := d.Query(Selector{Type: []BlockType{Table}})
	if len(m) != 1 || m[0].BlockID != "p1-b4" {
		t.Fatalf("type filter: %+v", m)
	}
}

func TestQueryByHeadingAndContains(t *testing.T) {
	d := sampleDoc()
	// "total" appears only in p1-b3; headings carry across pages so the filter
	// is by the active breadcrumb.
	m := d.Query(Selector{HeadingPath: "financials", Contains: "total"})
	if len(m) != 1 || m[0].BlockID != "p1-b3" {
		t.Fatalf("heading+contains: %+v", m)
	}
	if len(m[0].HeadingPath) == 0 || m[0].HeadingPath[len(m[0].HeadingPath)-1] != "Financials" {
		t.Errorf("heading path not carried: %+v", m[0].HeadingPath)
	}
}

func TestQueryByPageAndConfidenceAndBBox(t *testing.T) {
	d := sampleDoc()
	if m := d.Query(Selector{Page: []int{2}}); len(m) != 3 {
		t.Fatalf("page 2 should have 3 blocks, got %d", len(m))
	}
	if m := d.Query(Selector{MaxConfidence: 0.6}); len(m) != 1 || m[0].BlockID != "p1-b3" {
		t.Fatalf("confidence filter: %+v", m)
	}
	// p1-b1 plus the figure and its caption on page 2 carry bounding boxes.
	if m := d.Query(Selector{HasBBox: true}); len(m) != 3 {
		t.Fatalf("has_bbox filter: %+v", m)
	}
}

func TestBuildEdgesReferenceAndCaption(t *testing.T) {
	d := sampleDoc()
	d.Analyze()
	var ref, cap bool
	for _, e := range d.Edges {
		if e.Type == "reference" && e.From == "p2-b0" && e.To == "p2-b1" {
			ref = true // "See Figure 1" -> the first Image
		}
		if e.Type == "caption" && e.From == "p2-b2" && e.To == "p2-b1" {
			cap = true // caption adjacent to the figure
		}
	}
	if !ref {
		t.Errorf("expected reference edge p2-b0->p2-b1, got %+v", d.Edges)
	}
	if !cap {
		t.Errorf("expected caption edge p2-b2->p2-b1, got %+v", d.Edges)
	}
}
