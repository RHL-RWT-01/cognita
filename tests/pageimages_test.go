package tests

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/storage"
)

// TestPageImagesForBornDigital verifies that parsing a DOCX and a PDF both
// return one rendered raster per page.
func TestPageImagesForBornDigital(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	for name, data := range map[string][]byte{
		"report.docx": buildDOCX(t),
		"sample.pdf":  buildPDF(t),
	} {
		resp, pr := postFile(t, ts.URL, name, data)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", name, resp.StatusCode)
		}
		if len(pr.PageImages) != len(pr.Document.Pages) {
			t.Fatalf("%s: %d page images for %d pages", name, len(pr.PageImages), len(pr.Document.Pages))
		}
		pi := pr.PageImages[0]
		if pi.Source != "rendered" || pi.MIME != "image/png" {
			t.Errorf("%s: source=%s mime=%s", name, pi.Source, pi.MIME)
		}
		img, err := png.Decode(bytes.NewReader(pi.Data))
		if err != nil {
			t.Fatalf("%s: page image is not valid PNG: %v", name, err)
		}
		if img.Bounds().Dx() < 100 || img.Bounds().Dy() < 100 {
			t.Errorf("%s: implausible page image size %v", name, img.Bounds())
		}
	}
}

// TestPageImagesForScans verifies that scanned sources return the ORIGINAL
// raster, not a re-rendering.
func TestPageImagesForScans(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	scan := buildScanPNG(t, "Original raster preserved")
	resp, pr := postFile(t, ts.URL, "scan.png", scan)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if len(pr.PageImages) != 1 {
		t.Fatalf("page images: %d", len(pr.PageImages))
	}
	pi := pr.PageImages[0]
	if pi.Source != "original" {
		t.Errorf("source = %s, want original", pi.Source)
	}
	if !bytes.Equal(pi.Data, scan) {
		t.Error("scan bytes were not returned verbatim")
	}

	// Scanned PDF: the page image is the embedded scan (re-encoded as PNG
	// by the PDF image extractor), marked original.
	resp, pr = postFile(t, ts.URL, "scan.pdf", buildScannedPDF(t, "Scanned page raster"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scanned pdf status %d", resp.StatusCode)
	}
	if len(pr.PageImages) != 1 || pr.PageImages[0].Source != "original" {
		t.Fatalf("scanned pdf page images: %+v", summaryOf(pr))
	}
	if _, err := png.Decode(bytes.NewReader(pr.PageImages[0].Data)); err != nil {
		t.Errorf("scanned pdf page image not decodable: %v", err)
	}
}

// TestPageImagesExcludable verifies ?include= opts out of the (potentially
// large) page images.
func TestPageImagesExcludable(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	var body bytes.Buffer
	ct := newMultipart(t, &body, "report.docx", buildDOCX(t))
	resp, err := http.Post(ts.URL+"/v1/parse?include=markdown", ct, &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var pr parseResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		t.Fatal(err)
	}
	if len(pr.PageImages) != 0 {
		t.Errorf("page_images returned despite include=markdown")
	}
	if pr.Markdown == "" {
		t.Error("markdown missing")
	}
}

// TestStoredDocumentPageImage exercises GET /v1/documents/{id}/pages/{n}/image.
func TestStoredDocumentPageImage(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	var body bytes.Buffer
	ct := newMultipart(t, &body, "report.docx", buildDOCX(t))
	resp, err := http.Post(ts.URL+"/v1/documents", ct, &body)
	if err != nil {
		t.Fatal(err)
	}
	var sum storage.Summary
	json.NewDecoder(resp.Body).Decode(&sum)
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/v1/documents/" + sum.ID + "/pages/1/image")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Errorf("content type %s", got)
	}
	data, _ := io.ReadAll(resp.Body)
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatalf("not a PNG: %v", err)
	}

	// Out-of-range page → 404.
	resp, _ = http.Get(ts.URL + "/v1/documents/" + sum.ID + "/pages/99/image")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("page 99 status %d, want 404", resp.StatusCode)
	}
}

