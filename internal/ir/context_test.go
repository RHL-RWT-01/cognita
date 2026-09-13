package ir

import (
	"strings"
	"testing"
)

func TestPackContextFullBudget(t *testing.T) {
	d := sampleDoc()
	res := d.PackContext(ContextOptions{MaxTokens: 1000})

	// All four content paragraphs/caption plus their two breadcrumb headings.
	if res.BlockCount != 6 {
		t.Fatalf("block count = %d, want 6; blocks=%+v", res.BlockCount, res.Blocks)
	}
	if res.Truncated {
		t.Errorf("should not be truncated at a large budget")
	}
	// First emitted block is the Overview heading (reading order), and text is
	// rendered with a markdown heading marker.
	if res.Blocks[0].Ref != "p1-b0" || res.Blocks[0].Type != Heading {
		t.Errorf("first block = %+v, want heading p1-b0", res.Blocks[0])
	}
	if !strings.HasPrefix(res.Text, "# Overview") {
		t.Errorf("assembled text should start with the heading, got %q", res.Text[:min(20, len(res.Text))])
	}
	if !strings.Contains(res.Text, "# Financials") {
		t.Errorf("assembled text should include the Financials heading")
	}
	// Reading order is preserved across the whole selection.
	wantOrder := []string{"p1-b0", "p1-b1", "p1-b2", "p1-b3", "p2-b0", "p2-b2"}
	for i, ref := range wantOrder {
		if res.Blocks[i].Ref != ref {
			t.Errorf("block[%d] = %s, want %s", i, res.Blocks[i].Ref, ref)
		}
	}
	if res.UsedTokens <= 0 || res.UsedTokens > res.MaxTokens {
		t.Errorf("used tokens = %d out of budget %d", res.UsedTokens, res.MaxTokens)
	}
}

func TestPackContextTightBudgetTruncatesButNonEmpty(t *testing.T) {
	d := sampleDoc()
	res := d.PackContext(ContextOptions{MaxTokens: 3})
	if !res.Truncated {
		t.Errorf("tight budget should be truncated")
	}
	if res.BlockCount == 0 || res.Text == "" {
		t.Fatalf("context should never be empty when content exists: %+v", res)
	}
	if res.UsedTokens > 3 {
		t.Errorf("used %d tokens over a 3-token budget", res.UsedTokens)
	}
}

func TestPackContextFocus(t *testing.T) {
	d := sampleDoc()
	res := d.PackContext(ContextOptions{
		MaxTokens: 1000,
		Focus:     &Selector{Contains: "total"},
	})
	var haveTotal, haveRevenue bool
	for _, b := range res.Blocks {
		switch b.Ref {
		case "p1-b3":
			haveTotal = true
		case "p1-b1":
			haveRevenue = true
		}
	}
	if !haveTotal {
		t.Errorf("focus 'total' should include p1-b3; blocks=%+v", res.Blocks)
	}
	if haveRevenue {
		t.Errorf("focus 'total' should exclude p1-b1")
	}
	// The Financials heading breadcrumb should still be admitted for coherence.
	var haveHeading bool
	for _, b := range res.Blocks {
		if b.Ref == "p1-b2" {
			haveHeading = true
		}
	}
	if !haveHeading {
		t.Errorf("breadcrumb heading p1-b2 should be included with the focused block")
	}
}

func TestPackContextDeterministic(t *testing.T) {
	d := sampleDoc()
	a := d.PackContext(ContextOptions{MaxTokens: 50})
	b := d.PackContext(ContextOptions{MaxTokens: 50})
	if a.Text != b.Text || a.BlockCount != b.BlockCount || a.UsedTokens != b.UsedTokens {
		t.Errorf("packing is not deterministic:\n%+v\n%+v", a, b)
	}
}
