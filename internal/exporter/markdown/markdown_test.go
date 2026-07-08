package markdown

import (
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func render(t *testing.T, doc *ir.Document) string {
	t.Helper()
	var sb strings.Builder
	if err := New().Export(doc, &sb); err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

func onePage(blocks ...*ir.Block) *ir.Document {
	return &ir.Document{Pages: []*ir.Page{{Number: 1, Blocks: blocks}}}
}

func TestHeadingsAndParagraphs(t *testing.T) {
	got := render(t, onePage(
		&ir.Block{Type: ir.Heading, Level: 2, Text: "Title"},
		&ir.Block{Type: ir.Paragraph, Spans: []ir.Span{
			{Text: "Plain "},
			{Text: "bold", Style: &ir.Style{Bold: true}},
			{Text: " and "},
			{Text: "site", Link: "https://example.com"},
		}},
	))
	want := "## Title\n\nPlain **bold** and [site](https://example.com)\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestListsNested(t *testing.T) {
	got := render(t, onePage(&ir.Block{
		Type:     ir.List,
		Metadata: map[string]any{"ordered": true},
		Children: []*ir.Block{
			{Type: ir.ListItem, Text: "first"},
			{Type: ir.ListItem, Text: "second", Children: []*ir.Block{
				{Type: ir.List, Children: []*ir.Block{
					{Type: ir.ListItem, Text: "sub"},
				}},
			}},
		},
	}))
	want := "1. first\n2. second\n    - sub\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTable(t *testing.T) {
	cell := func(s string) *ir.TableCell {
		return &ir.TableCell{Blocks: []*ir.Block{{Type: ir.Paragraph, Text: s}}}
	}
	got := render(t, onePage(&ir.Block{
		Type: ir.Table,
		TableData: &ir.TableData{Rows: []*ir.TableRow{
			{Cells: []*ir.TableCell{cell("Name"), cell("Age")}},
			{Cells: []*ir.TableCell{cell("Ada"), cell("36 | yrs")}},
		}},
	}))
	want := "| Name | Age |\n| --- | --- |\n| Ada | 36 \\| yrs |\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPageFurnitureRenderedAndCode(t *testing.T) {
	got := render(t, onePage(
		&ir.Block{Type: ir.Header, Text: "Company Confidential"},
		&ir.Block{Type: ir.Code, Text: "x := 1\ny := 2"},
		&ir.Block{Type: ir.PageNumber, Text: "3"},
		&ir.Block{Type: ir.Footer, Text: "footer"},
	))
	want := "Company Confidential\n\n```\nx := 1\ny := 2\n```\n\n3\n\nfooter\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestImageAndCaption(t *testing.T) {
	got := render(t, onePage(
		&ir.Block{Type: ir.Image, ImageData: &ir.ImageData{Name: "chart.png", AltText: "Q3 chart"}},
		&ir.Block{Type: ir.Caption, Text: "Figure 1: Revenue"},
	))
	want := "![Q3 chart](chart.png)\n\n*Figure 1: Revenue*\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEmptyDocument(t *testing.T) {
	if got := render(t, &ir.Document{}); got != "" {
		t.Errorf("empty doc rendered %q", got)
	}
}

func TestEscapesSpecialChars(t *testing.T) {
	got := render(t, onePage(
		&ir.Block{Type: ir.Paragraph, Text: "use *args and _kwargs_ and `code` and [x]"},
	))
	want := "use \\*args and \\_kwargs\\_ and \\`code\\` and \\[x\\]\n"
	if got != want {
		t.Errorf("escaping:\n got %q\nwant %q", got, want)
	}
}

func TestStyledSpanEscapesContent(t *testing.T) {
	got := render(t, onePage(
		&ir.Block{Type: ir.Paragraph, Spans: []ir.Span{
			{Text: "a*b", Style: &ir.Style{Bold: true}},
		}},
	))
	// The literal asterisk is escaped; the bold markers are not.
	if got != "**a\\*b**\n" {
		t.Errorf("styled escaping = %q", got)
	}
}

func TestLinkDestWithSpaces(t *testing.T) {
	got := render(t, onePage(
		&ir.Block{Type: ir.Paragraph, Spans: []ir.Span{
			{Text: "site", Link: "https://x.com/a (b)"},
		}},
	))
	if got != "[site](<https://x.com/a (b)>)\n" {
		t.Errorf("link dest = %q", got)
	}
}