// buildIllustratedPDF builds a PDF page with real text (so OCR skips it)
// plus an embedded grayscale image — a figure inside a born-digital page.
func buildIllustratedPDF(t *testing.T) []byte {
	t.Helper()
	img := font.RenderText("FIGURE", 2)
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	for y := 0; y < h; y++ {
		zw.Write(img.Pix[y*img.Stride : y*img.Stride+w])
	}
	zw.Close()

	content := "BT /F1 18 Tf 72 720 Td (Illustrated Report) Tj ET\n" +
		"BT /F1 11 Tf 72 690 Td (Some body text.) Tj ET\n" +
		"BT /F1 11 Tf 72 676 Td (More body text.) Tj ET\n" +
		fmt.Sprintf("q %d 0 0 %d 72 400 cm /Im1 Do Q", w*2, h*2)
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := make([]int, 7)
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "+
		"/Resources << /Font << /F1 5 0 R >> /XObject << /Im1 6 0 R >> >> /Contents 4 0 R >>")
	writeObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	offsets[6] = buf.Len()
	fmt.Fprintf(&buf, "6 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d "+
		"/ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
		w, h, comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 7\n0000000000 65535 f \n")
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPerPageImagesArray verifies embedded images are collected into
// pages[].images with metadata, while the reading-order block keeps a
// reference and no duplicate payload.
func TestPerPageImagesArray(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, pr := postFile(t, ts.URL, "illustrated.pdf", buildIllustratedPDF(t))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	page := pr.Document.Pages[0]
	if len(page.Images) != 1 {
		t.Fatalf("want 1 page image entry, got %d", len(page.Images))
	}
	im := page.Images[0]
	if im.ID != "p1-img0" || im.MIME != "image/png" || len(im.Data) == 0 {
		t.Errorf("entry: id=%s mime=%s data=%d bytes", im.ID, im.MIME, len(im.Data))
	}
	if im.BBox == nil || im.BBox.W <= 0 {
		t.Errorf("placement missing: %+v", im.BBox)
	}

	// The reading-order block references the entry and holds no payload.
	var imgBlock *ir.Block
	for _, b := range page.Blocks {
		if b.Type == ir.Image {
			imgBlock = b
		}
	}
	if imgBlock == nil {
		t.Fatal("image block missing from reading order")
	}
	if imgBlock.ImageRef != im.ID || im.BlockID != imgBlock.ID {
		t.Errorf("cross-reference: block ref=%q entry block=%q", imgBlock.ImageRef, im.BlockID)
	}
	if imgBlock.ImageData != nil && len(imgBlock.ImageData.Data) != 0 {
		t.Error("payload duplicated on the block")
	}

	// HTML export must still inline the image via the reference.
	irJSON, _ := json.Marshal(pr.Document)
	resp2, err := http.Post(ts.URL+"/v1/export?format=html", "application/json", bytes.NewReader(irJSON))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	htmlOut, _ := io.ReadAll(resp2.Body)
	if !strings.Contains(string(htmlOut), "data:image/png;base64,") {
		t.Error("html export lost the image payload")
	}
}

// TestImageDataOmit verifies ?image_data=omit strips binary payloads from
// the returned IR while page_images and metadata stay intact.
func TestImageDataOmit(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	post := func(query string) parseResponse {
		var body bytes.Buffer
		ct := newMultipart(t, &body, "scan.pdf", buildScannedPDF(t, "Strip test page"))
		resp, err := http.Post(ts.URL+"/v1/parse"+query, ct, &body)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var pr parseResponse
		if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
			t.Fatal(err)
		}
		return pr
	}

	full := post("")
	if full.Document.Pages[0].Preview == nil || len(full.Document.Pages[0].Preview.Data) == 0 {
		t.Fatal("default response should embed the scan preview bytes")
	}

	slim := post("?image_data=omit")
	pv := slim.Document.Pages[0].Preview
	if pv == nil {
		t.Fatal("preview metadata missing entirely")
	}
	if len(pv.Data) != 0 {
		t.Errorf("preview bytes not stripped (%d bytes)", len(pv.Data))
	}
	if pv.MIME == "" || pv.Width == 0 {
		t.Errorf("preview metadata lost: %+v", pv)
	}
	// page_images are independent of the IR stripping.
	if len(slim.PageImages) != 1 || len(slim.PageImages[0].Data) == 0 {
		t.Error("page_images should still carry the actual image")
	}
	if !strings.Contains(slim.Text, "Strip test page") {
		t.Error("text lost")
	}
}

func summaryOf(pr parseResponse) []string {
	var out []string
	for _, pi := range pr.PageImages {
		out = append(out, pi.Source+"/"+pi.MIME)
	}
	return out
}
