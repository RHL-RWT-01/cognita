package html

import (
	"context"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func parse(t *testing.T, src string) *ir.Document {
	t.Helper()
	res, err := New().Parse(context.Background(), []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return res.Document
}

func blocks(doc *ir.Document) []*ir.Block { return doc.Pages[0].Blocks }

func TestHeadingsParagraphsInline(t *testing.T) {
	doc := parse(t, `<html><head><title>My Page</title></head><body>
		<h2>Overview</h2>
		<p>Hello <strong>bold</strong> and <a href="https://x.com">link</a> &amp; more.</p>
	</body></html>`)

	if doc.Metadata.Title != "My Page" {
		t.Errorf("title = %q", doc.Metadata.Title)
	}
	bs := blocks(doc)
	if bs[0].Type != ir.Heading || bs[0].Level != 2 || bs[0].Text != "Overview" {
		t.Errorf("heading: %+v", bs[0])
	}
	p := bs[1]
	if p.Type != ir.Paragraph {
		t.Fatalf("want paragraph, got %s", p.Type)
	}
	if p.Text != "Hello bold and link & more." {
		t.Errorf("text = %q", p.Text)
	}
	var bold, linked bool
	for _, s := range p.Spans {
		if s.Text == "bold" && s.Style != nil && s.Style.Bold {
			bold = true
		}
		if s.Text == "link" && s.Link == "https://x.com" {
			linked = true
		}
	}
	if !bold || !linked {
		t.Errorf("inline styling lost: %+v", p.Spans)
	}
}

func TestNestedList(t *testing.T) {
	doc := parse(t, `<ul>
		<li>first</li>
		<li>second<ol><li>nested a</li><li>nested b</li></ol></li>
	</ul>`)
	bs := blocks(doc)
	if bs[0].Type != ir.List {
		t.Fatalf("want list, got %s", bs[0].Type)
	}
	if ordered, _ := bs[0].Metadata["ordered"].(bool); ordered {
		t.Error("ul must be unordered")
	}
	if len(bs[0].Children) != 2 {
		t.Fatalf("items: %d", len(bs[0].Children))
	}
	second := bs[0].Children[1]
	if second.Text != "second" {
		t.Errorf("item text = %q", second.Text)
	}
	if len(second.Children) != 1 || second.Children[0].Type != ir.List {
		t.Fatalf("nested list missing: %+v", second.Children)
	}
	sub := second.Children[0]
	if ordered, _ := sub.Metadata["ordered"].(bool); !ordered {
		t.Error("nested ol must be ordered")
	}
	if sub.Children[0].Text != "nested a" {
		t.Errorf("nested item = %q", sub.Children[0].Text)
	}
}

func TestTable(t *testing.T) {
	doc := parse(t, `<table>
		<thead><tr><th>Name</th><th>Qty</th></tr></thead>
		<tbody>
			<tr><td>Bolt</td><td>12</td></tr>
			<tr><td colspan="2">merged</td></tr>
		</tbody>
	</table>`)
	tbl := blocks(doc)[0]
	if tbl.Type != ir.Table {
		t.Fatalf("want table, got %s", tbl.Type)
	}
	if tbl.TableData.HeaderRows != 1 {
		t.Errorf("header rows = %d, want 1", tbl.TableData.HeaderRows)
	}
	if len(tbl.TableData.Rows) != 3 {
		t.Fatalf("rows = %d", len(tbl.TableData.Rows))
	}
	if got := tbl.TableData.Rows[0].Cells[0].CellText(); got != "Name" {
		t.Errorf("header cell = %q", got)
	}
	if got := tbl.TableData.Rows[2].Cells[0].ColSpan; got != 2 {
		t.Errorf("colspan = %d, want 2", got)
	}
}

func TestPreAndBlockquote(t *testing.T) {
	doc := parse(t, "<pre>line one\n  line two</pre><blockquote>quoted text</blockquote>")
	bs := blocks(doc)
	if bs[0].Type != ir.Code || bs[0].Text != "line one\n  line two" {
		t.Errorf("pre: %+v", bs[0])
	}
	if bs[1].Type != ir.Quote || bs[1].Text != "quoted text" {
		t.Errorf("blockquote: %+v", bs[1])
	}
}

func TestDataURIImage(t *testing.T) {
	// 1x1 red PNG-ish payload (bytes need not be a real PNG for this test).
	doc := parse(t, `<p>before</p><img src="data:image/png;base64,AQIDBA==" alt="dot"><p>after</p>`)
	var img *ir.Block
	for _, b := range blocks(doc) {
		if b.Type == ir.Image {
			img = b
		}
	}
	if img == nil {
		t.Fatal("image block missing")
	}
	if img.ImageData.MIME != "image/png" || len(img.ImageData.Data) != 4 {
		t.Errorf("data uri decode: %+v", img.ImageData)
	}
	if img.ImageData.AltText != "dot" {
		t.Errorf("alt = %q", img.ImageData.AltText)
	}
}

func TestScriptStyleIgnored(t *testing.T) {
	doc := parse(t, `<style>.x{color:red}</style><p>visible</p><script>alert('<b>x</b>')</script>`)
	bs := blocks(doc)
	if len(bs) != 1 || bs[0].Text != "visible" {
		t.Errorf("script/style leaked: %+v", summary(bs))
	}
}

func TestMalformedTolerated(t *testing.T) {
	// Unclosed tags, stray '<', missing end tags.
	doc := parse(t, `<p>one<p>two<div>three <b>bold`)
	bs := blocks(doc)
	var texts []string
	for _, b := range bs {
		texts = append(texts, b.Text)
	}
	joined := strings.Join(texts, "|")
	if !strings.Contains(joined, "one") || !strings.Contains(joined, "two") || !strings.Contains(joined, "three bold") {
		t.Errorf("malformed recovery: %q", joined)
	}
}

func TestEntities(t *testing.T) {
	doc := parse(t, `<p>&lt;tag&gt; &amp; caf&eacute; &#8364; &#x2014;</p>`)
	if got := blocks(doc)[0].Text; got != "<tag> & café € —" {
		t.Errorf("entities = %q", got)
	}
}

func TestEmptyDocument(t *testing.T) {
	doc := parse(t, `<html><body></body></html>`)
	if len(doc.Pages) != 1 {
		t.Fatalf("pages = %d", len(doc.Pages))
	}
}

func summary(bs []*ir.Block) []string {
	var out []string
	for _, b := range bs {
		out = append(out, string(b.Type)+":"+b.Text)
	}
	return out
}
