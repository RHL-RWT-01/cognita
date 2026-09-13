package layout

import (
	"testing"

	"github.com/cognita/cognita/internal/primitive"
)

func TestLayoutCarriesBookmarksAndLinks(t *testing.T) {
	pd := &primitive.Document{
		Bookmarks: []primitive.Bookmark{
			{Title: "Chapter 1", Page: 1, Children: []primitive.Bookmark{
				{Title: "Section 1.1", Page: 2},
			}},
		},
		Pages: []*primitive.Page{{
			Number: 1, Width: 612, Height: 792,
			Links: []primitive.Link{
				{X: 72, Y: 172, W: 128, H: 20, URI: "https://example.com"},
				{X: 72, Y: 272, W: 128, H: 20, Page: 2},
			},
		}},
	}

	doc, err := New().Analyze(pd)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(doc.Bookmarks) != 1 || doc.Bookmarks[0].Title != "Chapter 1" || doc.Bookmarks[0].Page != 1 {
		t.Fatalf("bookmarks not carried: %+v", doc.Bookmarks)
	}
	if len(doc.Bookmarks[0].Children) != 1 || doc.Bookmarks[0].Children[0].Title != "Section 1.1" {
		t.Errorf("nested bookmark not carried: %+v", doc.Bookmarks[0].Children)
	}
	links := doc.Pages[0].Links
	if len(links) != 2 {
		t.Fatalf("expected 2 links, got %d", len(links))
	}
	if links[0].URI != "https://example.com" || links[0].BBox == nil || links[0].BBox.W != 128 {
		t.Errorf("external link not carried: %+v", links[0])
	}
	if links[1].Page != 2 {
		t.Errorf("internal link not carried: %+v", links[1])
	}
}
