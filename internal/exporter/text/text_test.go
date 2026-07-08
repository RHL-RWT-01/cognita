package text

import (
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func TestExport(t *testing.T) {
	cell := func(s string) *ir.TableCell {
		return &ir.TableCell{Blocks: []*ir.Block{{Type: ir.Paragraph, Text: s}}}
	}
	doc := &ir.Document{Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
		{Type: ir.Header, Text: "skip me"},
		{Type: ir.Heading, Level: 1, Text: "Report"},
		{Type: ir.Paragraph, Text: "Hello world."},
		{Type: ir.List, Metadata: map[string]any{"ordered": true}, Children: []*ir.Block{
			{Type: ir.ListItem, Text: "alpha"},
			{Type: ir.ListItem, Text: "beta"},
		}},
		{Type: ir.Table, TableData: &ir.TableData{Rows: []*ir.TableRow{
			{Cells: []*ir.TableCell{cell("a"), cell("b")}},
		}}},
		{Type: ir.PageNumber, Text: "1"},
	}}}}

	var sb strings.Builder
	if err := New().Export(doc, &sb); err != nil {
		t.Fatal(err)
	}
	want := "Report\n\nHello world.\n\n1. alpha\n2. beta\n\na\tb\n"
	if sb.String() != want {
		t.Errorf("got %q, want %q", sb.String(), want)
	}
}
