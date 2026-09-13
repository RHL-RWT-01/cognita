package pdf

import (
	"context"
	"testing"
)

// pdfWithOutlineAndLinks builds a 2-page PDF with a nested /Outlines tree and
// two link annotations on page 1 (one external URI, one internal GoTo).
func pdfWithOutlineAndLinks() []byte {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R /Outlines 6 0 R >>")                                   // 1
	b.add("<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>")                                     // 2
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << >> /Contents 5 0 R /Annots [7 0 R 8 0 R] >>") // 3
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << >> /Contents 5 0 R >>")                       // 4
	b.addStream("", "")                                                                          // 5 (empty content)
	b.add("<< /Type /Outlines /First 9 0 R /Last 9 0 R /Count 2 >>")                             // 6
	b.add("<< /Subtype /Link /Rect [72 600 200 620] /A << /S /URI /URI (https://example.com) >> >>")                        // 7
	b.add("<< /Subtype /Link /Rect [72 500 200 520] /Dest [4 0 R /XYZ 0 0 0] >>")               // 8
	b.add("<< /Title (Chapter 2) /Parent 6 0 R /First 10 0 R /Dest [4 0 R /XYZ 0 700 0] >>")     // 9
	b.add("<< /Title (Section 2.1) /Parent 9 0 R /Dest [4 0 R /XYZ 0 500 0] >>")                 // 10
	return b.bytes()
}

func TestPDFBookmarks(t *testing.T) {
	res, err := New().Parse(context.Background(), pdfWithOutlineAndLinks())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	bm := res.Primitives.Bookmarks
	if len(bm) != 1 {
		t.Fatalf("expected 1 top-level bookmark, got %d: %+v", len(bm), bm)
	}
	if bm[0].Title != "Chapter 2" || bm[0].Page != 2 {
		t.Errorf("bookmark = %q -> page %d, want Chapter 2 -> 2", bm[0].Title, bm[0].Page)
	}
	if len(bm[0].Children) != 1 {
		t.Fatalf("expected 1 child bookmark, got %d", len(bm[0].Children))
	}
	if bm[0].Children[0].Title != "Section 2.1" || bm[0].Children[0].Page != 2 {
		t.Errorf("child = %q -> %d, want Section 2.1 -> 2", bm[0].Children[0].Title, bm[0].Children[0].Page)
	}
}

func TestPDFLinks(t *testing.T) {
	res, err := New().Parse(context.Background(), pdfWithOutlineAndLinks())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	links := res.Primitives.Pages[0].Links
	if len(links) != 2 {
		t.Fatalf("expected 2 links on page 1, got %d: %+v", len(links), links)
	}

	var haveURI, haveGoTo bool
	for _, l := range links {
		if l.URI == "https://example.com" {
			haveURI = true
			// Rect [72 600 200 620] on a 792-tall page -> top-left Y = 792-620.
			if l.X != 72 || l.W != 128 || l.Y != 172 || l.H != 20 {
				t.Errorf("URI link rect = (%v,%v %vx%v), want (72,172 128x20)", l.X, l.Y, l.W, l.H)
			}
		}
		if l.URI == "" && l.Page == 2 {
			haveGoTo = true
		}
	}
	if !haveURI {
		t.Error("expected an external URI link to https://example.com")
	}
	if !haveGoTo {
		t.Error("expected an internal GoTo link to page 2")
	}
}

// pdfWithNamedDest builds a PDF whose link uses a named destination resolved
// through the catalog /Dests dictionary.
func pdfWithNamedDest() []byte {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R /Dests 6 0 R >>")                                      // 1
	b.add("<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>")                                     // 2
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << >> /Contents 5 0 R /Annots [7 0 R] >>") // 3
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << >> /Contents 5 0 R >>")                 // 4
	b.addStream("", "")                                                                          // 5
	b.add("<< /target [4 0 R /XYZ 0 0 0] >>")                                                    // 6 (named dests)
	b.add("<< /Subtype /Link /Rect [10 10 20 20] /Dest /target >>")                             // 7
	return b.bytes()
}

func TestPDFNamedDestination(t *testing.T) {
	res, err := New().Parse(context.Background(), pdfWithNamedDest())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	links := res.Primitives.Pages[0].Links
	if len(links) != 1 || links[0].Page != 2 {
		t.Fatalf("named destination should resolve to page 2, got %+v", links)
	}
}

func TestPDFNoOutlineNoLinks(t *testing.T) {
	// singlePage has no /Outlines and no annotations.
	res, err := New().Parse(context.Background(), singlePage("BT /F1 12 Tf 72 720 Td (x) Tj ET"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Primitives.Bookmarks) != 0 {
		t.Errorf("expected no bookmarks, got %d", len(res.Primitives.Bookmarks))
	}
	if len(res.Primitives.Pages[0].Links) != 0 {
		t.Errorf("expected no links, got %d", len(res.Primitives.Pages[0].Links))
	}
}
