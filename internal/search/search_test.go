package search

import (
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func docs() []*ir.Document {
	d1 := &ir.Document{
		ID:       "doc1",
		Metadata: ir.Metadata{Title: "Annual Report"},
		Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
			{ID: "p1-b0", Type: ir.Heading, Level: 1, Text: "Revenue Overview", Page: 1},
			{ID: "p1-b1", Type: ir.Paragraph, Text: "Total revenue grew as revenue expanded across regions.", Page: 1},
			{ID: "p1-b2", Type: ir.Paragraph, Text: "Costs were flat year over year.", Page: 1},
		}}},
	}
	d2 := &ir.Document{
		ID:       "doc2",
		Metadata: ir.Metadata{Title: "Handbook"},
		Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
			{ID: "p1-b0", Type: ir.Paragraph, Text: "The onboarding process is simple.", Page: 1},
		}}},
	}
	return []*ir.Document{d1, d2}
}

func TestSearchRanksByRelevance(t *testing.T) {
	hits := Query(docs(), "revenue", Options{})
	if len(hits) < 2 {
		t.Fatalf("expected at least 2 hits, got %d", len(hits))
	}
	// The paragraph mentions "revenue" twice; the heading once. Both match,
	// but the paragraph's higher frequency vs the heading's weight — either
	// order is fine as long as both surface and the top hit is from doc1.
	if hits[0].DocumentID != "doc1" {
		t.Errorf("top hit should come from doc1, got %s", hits[0].DocumentID)
	}
	for _, h := range hits {
		if h.DocumentID == "doc2" {
			t.Errorf("doc2 has no 'revenue' and should not appear: %+v", h)
		}
	}
}

func TestSearchMultiTermPrefersAllTerms(t *testing.T) {
	hits := Query(docs(), "total revenue", Options{})
	if len(hits) == 0 {
		t.Fatal("expected hits")
	}
	// The block containing both "total" and "revenue" must rank first.
	if hits[0].Ref != "p1-b1" || hits[0].Matches != 2 {
		t.Errorf("top hit = %s (matches %d), want p1-b1 with 2 term matches", hits[0].Ref, hits[0].Matches)
	}
}

func TestSearchSnippetAndCitation(t *testing.T) {
	hits := Query(docs(), "onboarding", Options{})
	if len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %d", len(hits))
	}
	h := hits[0]
	if h.DocumentID != "doc2" || h.Ref != "p1-b0" || h.Page != 1 {
		t.Errorf("citation wrong: %+v", h)
	}
	if !strings.Contains(strings.ToLower(h.Snippet), "onboarding") {
		t.Errorf("snippet should contain the match: %q", h.Snippet)
	}
	if h.DocumentTitle != "Handbook" {
		t.Errorf("title = %q, want Handbook", h.DocumentTitle)
	}
}

func TestSearchHeadingBreadcrumb(t *testing.T) {
	hits := Query(docs(), "costs", Options{})
	if len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %d", len(hits))
	}
	if len(hits[0].HeadingPath) == 0 || hits[0].HeadingPath[0] != "Revenue Overview" {
		t.Errorf("heading breadcrumb missing: %+v", hits[0].HeadingPath)
	}
}

func TestSearchEmptyQuery(t *testing.T) {
	if hits := Query(docs(), "   ", Options{}); hits != nil {
		t.Errorf("blank query should return no hits, got %d", len(hits))
	}
	if hits := Query(docs(), "a", Options{}); hits != nil {
		t.Errorf("single-char term is dropped, expected no hits, got %d", len(hits))
	}
}

func TestSearchDeterministic(t *testing.T) {
	a := Query(docs(), "revenue", Options{})
	b := Query(docs(), "revenue", Options{})
	if len(a) != len(b) {
		t.Fatalf("nondeterministic length")
	}
	for i := range a {
		if a[i].Ref != b[i].Ref || a[i].DocumentID != b[i].DocumentID {
			t.Errorf("nondeterministic order at %d", i)
		}
	}
}

func TestSearchLimit(t *testing.T) {
	hits := Query(docs(), "revenue", Options{Limit: 1})
	if len(hits) != 1 {
		t.Errorf("limit=1 should return 1 hit, got %d", len(hits))
	}
}
