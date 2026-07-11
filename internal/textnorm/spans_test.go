package textnorm

import (
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

// The word separator between styled spans must survive normalization:
// "by the " + "bold" + " rest" is three spans whose boundary whitespace
// Clean would otherwise trim as line-leading whitespace.
func TestSpanBoundarySpacesPreserved(t *testing.T) {
	doc := &ir.Document{Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{{
		Type: ir.Paragraph,
		Spans: []ir.Span{
			{Text: "by the "},
			{Text: "bold", Style: &ir.Style{Bold: true}},
			{Text: " and "},
			{Text: "italic", Style: &ir.Style{Italic: true}},
			{Text: " rest."},
		},
	}}}}}
	Document(doc)
	b := doc.Pages[0].Blocks[0]
	if b.Text != "by the bold and italic rest." {
		t.Errorf("block text: %q", b.Text)
	}
	var concat string
	for _, sp := range b.Spans {
		concat += sp.Text
	}
	if concat != b.Text {
		t.Errorf("span concatenation invariant broken: %q vs %q", concat, b.Text)
	}
}

// A whitespace-only span must still separate its neighbors.
func TestWhitespaceOnlySpanSeparates(t *testing.T) {
	doc := &ir.Document{Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{{
		Type: ir.Paragraph,
		Spans: []ir.Span{
			{Text: "left", Style: &ir.Style{Bold: true}},
			{Text: " "},
			{Text: "right", Style: &ir.Style{Italic: true}},
		},
	}}}}}
	Document(doc)
	if got := doc.Pages[0].Blocks[0].Text; got != "left right" {
		t.Errorf("block text: %q", got)
	}
}
