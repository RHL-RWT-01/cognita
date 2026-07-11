package vlm

import (
	"bytes"
	"testing"

	"github.com/cognita/cognita/internal/exporter/markdown"
	"github.com/cognita/cognita/internal/ir"
)

func TestBlocksFromMarkdownStructure(t *testing.T) {
	md := `# Title

Some **bold** and *italic* text with a [link](https://example.com).

- one
- two
    - nested

1. first
2. second

| H1 | H2 |
| --- | --- |
| a | b |

> a quote

` + "```go\nfmt.Println(1)\n```" + `

![A chart of revenue](#)
`
	blocks := BlocksFromMarkdown(md)
	types := make([]ir.BlockType, 0, len(blocks))
	for _, b := range blocks {
		types = append(types, b.Type)
	}
	want := []ir.BlockType{ir.Heading, ir.Paragraph, ir.List, ir.List, ir.Table, ir.Quote, ir.Code, ir.Image}
	if len(types) != len(want) {
		t.Fatalf("got %d blocks (%v), want %d (%v)", len(types), types, len(want), want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Fatalf("block %d: got %s, want %s (all: %v)", i, types[i], want[i], types)
		}
	}

	if blocks[0].Level != 1 || blocks[0].Text != "Title" {
		t.Errorf("heading: got level %d text %q", blocks[0].Level, blocks[0].Text)
	}
	if blocks[1].Text != "Some bold and italic text with a link." {
		t.Errorf("paragraph text: %q", blocks[1].Text)
	}
	// Bullet list: two items, second has a nested list.
	ul := blocks[2]
	if ordered, _ := ul.Metadata["ordered"].(bool); ordered {
		t.Error("bullet list marked ordered")
	}
	if len(ul.Children) != 2 {
		t.Fatalf("bullet list items: %d", len(ul.Children))
	}
	if len(ul.Children[1].Children) != 1 || ul.Children[1].Children[0].Type != ir.List {
		t.Errorf("expected nested list under second item")
	}
	// Ordered list.
	if ordered, _ := blocks[3].Metadata["ordered"].(bool); !ordered {
		t.Error("numbered list not marked ordered")
	}
	// Table: 2 rows, 1 header row.
	td := blocks[4].TableData
	if td == nil || len(td.Rows) != 2 || td.HeaderRows != 1 {
		t.Fatalf("table: %+v", td)
	}
	if got := td.Rows[1].Cells[1].CellText(); got != "b" {
		t.Errorf("table cell: %q", got)
	}
	if blocks[6].Text != "fmt.Println(1)" {
		t.Errorf("code text: %q", blocks[6].Text)
	}
	if blocks[7].ImageData == nil || blocks[7].ImageData.AltText != "A chart of revenue" {
		t.Errorf("image alt: %+v", blocks[7].ImageData)
	}
}

func TestInlineSpans(t *testing.T) {
	spans := parseInline(`plain **bold** *it* ~~gone~~ <u>under</u> [go](https://go.dev) ` + "`x=1`")
	find := func(text string) *ir.Span {
		for i := range spans {
			if spans[i].Text == text {
				return &spans[i]
			}
		}
		t.Fatalf("no span %q in %+v", text, spans)
		return nil
	}
	if sp := find("bold"); sp.Style == nil || !sp.Style.Bold {
		t.Error("bold span missing style")
	}
	if sp := find("it"); sp.Style == nil || !sp.Style.Italic {
		t.Error("italic span missing style")
	}
	if sp := find("gone"); sp.Style == nil || !sp.Style.Strikethrough {
		t.Error("strikethrough span missing style")
	}
	if sp := find("under"); sp.Style == nil || !sp.Style.Underline {
		t.Error("underline span missing style")
	}
	if sp := find("go"); sp.Link != "https://go.dev" {
		t.Errorf("link span: %+v", sp)
	}
	if sp := find("x=1"); sp.Style == nil || sp.Style.FontName != "monospace" {
		t.Error("code span missing monospace style")
	}
}

func TestEscapesAndEdgeCases(t *testing.T) {
	spans := parseInline(`a \*literal\* star and 2 * 3 math`)
	var text string
	for _, sp := range spans {
		text += sp.Text
	}
	if text != "a *literal* star and 2 * 3 math" {
		t.Errorf("escape handling: %q", text)
	}
	if got := BlocksFromMarkdown(""); len(got) != 0 {
		t.Errorf("empty markdown produced %d blocks", len(got))
	}
}

// The VLM output must round-trip through the Markdown exporter: converting
// model Markdown to IR and exporting again yields equivalent Markdown.
func TestRoundTripThroughExporter(t *testing.T) {
	doc := PagesToIR([]string{"# Head\n\nA **bold** move.\n\n| A | B |\n| --- | --- |\n| 1 | 2 |"})
	var buf bytes.Buffer
	if err := markdown.New().Export(doc, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"# Head", "**bold**", "| A | B |", "| 1 | 2 |"} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("round-trip missing %q in:\n%s", want, out)
		}
	}
}

func TestPagesToIRAssignsIDs(t *testing.T) {
	doc := PagesToIR([]string{"one", "two"})
	if len(doc.Pages) != 2 {
		t.Fatalf("pages: %d", len(doc.Pages))
	}
	if doc.Pages[1].Number != 2 || doc.Pages[1].Blocks[0].ID == "" {
		t.Errorf("page 2 not finalized: %+v", doc.Pages[1].Blocks[0])
	}
}
