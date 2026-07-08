package html

import (
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func render(t *testing.T, blocks ...*ir.Block) string {
	t.Helper()
	var sb strings.Builder
	doc := &ir.Document{Pages: []*ir.Page{{Number: 1, Blocks: blocks}}}
	if err := New().Export(doc, &sb); err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

func TestSemanticElements(t *testing.T) {
	out := render(t,
		&ir.Block{Type: ir.Heading, Level: 2, Text: "Title"},
		&ir.Block{Type: ir.Paragraph, Spans: []ir.Span{
			{Text: "Bold", Style: &ir.Style{Bold: true}},
			{Text: " and "},
			{Text: "link", Link: "https://example.com"},
		}},
		&ir.Block{Type: ir.Code, Text: "x < 1 && y > 2"},
		&ir.Block{Type: ir.Header, Text: "furniture"},
	)
	for _, want := range []string{
		"<h2>Title</h2>",
		"<strong>Bold</strong>",
		`<a href="https://example.com">link</a>`,
		"<pre><code>x &lt; 1 &amp;&amp; y &gt; 2</code></pre>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "furniture") {
		t.Errorf("page furniture leaked:\n%s", out)
	}
}

func TestListAndTable(t *testing.T) {
	cell := func(s string) *ir.TableCell {
		return &ir.TableCell{Blocks: []*ir.Block{{Type: ir.Paragraph, Text: s}}}
	}
	out := render(t,
		&ir.Block{Type: ir.List, Metadata: map[string]any{"ordered": true}, Children: []*ir.Block{
			{Type: ir.ListItem, Text: "one"},
		}},
		&ir.Block{Type: ir.Table, TableData: &ir.TableData{Rows: []*ir.TableRow{
			{Cells: []*ir.TableCell{cell("H1"), cell("H2")}},
			{Cells: []*ir.TableCell{{Blocks: []*ir.Block{{Type: ir.Paragraph, Text: "wide"}}, ColSpan: 2}}},
		}}},
	)
	for _, want := range []string{"<ol>", "<li>one</li>", "<th>H1 </th>", `colspan="2"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestImageDataURI(t *testing.T) {
	out := render(t, &ir.Block{Type: ir.Image, ImageData: &ir.ImageData{
		MIME: "image/png", Data: []byte{1, 2, 3}, AltText: "chart",
	}})
	if !strings.Contains(out, `src="data:image/png;base64,AQID"`) || !strings.Contains(out, `alt="chart"`) {
		t.Errorf("image markup:\n%s", out)
	}
}

func TestEscaping(t *testing.T) {
	out := render(t, &ir.Block{Type: ir.Paragraph, Text: `<script>alert("x")</script>`})
	if strings.Contains(out, "<script>") {
		t.Errorf("unescaped HTML:\n%s", out)
	}
}
