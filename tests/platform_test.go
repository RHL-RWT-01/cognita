package tests

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/chunk"
	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/storage"
)

// newMultipart writes a single-file multipart body into buf and returns
// the content type.
func newMultipart(t *testing.T, buf *bytes.Buffer, filename string, data []byte) string {
	t.Helper()
	mw := multipart.NewWriter(buf)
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
	return mw.FormDataContentType()
}

// buildScanPNG renders text with the OCR test font as a PNG "scan".
func buildScanPNG(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, font.RenderText(text, 3)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// buildScannedPDF builds a PDF whose single page contains no text — only a
// full-page grayscale image of rendered text, exactly like a scanner
// produces.
func buildScannedPDF(t *testing.T, text string) []byte {
	t.Helper()
	img := font.RenderText(text, 3)
	w, h := img.Bounds().Dx(), img.Bounds().Dy()

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	for y := 0; y < h; y++ {
		zw.Write(img.Pix[y*img.Stride : y*img.Stride+w])
	}
	zw.Close()

	content := fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im1 Do Q", w, h)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] "+
			"/Resources << /XObject << /Im1 5 0 R >> >> /Contents 4 0 R >>", w, h),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"", // placeholder: image stream is assembled below
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects[:4] {
		offsets[i+1] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	offsets[5] = buf.Len()
	fmt.Fprintf(&buf, "5 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d "+
		"/ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
		w, h, comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 6\n0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestScannedImageEndToEnd(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, pr := postFile(t, ts.URL, "scan.png", buildScanPNG(t, "Invoice Number 42"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if pr.Document == nil || pr.Document.SourceFormat != ir.FormatImage {
		t.Fatalf("source format: %+v", pr.Document)
	}
	if !strings.Contains(pr.Text, "Invoice Number 42") {
		t.Errorf("OCR text missing:\n%q", pr.Text)
	}
	if got := pr.Document.Metadata.Custom["ocr_engine"]; got != "builtin" {
		t.Errorf("ocr_engine metadata: %v", pr.Document.Metadata.Custom)
	}
}

func TestScannedPDFEndToEnd(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, pr := postFile(t, ts.URL, "scan.pdf", buildScannedPDF(t, "Scanned contract page"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if pr.Document.SourceFormat != ir.FormatPDF {
		t.Fatalf("source format: %v", pr.Document.SourceFormat)
	}
	if !strings.Contains(pr.Text, "Scanned contract page") {
		t.Errorf("OCR text missing from scanned PDF:\n%q", pr.Text)
	}
}

func TestChunkEndpoint(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	// Multipart upload → parse + chunk.
	var body bytes.Buffer
	mw := newMultipart(t, &body, "report.docx", buildDOCX(t))
	resp, err := http.Post(ts.URL+"/v1/chunk?max_chars=300", mw, &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		DocumentID string        `json:"document_id"`
		Count      int           `json:"count"`
		Chunks     []chunk.Chunk `json:"chunks"`
	}
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Count == 0 || out.DocumentID == "" {
		t.Fatalf("chunk response: %s", raw)
	}
	first := out.Chunks[0]
	if len(first.HeadingPath) == 0 || first.HeadingPath[0] != "Quarterly Report" {
		t.Errorf("heading path: %v", first.HeadingPath)
	}
	if len(first.BlockIDs) == 0 || len(first.Pages) == 0 {
		t.Errorf("grounding missing: %+v", first)
	}
}

func TestDocumentStoreLifecycle(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	// Store.
	var body bytes.Buffer
	ct := newMultipart(t, &body, "report.docx", buildDOCX(t))
	resp, err := http.Post(ts.URL+"/v1/documents", ct, &body)
	if err != nil {
		t.Fatal(err)
	}
	var sum storage.Summary
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("store status %d: %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &sum); err != nil {
		t.Fatal(err)
	}
	if sum.ID == "" || sum.Name != "report.docx" || sum.Title != "Quarterly Report" {
		t.Fatalf("summary: %+v", sum)
	}

	// List.
	resp, _ = http.Get(ts.URL + "/v1/documents")
	var list struct {
		Documents []storage.Summary `json:"documents"`
	}
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list.Documents) != 1 || list.Documents[0].ID != sum.ID {
		t.Fatalf("list: %+v", list)
	}

	// Get full IR.
	resp, _ = http.Get(ts.URL + "/v1/documents/" + sum.ID)
	var doc ir.Document
	json.NewDecoder(resp.Body).Decode(&doc)
	resp.Body.Close()
	if doc.ID != sum.ID || len(doc.Pages) == 0 {
		t.Fatalf("stored doc: %+v", doc)
	}

	// Export from store.
	resp, _ = http.Get(ts.URL + "/v1/documents/" + sum.ID + "/export?format=html")
	out, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(out), "<h1>Quarterly Report</h1>") {
		t.Errorf("stored export:\n%s", out)
	}

	// Chunks from store.
	resp, _ = http.Get(ts.URL + "/v1/documents/" + sum.ID + "/chunks")
	out, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(out), `"chunks"`) {
		t.Errorf("stored chunks:\n%s", out)
	}

	// Delete → 404 on get.
	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/v1/documents/"+sum.ID, nil)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status %d", resp.StatusCode)
	}
	resp, _ = http.Get(ts.URL + "/v1/documents/" + sum.ID)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("get after delete: %d, want 404", resp.StatusCode)
	}
}

func TestHTMLExportEndpoint(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	_, pr := postFile(t, ts.URL, "report.docx", buildDOCX(t))
	irJSON, _ := json.Marshal(pr.Document)
	resp, err := http.Post(ts.URL+"/v1/export?format=html", "application/json", bytes.NewReader(irJSON))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(out), "<table>") {
		t.Errorf("html export missing table:\n%s", out)
	}
}
