package tests

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image/png"
	"net/http"
	"testing"
)

func zdeflate(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	zw.Close()
	return buf.Bytes()
}

// buildMaskedPDF reproduces the real-world cutout pattern: an RGB image
// whose masked-out half contains junk pixels that only an /SMask hides.
func buildMaskedPDF(t *testing.T) []byte {
	t.Helper()
	const w, h = 8, 4
	var pix []byte
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				pix = append(pix, 200, 30, 30) // real content
			} else {
				pix = append(pix, 30, 200, 30) // junk the mask hides
			}
		}
	}
	base := zdeflate(t, pix)
	var mask []byte
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				mask = append(mask, 255)
			} else {
				mask = append(mask, 0)
			}
		}
	}
	maskZ := zdeflate(t, mask)

	content := "BT /F1 12 Tf 72 720 Td (Doc with masked image) Tj ET\n" +
		"BT /F1 11 Tf 72 700 Td (line two) Tj ET\n" +
		"BT /F1 11 Tf 72 686 Td (line three) Tj ET\n" +
		"q 100 0 0 50 72 400 cm /Im1 Do Q"
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	off := make([]int, 8)
	obj := func(n int, body string) {
		off[n] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", n, body)
	}
	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "+
		"/Resources << /Font << /F1 5 0 R >> /XObject << /Im1 6 0 R >> >> /Contents 4 0 R >>")
	obj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	obj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	off[6] = buf.Len()
	fmt.Fprintf(&buf, "6 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d "+
		"/ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /SMask 7 0 R /Length %d >>\nstream\n",
		w, h, len(base))
	buf.Write(base)
	buf.WriteString("\nendstream\nendobj\n")
	off[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d "+
		"/ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
		w, h, len(maskZ))
	buf.Write(maskZ)
	buf.WriteString("\nendstream\nendobj\n")
	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f \n")
	for i := 1; i <= 7; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestMaskedImageEndToEnd is the regression for extracted cutout images
// showing the junk their soft mask was hiding: through the full HTTP
// pipeline, the masked half must come out transparent.
func TestMaskedImageEndToEnd(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, pr := postFile(t, ts.URL, "masked.pdf", buildMaskedPDF(t))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	imgs := pr.Document.Pages[0].Images
	if len(imgs) != 1 {
		t.Fatalf("page images: %d, want 1", len(imgs))
	}
	if imgs[0].MIME != "image/png" {
		t.Fatalf("mime %s — masked images must compose to PNG with alpha", imgs[0].MIME)
	}
	m, err := png.Decode(bytes.NewReader(imgs[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := m.At(1, 1).RGBA(); a != 0xFFFF {
		t.Errorf("visible half alpha = %d, want opaque", a>>8)
	}
	if _, _, _, a := m.At(6, 1).RGBA(); a != 0 {
		t.Errorf("junk visible: masked half alpha = %d, want 0", a>>8)
	}
}
