package layout

import (
	"testing"

	"cognita/internal/primitive"
)

// TestDataLinesNotHeadings verifies the v2 §9 guard: number-only or
// number-heavy lines are never promoted to headings, even at heading font size,
// while a genuine worded title still is.
func TestDataLinesNotHeadings(t *testing.T) {
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		// Body text establishes the body font size (11pt).
		frag("This is ordinary body text on the page for size baseline.", 72, 60, 11),
		frag("More ordinary body text so the body size is well established.", 72, 80, 11),
		// Heading-sized candidates:
		frag("Executive Summary", 72, 120, 18),                       // real heading
		frag("21%", 72, 160, 18),                                     // bare percentage
		frag("7,540,309 8,342,669 8,391,233 8,384,845", 72, 200, 18), // data row
	}))

	kind := map[string]string{}
	for _, b := range bodyBlocks(doc, 0) {
		kind[b.Text] = string(b.Type)
	}
	if kind["Executive Summary"] != "heading" {
		t.Errorf("worded title should be a heading, got %q", kind["Executive Summary"])
	}
	if kind["21%"] == "heading" {
		t.Error("bare percentage was promoted to a heading")
	}
	if kind["7,540,309 8,342,669 8,391,233 8,384,845"] == "heading" {
		t.Error("numeric data row was promoted to a heading")
	}
}
