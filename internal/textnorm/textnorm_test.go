package textnorm

import (
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func TestCleanLigatures(t *testing.T) {
	cases := map[string]string{
		"oﬃce":      "office", // ffi ligature
		"ﬁle":       "file",   // fi
		"ﬂow":       "flow",   // fl
		"aﬀord":     "afford", // ff
		"suﬄe":      "suffle", // ffl -> "su" + "ffl" + "e"
		"ĳsselmeer": "ijsselmeer",
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanSpaces(t *testing.T) {
	// no-break space, zero-width space, multiple spaces, tab.
	in := "hello ​world\t\t  again"
	if got := Clean(in); got != "hello world again" {
		t.Errorf("Clean spaces = %q", got)
	}
	// soft hyphen removed.
	if got := Clean("cur­rent"); got != "current" {
		t.Errorf("soft hyphen = %q", got)
	}
	// leading/trailing collapse but newline preserved.
	if got := Clean("a  \n  b"); got != "a\nb" {
		t.Errorf("newline handling = %q", got)
	}
}

func TestCleanCodePreservesWhitespace(t *testing.T) {
	in := "func main() {\n\tx := 1\n}"
	if got := CleanCode(in); got != in {
		t.Errorf("CleanCode altered layout: %q", got)
	}
	// but still expands ligatures and folds nbsp.
	if got := CleanCode("deﬁne x"); got != "define x" {
		t.Errorf("CleanCode ligature/nbsp = %q", got)
	}
}

func TestDocumentNormalizesEverything(t *testing.T) {
	doc := &ir.Document{
		Metadata: ir.Metadata{Title: "  Report Q1  "},
		Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
			{Type: ir.Paragraph, Spans: []ir.Span{
				{Text: "The oﬃce "},
				{Text: "ﬁle​"},
			}},
			{Type: ir.Code, Text: "aﬀb\n  keep  spaces"},
			{Type: ir.Table, TableData: &ir.TableData{Rows: []*ir.TableRow{
				{Cells: []*ir.TableCell{{Blocks: []*ir.Block{
					{Type: ir.Paragraph, Text: "suﬄx"},
				}}}}},
			}},
		}}},
	}
	Document(doc)

	if doc.Metadata.Title != "Report Q1" {
		t.Errorf("metadata title = %q", doc.Metadata.Title)
	}
	para := doc.Pages[0].Blocks[0]
	// Spans cleaned and Text == concat(spans).
	if para.Spans[0].Text != "The office " || para.Spans[1].Text != "file" {
		t.Errorf("spans not normalized: %+v", para.Spans)
	}
	if para.Text != "The office file" {
		t.Errorf("block text != concat spans: %q", para.Text)
	}
	code := doc.Pages[0].Blocks[1]
	if code.Text != "affb\n  keep  spaces" {
		t.Errorf("code = %q (should expand ff, keep spaces)", code.Text)
	}
	cell := doc.Pages[0].Blocks[2].TableData.Rows[0].Cells[0].Blocks[0]
	if cell.Text != "sufflx" {
		t.Errorf("table cell = %q", cell.Text)
	}
}
