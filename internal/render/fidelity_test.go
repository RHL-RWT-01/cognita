package render

import (
	"image/color"
	"os"
	"testing"

	"github.com/cognita/cognita/internal/ir"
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

func fidelityPage() *ir.Page {
	return &ir.Page{
		Number: 1, Width: 300, Height: 120, Unit: "pt",
		Blocks: []*ir.Block{
			{ID: "p1-b0", Type: ir.Paragraph, Page: 1, Text: "Hamburgefonts",
				BBox: &ir.BBox{X: 20, Y: 40, W: 260, H: 30}},
		},
		TextRuns: []*ir.TextRun{
			{X: 20, Baseline: 70, FontSize: 36, FontRef: "F1", Color: "#101010", Text: "Hamburg"},
		},
	}
}

func darkPixels(img interface{ At(x, y int) color.Color }, w, h int) int {
	n := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, _, _, _ := img.At(x, y).RGBA()
			if r>>8 < 100 {
				n++
			}
		}
	}
	return n
}

func TestParseHexColor(t *testing.T) {
	def := color.RGBA{1, 2, 3, 255}
	if got := parseHexColor("#ff8800", def); got != (color.RGBA{255, 136, 0, 255}) {
		t.Errorf("parseHexColor = %+v", got)
	}
	if got := parseHexColor("", def); got != def {
		t.Errorf("empty should return default, got %+v", got)
	}
	if got := parseHexColor("#zzzzzz", def); got != def {
		t.Errorf("malformed should return default, got %+v", got)
	}
}

func TestFidelityRendersRealGlyphs(t *testing.T) {
	path := systemTTF()
	if path == "" {
		t.Skip("no system TrueType font available")
	}
	ttf, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("read font: %v", err)
	}
	p := fidelityPage()
	opts := Options{Scale: 3, Fonts: []*ir.FontProgram{{Ref: "F1", Format: "truetype", Data: ttf}}}

	res := Page(p, opts)
	if res.Image == nil {
		t.Fatal("expected an in-process rendered image")
	}
	b := res.Image.Bounds()
	dark := darkPixels(res.Image, b.Dx(), b.Dy())
	if dark < 300 {
		t.Errorf("fidelity render produced only %d dark px, expected real glyphs", dark)
	}

	if out := os.Getenv("GLYPH_SAMPLE_PAGE"); out != "" {
		if data, _, err := res.Encode(); err == nil {
			_ = os.WriteFile(out, data, 0o644)
			t.Logf("wrote %s (%d dark px)", out, dark)
		}
	}
}

func TestFidelityFallsBackWithoutFonts(t *testing.T) {
	// No Options.Fonts -> the page still renders (bitmap path), text preserved.
	p := fidelityPage()
	res := Page(p, Options{Scale: 3})
	if res.Image == nil {
		t.Fatal("expected an image")
	}
	b := res.Image.Bounds()
	if darkPixels(res.Image, b.Dx(), b.Dy()) < 100 {
		t.Error("fallback render produced too little ink")
	}
}

func TestFidelityBitmapFallbackForUnresolvedFont(t *testing.T) {
	// A run whose FontRef has no matching program falls back to the bitmap
	// font so text is never dropped.
	p := fidelityPage()
	p.TextRuns[0].FontRef = "MISSING"
	res := Page(p, Options{Scale: 3, Fonts: []*ir.FontProgram{{Ref: "F1", Data: []byte("notafont")}}})
	if res.Image == nil {
		t.Fatal("expected an image")
	}
	b := res.Image.Bounds()
	if darkPixels(res.Image, b.Dx(), b.Dy()) < 100 {
		t.Error("expected bitmap-fallback ink for unresolved font")
	}
}
