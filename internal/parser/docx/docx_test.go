package docx

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/cognita/cognita/internal/ir"
)

// buildDocx assembles a minimal DOCX container in memory from part paths
// to part contents.
func buildDocx(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", name, err)
		}
		if _, err := w.Write([]byte(parts[name])); err != nil {
			t.Fatalf("write zip entry %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

// wrapBody wraps body-level XML in a w:document envelope with the
// namespaces the tests use.
func wrapBody(inner string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document` +
		` xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"` +
		` xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"` +
		` xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"` +
		` xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"` +
		` xmlns:v="urn:schemas-microsoft-com:vml"` +
		`><w:body>` + inner + `</w:body></w:document>`
}

// parseDocx builds the container and parses it, failing the test on error.
func parseDocx(t *testing.T, parts map[string]string) *ir.Document {
	t.Helper()
	data := buildDocx(t, parts)
	res, err := New().Parse(context.Background(), data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if res.Document == nil {
		t.Fatal("Parse: Result.Document is nil")
	}
	if res.Primitives != nil {
		t.Fatal("Parse: Result.Primitives must be nil for DOCX")
	}
	return res.Document
}

// blocks returns the blocks of page n (1-based), failing if absent.
func pageBlocks(t *testing.T, doc *ir.Document, n int) []*ir.Block {
	t.Helper()
	if len(doc.Pages) < n {
		t.Fatalf("document has %d pages, want at least %d", len(doc.Pages), n)
	}
	return doc.Pages[n-1].Blocks
}

func para(text string) string {
	return `<w:p><w:r><w:t>` + text + `</w:t></w:r></w:p>`
}

func styledPara(styleID, text string) string {
	return `<w:p><w:pPr><w:pStyle w:val="` + styleID + `"/></w:pPr><w:r><w:t>` + text + `</w:t></w:r></w:p>`
}

func listPara(numID string, ilvl int, text string) string {
	return fmt.Sprintf(`<w:p><w:pPr><w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%s"/></w:numPr></w:pPr><w:r><w:t>%s</w:t></w:r></w:p>`, ilvl, numID, text)
}

const stylesHeader = `<?xml version="1.0"?><w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`

const numberingXML = `<?xml version="1.0"?>` +
	`<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:abstractNum w:abstractNumId="0">` +
	`<w:lvl w:ilvl="0"><w:numFmt w:val="bullet"/></w:lvl>` +
	`<w:lvl w:ilvl="1"><w:numFmt w:val="bullet"/></w:lvl>` +
	`</w:abstractNum>` +
	`<w:abstractNum w:abstractNumId="1">` +
	`<w:lvl w:ilvl="0"><w:numFmt w:val="decimal"/></w:lvl>` +
	`</w:abstractNum>` +
	`<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>` +
	`<w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num>` +
	`</w:numbering>`

func TestFormat(t *testing.T) {
	if got := New().Format(); got != ir.FormatDOCX {
		t.Fatalf("Format() = %q, want %q", got, ir.FormatDOCX)
	}
}

func TestParseSimpleParagraph(t *testing.T) {
	doc := parseDocx(t, map[string]string{
		"word/document.xml": wrapBody(para("Hello, world.")),
	})
	if doc.SourceFormat != ir.FormatDOCX {
		t.Errorf("SourceFormat = %q, want docx", doc.SourceFormat)
	}
	if doc.ID == "" {
		t.Error("document ID is empty")
	}
	if doc.Metadata.PageCount != 1 {
		t.Errorf("PageCount = %d, want 1", doc.Metadata.PageCount)
	}
	blocks := pageBlocks(t, doc, 1)
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	b := blocks[0]
	if b.Type != ir.Paragraph || b.Text != "Hello, world." {
		t.Errorf("block = %s %q, want paragraph %q", b.Type, b.Text, "Hello, world.")
	}
	if b.ID != "p1-b0" || b.Page != 1 || b.ReadingOrder != 0 {
		t.Errorf("block identity = (%q, page %d, order %d), want (p1-b0, 1, 0)", b.ID, b.Page, b.ReadingOrder)
	}
	if b.Confidence != 1.0 {
		t.Errorf("Confidence = %v, want 1.0", b.Confidence)
	}
}

func TestHeadings(t *testing.T) {
	styles := stylesHeader +
		`<w:style w:type="paragraph" w:styleId="Heading1"/>` +
		`<w:style w:type="paragraph" w:styleId="Heading3"/>` +
		`<w:style w:type="paragraph" w:styleId="FancyTitle"><w:basedOn w:val="Heading2"/></w:style>` +
		`</w:styles>`
	body := styledPara("Heading1", "Top") +
		styledPara("Heading3", "Deep") +
		styledPara("Title", "The Title") +
		styledPara("FancyTitle", "Inherited heading") +
		`<w:p><w:pPr><w:outlineLvl w:val="4"/></w:pPr><w:r><w:t>Outline</w:t></w:r></w:p>` +
		para("Body text")
	doc := parseDocx(t, map[string]string{
		"word/document.xml": wrapBody(body),
		"word/styles.xml":   styles,
	})
	blocks := pageBlocks(t, doc, 1)
	want := []struct {
		typ   ir.BlockType
		level int
		text  string
	}{
		{ir.Heading, 1, "Top"},
		{ir.Heading, 3, "Deep"},
		{ir.Heading, 1, "The Title"},
		{ir.Heading, 2, "Inherited heading"},
		{ir.Heading, 5, "Outline"},
		{ir.Paragraph, 0, "Body text"},
	}
	if len(blocks) != len(want) {
		t.Fatalf("got %d blocks, want %d", len(blocks), len(want))
	}
	for i, w := range want {
		b := blocks[i]
		if b.Type != w.typ || b.Level != w.level || b.Text != w.text {
			t.Errorf("block %d = (%s, level %d, %q), want (%s, level %d, %q)",
				i, b.Type, b.Level, b.Text, w.typ, w.level, w.text)
		}
	}
}

func TestStyledRuns(t *testing.T) {
	body := `<w:p>` +
		`<w:r><w:rPr><w:b/></w:rPr><w:t>B</w:t></w:r>` +
		`<w:r><w:rPr><w:i/></w:rPr><w:t>I</w:t></w:r>` +
		`<w:r><w:rPr><w:u w:val="single"/></w:rPr><w:t>U</w:t></w:r>` +
		`<w:r><w:rPr><w:strike/></w:rPr><w:t>S</w:t></w:r>` +
		`<w:r><w:t>a</w:t><w:tab/><w:t>b</w:t><w:br/><w:t xml:space="preserve"> c </w:t></w:r>` +
		`</w:p>`
	doc := parseDocx(t, map[string]string{"word/document.xml": wrapBody(body)})
	blocks := pageBlocks(t, doc, 1)
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	b := blocks[0]
	if want := "BIUSa\tb\n c "; b.Text != want {
		t.Errorf("Text = %q, want %q", b.Text, want)
	}
	wantSpans := []ir.Span{
		{Text: "B", Style: &ir.Style{Bold: true}},
		{Text: "I", Style: &ir.Style{Italic: true}},
		{Text: "U", Style: &ir.Style{Underline: true}},
		{Text: "S", Style: &ir.Style{Strikethrough: true}},
		{Text: "a\tb\n c "},
	}
	if !reflect.DeepEqual(b.Spans, wantSpans) {
		t.Errorf("Spans = %+v, want %+v", b.Spans, wantSpans)
	}
}

func TestStyleInheritance(t *testing.T) {
	styles := stylesHeader +
		`<w:style w:type="paragraph" w:styleId="Base"><w:rPr><w:b/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="Derived"><w:basedOn w:val="Base"/><w:rPr><w:i/></w:rPr></w:style>` +
		`</w:styles>`
	body := `<w:p><w:pPr><w:pStyle w:val="Derived"/></w:pPr>` +
		`<w:r><w:t>both</w:t></w:r>` +
		`<w:r><w:rPr><w:b w:val="0"/></w:rPr><w:t>italic only</w:t></w:r>` +
		`</w:p>`
	doc := parseDocx(t, map[string]string{
		"word/document.xml": wrapBody(body),
		"word/styles.xml":   styles,
	})
	b := pageBlocks(t, doc, 1)[0]
	wantSpans := []ir.Span{
		{Text: "both", Style: &ir.Style{Bold: true, Italic: true}},
		{Text: "italic only", Style: &ir.Style{Italic: true}},
	}
	if !reflect.DeepEqual(b.Spans, wantSpans) {
		t.Errorf("Spans = %+v, want %+v", b.Spans, wantSpans)
	}
}

func TestHyperlinks(t *testing.T) {
	rels := `<?xml version="1.0"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/" TargetMode="External"/>` +
		`</Relationships>`
	body := `<w:p>` +
		`<w:hyperlink r:id="rId1"><w:r><w:t>external</w:t></w:r></w:hyperlink>` +
		`<w:hyperlink w:anchor="section1"><w:r><w:t>internal</w:t></w:r></w:hyperlink>` +
		`<w:r><w:t>plain</w:t></w:r>` +
		`</w:p>`
	doc := parseDocx(t, map[string]string{
		"word/document.xml":            wrapBody(body),
		"word/_rels/document.xml.rels": rels,
	})
	b := pageBlocks(t, doc, 1)[0]
	wantSpans := []ir.Span{
		{Text: "external", Link: "https://example.com/"},
		{Text: "internal", Link: "#section1"},
		{Text: "plain"},
	}
	if !reflect.DeepEqual(b.Spans, wantSpans) {
		t.Errorf("Spans = %+v, want %+v", b.Spans, wantSpans)
	}
}

func TestLists(t *testing.T) {
	body := listPara("1", 0, "A") +
		listPara("1", 0, "B") +
		listPara("1", 1, "B1") +
		listPara("1", 1, "B2") +
		listPara("1", 0, "C") +
		listPara("2", 0, "One") +
		listPara("2", 0, "Two") +
		para("after")
	doc := parseDocx(t, map[string]string{
		"word/document.xml":  wrapBody(body),
		"word/numbering.xml": numberingXML,
	})
	blocks := pageBlocks(t, doc, 1)
	if len(blocks) != 3 {
		t.Fatalf("got %d top-level blocks, want 3 (bullet list, numbered list, paragraph)", len(blocks))
	}

	bullets := blocks[0]
	if bullets.Type != ir.List || bullets.Level != 0 {
		t.Fatalf("block 0 = (%s, level %d), want (list, 0)", bullets.Type, bullets.Level)
	}
	if ordered, _ := bullets.Metadata["ordered"].(bool); ordered {
		t.Error("bullet list has Metadata[ordered] = true, want false")
	}
	if len(bullets.Children) != 3 {
		t.Fatalf("bullet list has %d items, want 3", len(bullets.Children))
	}
	for i, wantText := range []string{"A", "B", "C"} {
		it := bullets.Children[i]
		if it.Type != ir.ListItem || it.Level != 0 || it.Text != wantText {
			t.Errorf("item %d = (%s, level %d, %q), want (list_item, 0, %q)", i, it.Type, it.Level, it.Text, wantText)
		}
	}
	itemB := bullets.Children[1]
	if len(itemB.Children) != 1 {
		t.Fatalf("item B has %d children, want 1 nested list", len(itemB.Children))
	}
	nested := itemB.Children[0]
	if nested.Type != ir.List || nested.Level != 1 {
		t.Fatalf("nested block = (%s, level %d), want (list, 1)", nested.Type, nested.Level)
	}
	if ordered, _ := nested.Metadata["ordered"].(bool); ordered {
		t.Error("nested list Metadata[ordered] = true, want false")
	}
	if len(nested.Children) != 2 || nested.Children[0].Text != "B1" || nested.Children[1].Text != "B2" {
		t.Errorf("nested items = %+v, want B1, B2", nested.Children)
	}
	if nested.Children[0].Level != 1 {
		t.Errorf("nested item level = %d, want 1", nested.Children[0].Level)
	}

	numberedList := blocks[1]
	if numberedList.Type != ir.List {
		t.Fatalf("block 1 type = %s, want list", numberedList.Type)
	}
	if ordered, _ := numberedList.Metadata["ordered"].(bool); !ordered {
		t.Error("numbered list Metadata[ordered] = false, want true")
	}
	if len(numberedList.Children) != 2 || numberedList.Children[0].Text != "One" || numberedList.Children[1].Text != "Two" {
		t.Errorf("numbered items wrong: %+v", numberedList.Children)
	}

	if blocks[2].Type != ir.Paragraph || blocks[2].Text != "after" {
		t.Errorf("block 2 = (%s, %q), want (paragraph, after)", blocks[2].Type, blocks[2].Text)
	}
}

func TestTable(t *testing.T) {
	body := `<w:tbl>` +
		`<w:tr><w:trPr><w:tblHeader/></w:trPr>` +
		`<w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr>` + para("A") + `</w:tc>` +
		`<w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr>` + para("B") + `</w:tc>` +
		`</w:tr>` +
		`<w:tr>` +
		`<w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>` +
		`<w:tc>` + para("C") + `</w:tc>` +
		`<w:tc>` + para("D") + `</w:tc>` +
		`</w:tr>` +
		`</w:tbl>`
	doc := parseDocx(t, map[string]string{"word/document.xml": wrapBody(body)})
	blocks := pageBlocks(t, doc, 1)
	if len(blocks) != 1 || blocks[0].Type != ir.Table {
		t.Fatalf("got %d blocks (first %v), want 1 table", len(blocks), blocks[0].Type)
	}
	td := blocks[0].TableData
	if td == nil {
		t.Fatal("TableData is nil")
	}
	if td.HeaderRows != 1 {
		t.Errorf("HeaderRows = %d, want 1", td.HeaderRows)
	}
	if len(td.Rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(td.Rows))
	}
	r0, r1 := td.Rows[0], td.Rows[1]
	if len(r0.Cells) != 2 {
		t.Fatalf("row 0 has %d cells, want 2", len(r0.Cells))
	}
	if r0.Cells[0].RowSpan != 2 || r0.Cells[0].CellText() != "A" {
		t.Errorf("cell A = rowspan %d text %q, want rowspan 2 text A", r0.Cells[0].RowSpan, r0.Cells[0].CellText())
	}
	if r0.Cells[1].ColSpan != 2 || r0.Cells[1].CellText() != "B" {
		t.Errorf("cell B = colspan %d text %q, want colspan 2 text B", r0.Cells[1].ColSpan, r0.Cells[1].CellText())
	}
	if len(r1.Cells) != 2 {
		t.Fatalf("row 1 has %d cells, want 2 (vMerge continuation folded away)", len(r1.Cells))
	}
	if r1.Cells[0].CellText() != "C" || r1.Cells[1].CellText() != "D" {
		t.Errorf("row 1 = %q, %q; want C, D", r1.Cells[0].CellText(), r1.Cells[1].CellText())
	}
	// Cell paragraphs are real blocks with assigned IDs.
	if cb := r0.Cells[0].Blocks; len(cb) != 1 || cb[0].Type != ir.Paragraph || cb[0].ID == "" {
		t.Errorf("cell A blocks = %+v, want one identified paragraph", cb)
	}
}

func TestImage(t *testing.T) {
	pngBytes := "\x89PNG\r\n\x1a\nfakebytes"
	rels := `<?xml version="1.0"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/>` +
		`</Relationships>`
	body := `<w:p><w:r><w:drawing><wp:inline>` +
		`<wp:extent cx="914400" cy="457200"/>` +
		`<wp:docPr id="1" name="Picture 1" descr="a red dot"/>` +
		`<a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="rId5"/></pic:blipFill></pic:pic></a:graphicData></a:graphic>` +
		`</wp:inline></w:drawing></w:r></w:p>`
	doc := parseDocx(t, map[string]string{
		"word/document.xml":            wrapBody(body),
		"word/_rels/document.xml.rels": rels,
		"word/media/image1.png":        pngBytes,
	})
	blocks := pageBlocks(t, doc, 1)
	if len(blocks) != 1 || blocks[0].Type != ir.Image {
		t.Fatalf("got %d blocks (first %v), want 1 image", len(blocks), blocks[0].Type)
	}
	img := blocks[0].ImageData
	if img == nil {
		t.Fatal("ImageData is nil")
	}
	if img.MIME != "image/png" {
		t.Errorf("MIME = %q, want image/png", img.MIME)
	}
	if img.Width != 96 || img.Height != 48 {
		t.Errorf("size = %dx%d px, want 96x48", img.Width, img.Height)
	}
	if img.Name != "Picture 1" || img.AltText != "a red dot" {
		t.Errorf("name/alt = %q/%q, want Picture 1/a red dot", img.Name, img.AltText)
	}
	if !bytes.Equal(img.Data, []byte(pngBytes)) {
		t.Errorf("image bytes mismatch: got %d bytes", len(img.Data))
	}
	if wpt := blocks[0].Metadata["width_pt"]; wpt != 72.0 {
		t.Errorf("Metadata[width_pt] = %v, want 72", wpt)
	}
	if hpt := blocks[0].Metadata["height_pt"]; hpt != 36.0 {
		t.Errorf("Metadata[height_pt] = %v, want 36", hpt)
	}
}

func TestPageBreaks(t *testing.T) {
	body := para("First page") +
		`<w:p><w:r><w:t>Before</w:t><w:br w:type="page"/><w:t>After</w:t></w:r></w:p>` +
		`<w:p><w:r><w:lastRenderedPageBreak/><w:t>Still second</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pageBreakBefore/></w:pPr><w:r><w:t>Third page</w:t></w:r></w:p>`
	doc := parseDocx(t, map[string]string{"word/document.xml": wrapBody(body)})
	if len(doc.Pages) != 3 {
		t.Fatalf("got %d pages, want 3", len(doc.Pages))
	}
	if doc.Metadata.PageCount != 3 {
		t.Errorf("PageCount = %d, want 3", doc.Metadata.PageCount)
	}
	wantPages := [][]string{
		{"First page", "Before"},
		{"After", "Still second"},
		{"Third page"},
	}
	for pi, wantTexts := range wantPages {
		page := doc.Pages[pi]
		if page.Number != pi+1 {
			t.Errorf("page %d Number = %d", pi, page.Number)
		}
		if len(page.Blocks) != len(wantTexts) {
			t.Fatalf("page %d has %d blocks, want %d", pi+1, len(page.Blocks), len(wantTexts))
		}
		for bi, want := range wantTexts {
			if got := page.Blocks[bi].Text; got != want {
				t.Errorf("page %d block %d = %q, want %q", pi+1, bi, got, want)
			}
			if page.Blocks[bi].Page != pi+1 {
				t.Errorf("page %d block %d has Page=%d", pi+1, bi, page.Blocks[bi].Page)
			}
		}
	}
}

func TestMetadata(t *testing.T) {
	core := `<?xml version="1.0"?>` +
		`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"` +
		` xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/"` +
		` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<dc:title>My Title</dc:title>` +
		`<dc:creator>Jane Doe</dc:creator>` +
		`<dc:subject>Testing</dc:subject>` +
		`<cp:keywords>alpha, beta</cp:keywords>` +
		`<dcterms:created xsi:type="dcterms:W3CDTF">2024-05-01T10:00:00Z</dcterms:created>` +
		`<dcterms:modified xsi:type="dcterms:W3CDTF">2024-06-02T11:30:00Z</dcterms:modified>` +
		`</cp:coreProperties>`
	app := `<?xml version="1.0"?>` +
		`<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties">` +
		`<Application>Microsoft Office Word</Application>` +
		`</Properties>`
	doc := parseDocx(t, map[string]string{
		"word/document.xml": wrapBody(para("x")),
		"docProps/core.xml": core,
		"docProps/app.xml":  app,
	})
	m := doc.Metadata
	if m.Title != "My Title" || m.Author != "Jane Doe" || m.Subject != "Testing" || m.Keywords != "alpha, beta" {
		t.Errorf("core metadata = %+v", m)
	}
	if m.Creator != "Microsoft Office Word" {
		t.Errorf("Creator = %q, want Microsoft Office Word", m.Creator)
	}
	wantCreated := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	if m.CreatedAt == nil || !m.CreatedAt.Equal(wantCreated) {
		t.Errorf("CreatedAt = %v, want %v", m.CreatedAt, wantCreated)
	}
	wantModified := time.Date(2024, 6, 2, 11, 30, 0, 0, time.UTC)
	if m.ModifiedAt == nil || !m.ModifiedAt.Equal(wantModified) {
		t.Errorf("ModifiedAt = %v, want %v", m.ModifiedAt, wantModified)
	}
	if m.PageCount != 1 {
		t.Errorf("PageCount = %d, want 1", m.PageCount)
	}
}

func TestTrackedChanges(t *testing.T) {
	body := `<w:p>` +
		`<w:r><w:t xml:space="preserve">keep </w:t></w:r>` +
		`<w:ins w:id="1"><w:r><w:t>inserted</w:t></w:r></w:ins>` +
		`<w:del w:id="2"><w:r><w:delText>deleted</w:delText></w:r></w:del>` +
		`</w:p>`
	doc := parseDocx(t, map[string]string{"word/document.xml": wrapBody(body)})
	b := pageBlocks(t, doc, 1)[0]
	if b.Text != "keep inserted" {
		t.Errorf("Text = %q, want %q", b.Text, "keep inserted")
	}
}

func TestCorruptZip(t *testing.T) {
	if _, err := New().Parse(context.Background(), []byte("this is not a zip file")); err == nil {
		t.Fatal("Parse(corrupt zip) returned nil error")
	}
}

func TestMissingDocumentPart(t *testing.T) {
	data := buildDocx(t, map[string]string{"word/styles.xml": stylesHeader + `</w:styles>`})
	if _, err := New().Parse(context.Background(), data); err == nil {
		t.Fatal("Parse(container without document.xml) returned nil error")
	}
}

func TestMalformedDocumentXML(t *testing.T) {
	data := buildDocx(t, map[string]string{"word/document.xml": `<w:document><w:body>`})
	if _, err := New().Parse(context.Background(), data); err == nil {
		t.Fatal("Parse(malformed document.xml) returned nil error")
	}
}

func TestCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data := buildDocx(t, map[string]string{"word/document.xml": wrapBody(para("x"))})
	if _, err := New().Parse(ctx, data); err == nil {
		t.Fatal("Parse with cancelled context returned nil error")
	}
}

func TestDeterminism(t *testing.T) {
	parts := map[string]string{
		"word/document.xml": wrapBody(
			styledPara("Heading1", "H") +
				listPara("1", 0, "item") +
				para("text") +
				`<w:p><w:pPr><w:pageBreakBefore/></w:pPr><w:r><w:t>p2</w:t></w:r></w:p>`),
		"word/numbering.xml": numberingXML,
	}
	data := buildDocx(t, parts)
	p := New()
	first, err := p.Parse(context.Background(), data)
	if err != nil {
		t.Fatalf("Parse #1: %v", err)
	}
	second, err := p.Parse(context.Background(), data)
	if err != nil {
		t.Fatalf("Parse #2: %v", err)
	}
	if !reflect.DeepEqual(first.Document, second.Document) {
		t.Error("identical input produced different documents")
	}
}
