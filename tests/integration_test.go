// Package tests contains end-to-end integration tests: real DOCX and PDF
// bytes go in through the HTTP API and structured IR, Markdown and text
// come out. Sample documents are built in-process so the corpus is
// self-contained and deterministic.
package tests

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/api"
	"github.com/cognita/cognita/internal/document"
	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/ocr"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/parser/docx"
	"github.com/cognita/cognita/internal/parser/email"
	"github.com/cognita/cognita/internal/parser/html"
	imageparser "github.com/cognita/cognita/internal/parser/image"
	"github.com/cognita/cognita/internal/parser/pdf"
	"github.com/cognita/cognita/internal/parser/pptx"
	"github.com/cognita/cognita/internal/parser/xlsx"
)

var registerOnce = func() bool {
	parser.Register(pdf.New())
	parser.Register(docx.New())
	parser.Register(xlsx.New())
	parser.Register(pptx.New())
	parser.Register(html.New())
	parser.Register(email.New())
	parser.Register(imageparser.New())
	return true
}()

func newTestServer() *httptest.Server {
	manager := document.NewManager(document.WithStages(ocr.NewStage(ocr.NewBuiltin())))
	s := api.NewServer(manager, api.Options{Version: "test"})
	return httptest.NewServer(s.Handler())
}

// --- sample document builders -------------------------------------------

// buildDOCX assembles a small but structurally rich DOCX in memory.
func buildDOCX(t *testing.T) []byte {
	t.Helper()
	documentXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
            xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Quarterly Report</w:t></w:r></w:p>
    <w:p><w:r><w:t xml:space="preserve">Revenue grew </w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t>strongly</w:t></w:r><w:r><w:t xml:space="preserve"> this quarter.</w:t></w:r></w:p>
    <w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>First item</w:t></w:r></w:p>
    <w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Second item</w:t></w:r></w:p>
    <w:tbl>
      <w:tr><w:tc><w:p><w:r><w:t>Metric</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Value</w:t></w:r></w:p></w:tc></w:tr>
      <w:tr><w:tc><w:p><w:r><w:t>Revenue</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>42</w:t></w:r></w:p></w:tc></w:tr>
    </w:tbl>
    <w:p><w:hyperlink r:id="rId5"><w:r><w:t>Our website</w:t></w:r></w:hyperlink></w:p>
  </w:body>
</w:document>`

	stylesXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:style w:type="paragraph" w:styleId="Heading1">
    <w:name w:val="heading 1"/>
    <w:pPr><w:outlineLvl w:val="0"/></w:pPr>
  </w:style>
</w:styles>`

	numberingXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:abstractNum w:abstractNumId="0">
    <w:lvl w:ilvl="0"><w:numFmt w:val="bullet"/><w:lvlText w:val="&#8226;"/></w:lvl>
  </w:abstractNum>
  <w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>
</w:numbering>`

	relsXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com" TargetMode="External"/>
</Relationships>`

	coreXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"
                   xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title>Quarterly Report</dc:title>
  <dc:creator>Integration Test</dc:creator>
</cp:coreProperties>`

	contentTypes := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="xml" ContentType="application/xml"/>
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>`

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	parts := map[string]string{
		"[Content_Types].xml":          contentTypes,
		"word/document.xml":            documentXML,
		"word/styles.xml":              stylesXML,
		"word/numbering.xml":           numberingXML,
		"word/_rels/document.xml.rels": relsXML,
		"docProps/core.xml":            coreXML,
	}
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// buildPDF assembles a valid single-page PDF with a classic xref table,
// computing byte offsets exactly.
func buildPDF(t *testing.T) []byte {
	t.Helper()
	content := "BT /F1 24 Tf 72 720 Td (Cognita PDF Sample) Tj ET\n" +
		"BT /F1 11 Tf 72 680 Td (Body text extracted from first principles.) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objects)+1)
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefPos)
	return buf.Bytes()
}

// --- helpers --------------------------------------------------------------

type parseResponse struct {
	Document   *ir.Document `json:"document"`
	Markdown   string       `json:"markdown"`
	Text       string       `json:"text"`
	Metadata   *ir.Metadata `json:"metadata"`
	PageImages []struct {
		Page   int    `json:"page"`
		MIME   string `json:"mime"`
		Data   []byte `json:"data"`
		Source string `json:"source"`
	} `json:"page_images"`
}

func postFile(t *testing.T, url string, filename string, data []byte) (*http.Response, parseResponse) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url+"/v1/parse", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var pr parseResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, &pr); err != nil {
			t.Fatalf("invalid response JSON: %v\n%s", err, raw)
		}
	}
	return resp, pr
}

