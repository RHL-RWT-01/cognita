package glyph

import (
	"image/color"
	"image/png"
	"os"
	"testing"
)

// realFontCandidates are common system font paths; the test uses whichever
// exists and skips when none do (so it stays portable across machines/CI).
func firstExisting(paths ...string) string {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func renderSample(t *testing.T, path, out string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("cannot read %s: %v", path, err)
	}
	f, err := NewFace(data)
	if err != nil {
		t.Fatalf("NewFace(%s): %v", path, err)
	}
	// Sanity: common letters must map to glyphs and produce outlines.
	inked := 0
	for _, r := range "Hagpy" {
		gid := f.GlyphIndex(r)
		if gid == 0 {
			t.Errorf("%s: no glyph for %q", path, r)
			continue
		}
		if cs, err := f.outl.GlyphContours(gid); err == nil && len(cs) > 0 {
			inked++
		}
	}
	if inked == 0 {
		t.Fatalf("%s: no glyph produced any outline", path)
	}

	dst := whiteCanvas(360, 80)
	end := f.DrawText(dst, "Hamburgefonts 123", 8, 55, 42, color.RGBA{20, 20, 20, 255})
	if end < 100 {
		t.Errorf("%s: text advanced only to %.1f px (too little)", path, end)
	}
	dark := 0
	for i := 0; i < len(dst.Pix); i += 4 {
		if dst.Pix[i] < 100 {
			dark++
		}
	}
	if dark < 200 {
		t.Errorf("%s: only %d dark px, expected a rendered word", path, dark)
	}
	if out != "" {
		if fo, err := os.Create(out); err == nil {
			_ = png.Encode(fo, dst)
			fo.Close()
			t.Logf("wrote %s (%d dark px, pen end %.1f)", out, dark, end)
		}
	}
}

func TestRealTrueTypeFont(t *testing.T) {
	path := firstExisting(
		"/System/Library/Fonts/Supplemental/Andale Mono.ttf",
		"/System/Library/Fonts/Supplemental/Arial.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
	)
	if path == "" {
		t.Skip("no system TrueType font found")
	}
	renderSample(t, path, os.Getenv("GLYPH_SAMPLE_TT"))
}

func TestRealCFFFont(t *testing.T) {
	path := firstExisting(
		"/System/Library/Fonts/Supplemental/NotoSansCanadianAboriginal-Regular.otf",
		"/System/Library/Fonts/Supplemental/STIXTwoText-Regular.otf",
	)
	if path == "" {
		t.Skip("no system CFF/OTF font found")
	}
	// Note: some of these fonts are non-Latin; we only require they parse and
	// produce outlines for whatever glyphs their cmap covers.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("read: %v", err)
	}
	f, err := NewFace(data)
	if err != nil {
		t.Fatalf("NewFace CFF: %v", err)
	}
	if _, ok := f.outl.(*CFF); !ok {
		t.Fatalf("expected CFF outliner, got %T", f.outl)
	}
	// Render the first 200 glyph ids directly and require some produce ink.
	produced := 0
	for gid := uint16(1); gid < 200; gid++ {
		if cs, err := f.outl.GlyphContours(gid); err == nil && len(cs) > 0 {
			produced++
		}
	}
	if produced < 10 {
		t.Errorf("CFF font produced outlines for only %d of 199 glyphs", produced)
	}
	t.Logf("%s: %d/199 glyphs have outlines", path, produced)
}
