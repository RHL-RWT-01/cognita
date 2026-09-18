package pdf

import (
	"strings"
	"testing"

	"cognita/internal/ir"
	"cognita/internal/layout"
	"cognita/internal/primitive"
)

// taggedPDF builds a one-page tagged PDF: a heading (custom role /Heading
// mapped to H1, MCID 0), a paragraph (MCID 1), a page-number artifact, and an
// /ActualText span whose drawn glyph differs from its declared text.
func taggedPDF() []byte {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>") // 1
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")               // 2
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +  // 3
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R /StructParents 0 >>")
	content := "BT /F1 18 Tf 72 700 Td /Heading <</MCID 0>> BDC (Title Here) Tj EMC ET\n" +
		"BT /F1 12 Tf 72 680 Td /P <</MCID 1>> BDC (Body text here) Tj EMC ET\n" +
		"BT /F1 10 Tf 72 40 Td /Artifact BDC (Page 1) Tj EMC ET\n" +
		"BT /F1 12 Tf 72 660 Td /Span <</ActualText (fi)>> BDC (X) Tj EMC ET\n"
	b.addStream("", content)                                                    // 4
	b.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")             // 5
	b.add("<< /Type /StructTreeRoot /K [7 0 R] /RoleMap << /Heading /H1 >> >>") // 6
	b.add("<< /Type /StructElem /S /Document /P 6 0 R /K [8 0 R 9 0 R] >>")     // 7
	b.add("<< /Type /StructElem /S /Heading /P 7 0 R /Pg 3 0 R /K 0 >>")        // 8
	b.add("<< /Type /StructElem /S /P /P 7 0 R /Pg 3 0 R /K 1 >>")              // 9
	return b.bytes()
}

func fragWith(p *primitive.Page, sub string) *primitive.Fragment {
	for i := range p.Fragments {
		if strings.Contains(p.Fragments[i].Text, sub) {
			return &p.Fragments[i]
		}
	}
	return nil
}

func TestStructTreeParsed(t *testing.T) {
	pd := parsePrimitives(t, taggedPDF())
	if pd.StructTree == nil {
		t.Fatal("StructTree is nil; want a parsed tree")
	}
	root := pd.StructTree
	if root.Role != "Document" {
		t.Errorf("root role = %q, want Document", root.Role)
	}
	if len(root.Children) != 1 {
		t.Fatalf("root has %d children, want 1", len(root.Children))
	}
	docElem := root.Children[0]
	if docElem.Role != "Document" {
		t.Errorf("doc elem role = %q, want Document", docElem.Role)
	}
	if len(docElem.Children) != 2 {
		t.Fatalf("doc elem has %d children, want 2", len(docElem.Children))
	}
	h, p := docElem.Children[0], docElem.Children[1]
	if h.Role != "H1" {
		t.Errorf("heading role = %q, want H1 (via RoleMap)", h.Role)
	}
	if h.Page != 1 || len(h.MCIDs) != 1 || h.MCIDs[0] != 0 {
		t.Errorf("heading page/MCIDs = %d/%v, want 1/[0]", h.Page, h.MCIDs)
	}
	if p.Role != "P" || len(p.MCIDs) != 1 || p.MCIDs[0] != 1 {
		t.Errorf("para role/MCIDs = %q/%v, want P/[1]", p.Role, p.MCIDs)
	}
}

func TestMarkedContentStamping(t *testing.T) {
	pd := parsePrimitives(t, taggedPDF())
	page := pd.Pages[0]

	title := fragWith(page, "Title")
	if title == nil {
		t.Fatal("no title fragment")
	}
	if title.MCID != 0 {
		t.Errorf("title MCID = %d, want 0", title.MCID)
	}
	if title.Artifact {
		t.Error("title should not be an artifact")
	}

	body := fragWith(page, "Body text")
	if body == nil || body.MCID != 1 {
		t.Errorf("body MCID = %v, want 1", body)
	}

	pageNum := fragWith(page, "Page 1")
	if pageNum == nil || !pageNum.Artifact {
		t.Errorf("page-number fragment should be an artifact: %v", pageNum)
	}
	if pageNum.MCID != -1 {
		t.Errorf("artifact MCID = %d, want -1 (no MCID)", pageNum.MCID)
	}
}

func TestActualTextReplacement(t *testing.T) {
	pd := parsePrimitives(t, taggedPDF())
	page := pd.Pages[0]
	// The glyph "X" was drawn inside an /ActualText (fi) span; extraction must
	// yield the declared text, not the drawn glyph.
	if fragWith(page, "fi") == nil {
		t.Error("ActualText replacement not applied; no fragment with text \"fi\"")
	}
	if f := fragWith(page, "X"); f != nil {
		t.Errorf("drawn glyph leaked past ActualText: %q", f.Text)
	}
}

// TestTaggedEndToEnd drives a tagged PDF through parsing and the layout engine
// to confirm the declared structure reaches the IR: the heading arrives typed,
// leveled and marked source="tag".
func TestTaggedEndToEnd(t *testing.T) {
	pd := parsePrimitives(t, taggedPDF())
	doc, err := layout.New().Analyze(pd)
	if err != nil {
		t.Fatal(err)
	}
	var heading *ir.Block
	for _, p := range doc.Pages {
		for _, b := range p.Blocks {
			if b.Type == ir.Heading {
				heading = b
			}
		}
	}
	if heading == nil {
		t.Fatal("no heading block from tagged structure")
	}
	if heading.Level != 1 {
		t.Errorf("heading level = %d, want 1 (H1 via RoleMap)", heading.Level)
	}
	if heading.Metadata["source"] != "tag" {
		t.Errorf("heading source = %v, want tag", heading.Metadata["source"])
	}
	if !strings.Contains(heading.Text, "Title") {
		t.Errorf("heading text = %q, want it to contain 'Title'", heading.Text)
	}
}

func TestUntaggedNoStructTree(t *testing.T) {
	pd := parsePrimitives(t, singlePage("BT /F1 12 Tf 72 700 Td (Plain text) Tj ET"))
	if pd.StructTree != nil {
		t.Error("untagged PDF should have nil StructTree")
	}
	if f := fragWith(pd.Pages[0], "Plain"); f == nil || f.MCID != -1 {
		t.Errorf("untagged fragment MCID = %v, want -1", f)
	}
}