// --- tests -----------------------------------------------------------------

func TestHealthAndVersion(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status %d", resp.StatusCode)
	}

	resp, err = http.Get(ts.URL + "/version")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v struct {
		Formats []string `json:"formats"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	if len(v.Formats) != 7 {
		t.Errorf("want 7 registered formats, got %v", v.Formats)
	}
}

func TestParseDOCXEndToEnd(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, pr := postFile(t, ts.URL, "report.docx", buildDOCX(t))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if pr.Document == nil || pr.Document.SourceFormat != ir.FormatDOCX {
		t.Fatalf("bad document: %+v", pr.Document)
	}
	if pr.Metadata == nil || pr.Metadata.Title != "Quarterly Report" {
		t.Errorf("metadata title missing: %+v", pr.Metadata)
	}
	if !strings.Contains(pr.Markdown, "# Quarterly Report") {
		t.Errorf("markdown missing heading:\n%s", pr.Markdown)
	}
	if !strings.Contains(pr.Markdown, "**strongly**") {
		t.Errorf("markdown missing bold span:\n%s", pr.Markdown)
	}
	if !strings.Contains(pr.Markdown, "[Our website](https://example.com)") {
		t.Errorf("markdown missing hyperlink:\n%s", pr.Markdown)
	}
	if !strings.Contains(pr.Markdown, "| Metric | Value |") {
		t.Errorf("markdown missing table:\n%s", pr.Markdown)
	}
	if !strings.Contains(pr.Text, "First item") {
		t.Errorf("text missing list item:\n%s", pr.Text)
	}

	// Structure: first block is a level-1 heading.
	first := pr.Document.Pages[0].Blocks[0]
	if first.Type != ir.Heading || first.Level != 1 {
		t.Errorf("first block = %s level %d, want heading level 1", first.Type, first.Level)
	}
}

func TestParsePDFEndToEnd(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, pr := postFile(t, ts.URL, "sample.pdf", buildPDF(t))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if pr.Document == nil || pr.Document.SourceFormat != ir.FormatPDF {
		t.Fatalf("bad document: %+v", pr.Document)
	}
	if len(pr.Document.Pages) != 1 {
		t.Fatalf("want 1 page, got %d", len(pr.Document.Pages))
	}
	page := pr.Document.Pages[0]
	if page.Width != 612 || page.Height != 792 {
		t.Errorf("page dims %vx%v, want 612x792", page.Width, page.Height)
	}
	if !strings.Contains(pr.Text, "Cognita PDF Sample") {
		t.Errorf("text missing title fragment:\n%s", pr.Text)
	}
	if !strings.Contains(pr.Text, "first principles") {
		t.Errorf("text missing body fragment:\n%s", pr.Text)
	}
	// The 24pt line should be classified as a heading over the 11pt body.
	var foundHeading bool
	for _, b := range page.Blocks {
		if b.Type == ir.Heading && strings.Contains(b.Text, "Cognita PDF Sample") {
			foundHeading = true
		}
	}
	if !foundHeading {
		t.Errorf("24pt title not classified as heading; blocks: %s", blockSummary(page.Blocks))
	}
}

func TestParseErrors(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	// Unknown format → 415.
	resp, _ := postFile(t, ts.URL, "notes.txt", []byte("just some text"))
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("unknown format: status %d, want 415", resp.StatusCode)
	}

	// Empty multipart file → 4xx, never 5xx.
	resp, _ = postFile(t, ts.URL, "empty.pdf", nil)
	if resp.StatusCode >= 500 {
		t.Errorf("empty file must not 5xx, got %d", resp.StatusCode)
	}

	// Corrupt PDF → 4xx, never 5xx.
	resp, _ = postFile(t, ts.URL, "broken.pdf", []byte("%PDF-1.7\ngarbage"))
	if resp.StatusCode >= 500 {
		t.Errorf("corrupt pdf must not 5xx, got %d", resp.StatusCode)
	}
}

func TestExportEndpoint(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	_, pr := postFile(t, ts.URL, "report.docx", buildDOCX(t))
	irJSON, err := json.Marshal(pr.Document)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/v1/export?format=markdown", "application/json", bytes.NewReader(irJSON))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, out)
	}
	if !strings.Contains(string(out), "# Quarterly Report") {
		t.Errorf("re-export mismatch:\n%s", out)
	}
}

func blockSummary(blocks []*ir.Block) string {
	var parts []string
	for _, b := range blocks {
		parts = append(parts, fmt.Sprintf("%s(%q)", b.Type, b.Text))
	}
	return strings.Join(parts, ", ")
}
