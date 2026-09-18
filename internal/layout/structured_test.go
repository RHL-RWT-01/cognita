package layout

import (
	"testing"

	"cognita/internal/ir"
	"cognita/internal/primitive"
)

// mfrag builds a positioned text fragment on one line, tagged with an MCID.
func mfrag(text string, x, y, size float64, mcid int) primitive.Fragment {
	return primitive.Fragment{
		Text: text, X: x, Y: y, Width: float64(len(text)) * size * 0.5,
		Height: size, Baseline: y + size*0.8, FontSize: size, MCID: mcid,
	}
}

func elem(role string, page int, mcids ...int) *primitive.StructNode {
	return &primitive.StructNode{Role: role, Page: page, MCIDs: mcids}
}

// analyzeDoc runs the engine over a single page of fragments plus a struct tree.
func analyzeDoc(t *testing.T, frags []primitive.Fragment, imgs []primitive.Image, tree *primitive.StructNode) *ir.Document {
	t.Helper()
	pd := &primitive.Document{
		Pages:      []*primitive.Page{{Number: 1, Width: 612, Height: 792, Fragments: frags, Images: imgs}},
		StructTree: tree,
	}
	doc, err := New().Analyze(pd)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func blocksOfType(doc *ir.Document, typ ir.BlockType) []*ir.Block {
	var out []*ir.Block
	for _, p := range doc.Pages {
		for _, b := range p.Blocks {
			if b.Type == typ {
				out = append(out, b)
			}
		}
	}
	return out
}

func TestStructuredHeadingAndParagraph(t *testing.T) {
	frags := []primitive.Fragment{
		mfrag("Section Title", 72, 100, 18, 0),
		mfrag("This is the body paragraph of the section.", 72, 140, 12, 1),
	}
	tree := &primitive.StructNode{Role: "Document", Children: []*primitive.StructNode{
		elem("H2", 1, 0),
		elem("P", 1, 1),
	}}
	doc := analyzeDoc(t, frags, nil, tree)

	heads := blocksOfType(doc, ir.Heading)
	if len(heads) != 1 {
		t.Fatalf("got %d headings, want 1", len(heads))
	}
	h := heads[0]
	if h.Level != 2 {
		t.Errorf("heading level = %d, want 2", h.Level)
	}
	if h.Confidence != 1.0 {
		t.Errorf("declared heading confidence = %v, want 1.0", h.Confidence)
	}
	if h.Metadata["source"] != "tag" {
		t.Errorf("heading source = %v, want tag", h.Metadata["source"])
	}
	if h.Text != "Section Title" {
		t.Errorf("heading text = %q", h.Text)
	}
	paras := blocksOfType(doc, ir.Paragraph)
	if len(paras) != 1 || paras[0].Metadata["source"] != "tag" {
		t.Errorf("want 1 tagged paragraph, got %d", len(paras))
	}
}

func TestStructuredList(t *testing.T) {
	frags := []primitive.Fragment{
		mfrag("1.", 72, 100, 12, 0),
		mfrag("First item", 90, 100, 12, 1),
		mfrag("2.", 72, 120, 12, 2),
		mfrag("Second item", 90, 120, 12, 3),
	}
	li1 := &primitive.StructNode{Role: "LI", Children: []*primitive.StructNode{
		elem("Lbl", 1, 0), elem("LBody", 1, 1),
	}}
	li2 := &primitive.StructNode{Role: "LI", Children: []*primitive.StructNode{
		elem("Lbl", 1, 2), elem("LBody", 1, 3),
	}}
	tree := &primitive.StructNode{Role: "Document", Children: []*primitive.StructNode{
		{Role: "L", Children: []*primitive.StructNode{li1, li2}},
	}}
	doc := analyzeDoc(t, frags, nil, tree)

	lists := blocksOfType(doc, ir.List)
	if len(lists) != 1 {
		t.Fatalf("got %d lists, want 1", len(lists))
	}
	l := lists[0]
	if ordered, _ := l.Metadata["ordered"].(bool); !ordered {
		t.Error("list should be ordered (numeric labels)")
	}
	if len(l.Children) != 2 {
		t.Fatalf("list has %d items, want 2", len(l.Children))
	}
	if l.Children[0].Type != ir.ListItem || l.Children[0].Text != "First item" {
		t.Errorf("item 0 = %q (%s)", l.Children[0].Text, l.Children[0].Type)
	}
	if l.Children[1].Text != "Second item" {
		t.Errorf("item 1 text = %q", l.Children[1].Text)
	}
}

func TestStructuredTableColspan(t *testing.T) {
	frags := []primitive.Fragment{
		mfrag("Summary", 72, 100, 12, 0),
		mfrag("A", 72, 120, 12, 1),
		mfrag("B", 200, 120, 12, 2),
	}
	header := &primitive.StructNode{Role: "TR", Children: []*primitive.StructNode{
		{Role: "TH", Page: 1, MCIDs: []int{0}, Attrs: map[string]string{"ColSpan": "2"}},
	}}
	row := &primitive.StructNode{Role: "TR", Children: []*primitive.StructNode{
		elem("TD", 1, 1), elem("TD", 1, 2),
	}}
	tree := &primitive.StructNode{Role: "Document", Children: []*primitive.StructNode{
		{Role: "Table", Children: []*primitive.StructNode{header, row}},
	}}
	doc := analyzeDoc(t, frags, nil, tree)

	tables := blocksOfType(doc, ir.Table)
	if len(tables) != 1 {
		t.Fatalf("got %d tables, want 1", len(tables))
	}
	td := tables[0].TableData
	if td == nil || len(td.Rows) != 2 {
		t.Fatalf("table rows = %v, want 2", td)
	}
	if td.HeaderRows != 1 {
		t.Errorf("header rows = %d, want 1", td.HeaderRows)
	}
	if got := td.Rows[0].Cells[0].ColSpan; got != 2 {
		t.Errorf("header colspan = %d, want 2", got)
	}
	if len(td.Rows[1].Cells) != 2 {
		t.Errorf("data row cells = %d, want 2", len(td.Rows[1].Cells))
	}
}

func TestStructuredFigureAlt(t *testing.T) {
	frags := []primitive.Fragment{
		mfrag("Surrounding paragraph text long enough to pass the coverage gate.", 72, 200, 12, 1),
	}
	imgs := []primitive.Image{{Name: "chart", MIME: "image/png", X: 72, Y: 100, Width: 200, Height: 120, MCID: 0}}
	tree := &primitive.StructNode{Role: "Document", Children: []*primitive.StructNode{
		{Role: "Figure", Page: 1, MCIDs: []int{0}, Attrs: map[string]string{"Alt": "Revenue chart"}},
		elem("P", 1, 1),
	}}
	doc := analyzeDoc(t, frags, imgs, tree)

	imgsB := blocksOfType(doc, ir.Image)
	if len(imgsB) != 1 {
		t.Fatalf("got %d image blocks, want 1", len(imgsB))
	}
	if imgsB[0].ImageData == nil || imgsB[0].ImageData.AltText != "Revenue chart" {
		t.Errorf("image alt = %v, want 'Revenue chart'", imgsB[0].ImageData)
	}
}

// TestStructuredCoverageGate: when the struct tree references too little of the
// page's text, the engine must fall back to the heuristic path.
func TestStructuredCoverageGate(t *testing.T) {
	frags := []primitive.Fragment{
		mfrag("Tagged bit", 72, 100, 12, 0),
		mfrag("Lots of untagged body text one two three four.", 72, 130, 12, -1),
		mfrag("More untagged prose five six seven eight nine.", 72, 160, 12, -1),
		mfrag("Even more untagged content ten eleven twelve.", 72, 190, 12, -1),
	}
	tree := &primitive.StructNode{Role: "Document", Children: []*primitive.StructNode{
		elem("P", 1, 0),
	}}
	doc := analyzeDoc(t, frags, nil, tree)

	for _, p := range doc.Pages {
		for _, b := range p.Blocks {
			if b.Metadata != nil && b.Metadata["source"] == "tag" {
				t.Fatalf("below coverage gate, no block should be tag-sourced: %q", b.Text)
			}
		}
	}
	if len(blocksOfType(doc, ir.Paragraph)) == 0 {
		t.Error("heuristic fallback produced no paragraphs")
	}
}
