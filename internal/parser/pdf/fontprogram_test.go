package pdf

import (
	"context"
	"os"
	"testing"
)

func systemTTF() string {
	for _, p := range []string{
		"/System/Library/Fonts/Supplemental/Andale Mono.ttf",
		"/System/Library/Fonts/Supplemental/Arial.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// pdfWithEmbeddedFont builds a one-page PDF whose /F1 is a TrueType font with
// the given program embedded as FontFile2, showing "Hello".
func pdfWithEmbeddedFont(ttf []byte) []byte {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	b.addStream("", "BT /F1 24 Tf 72 700 Td (Hello) Tj ET")
	b.add("<< /Type /Font /Subtype /TrueType /BaseFont /ABCDEF+TestFont " +
		"/Encoding /WinAnsiEncoding /FontDescriptor 6 0 R >>")
	b.add("<< /Type /FontDescriptor /FontName /ABCDEF+TestFont /Flags 32 " +
		"/FontBBox [0 0 1000 1000] /FontFile2 7 0 R >>")
	b.addStream("/Length1 "+itoa(len(ttf)), string(ttf))
	return b.bytes()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestEmbeddedFontProgramCaptured(t *testing.T) {
	path := systemTTF()
	if path == "" {
		t.Skip("no system TrueType font available")
	}
	ttf, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("read font: %v", err)
	}

	res, err := New().Parse(context.Background(), pdfWithEmbeddedFont(ttf))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	pd := res.Primitives

	if len(pd.Fonts) != 1 {
		t.Fatalf("expected 1 embedded font, got %d", len(pd.Fonts))
	}
	fp := pd.Fonts[0]
	if fp.Ref != "ABCDEF+TestFont" {
		t.Errorf("font ref = %q, want ABCDEF+TestFont", fp.Ref)
	}
	if fp.Format != "truetype" {
		t.Errorf("font format = %q, want truetype", fp.Format)
	}
	if len(fp.Data) != len(ttf) {
		t.Errorf("captured %d font bytes, want %d", len(fp.Data), len(ttf))
	}

	// The fragment must reference the embedded font so the renderer can use it.
	var found bool
	for _, p := range pd.Pages {
		for _, f := range p.Fragments {
			if f.Text == "Hello" {
				found = true
				if f.FontRef != "ABCDEF+TestFont" {
					t.Errorf("fragment FontRef = %q, want ABCDEF+TestFont", f.FontRef)
				}
			}
		}
	}
	if !found {
		t.Error(`did not find the "Hello" fragment`)
	}
}

func TestNoEmbeddedFontNoPrograms(t *testing.T) {
	// singlePage uses base-14 Helvetica (no embedded program).
	res, err := New().Parse(context.Background(), singlePage("BT /F1 12 Tf 72 720 Td (x) Tj ET"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Primitives.Fonts) != 0 {
		t.Errorf("expected no embedded fonts, got %d", len(res.Primitives.Fonts))
	}
	for _, p := range res.Primitives.Pages {
		for _, f := range p.Fragments {
			if f.FontRef != "" {
				t.Errorf("non-embedded fragment should have empty FontRef, got %q", f.FontRef)
			}
		}
	}
}
