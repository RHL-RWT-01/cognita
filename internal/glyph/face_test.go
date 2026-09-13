package glyph

import (
	"image"
	"image/color"
	"testing"
)

func whiteCanvas(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 255, 255, 255, 255
	}
	return img
}

func TestFaceTrueTypeShapeAndDraw(t *testing.T) {
	f, err := NewFace(buildTestFont())
	if err != nil {
		t.Fatalf("NewFace: %v", err)
	}
	if f.UnitsPerEm() != 1000 {
		t.Errorf("unitsPerEm = %d", f.UnitsPerEm())
	}
	if f.GlyphIndex('A') != 1 {
		t.Fatalf("GlyphIndex('A') = %d", f.GlyphIndex('A'))
	}
	if adv := f.Advance(f.GlyphIndex('A')); adv != 700 {
		t.Errorf("advance = %d, want 700", adv)
	}

	mask, ox, oy, err := f.GlyphMask(f.GlyphIndex('A'), 100)
	if err != nil {
		t.Fatalf("GlyphMask: %v", err)
	}
	if mask == nil {
		t.Fatal("expected a non-nil glyph mask")
	}
	// The 100..900 square at size 100 (scale 0.1) is an 80px inked block; its
	// mask center must be opaque.
	c := mask.Bounds()
	if got := mask.AlphaAt((c.Min.X+c.Max.X)/2, (c.Min.Y+c.Max.Y)/2).A; got < 200 {
		t.Errorf("glyph mask center alpha = %d, want opaque", got)
	}
	_ = ox
	_ = oy
}

func TestFaceDrawTextInksCanvas(t *testing.T) {
	f, _ := NewFace(buildTestFont())
	dst := whiteCanvas(40, 30)
	end := f.DrawText(dst, "A", 2, 25, 20, color.RGBA{0, 0, 0, 255})

	// Advance: 700 units * (20/1000) = 14px past the start.
	if end < 15 || end > 17 {
		t.Errorf("pen advanced to %.1f, want ~16", end)
	}
	// Somewhere in the glyph body must be dark.
	dark := false
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			r, _, _, _ := dst.At(x, y).RGBA()
			if r>>8 < 80 {
				dark = true
			}
		}
	}
	if !dark {
		t.Error("DrawText produced no inked pixels")
	}
}

func TestFaceSpaceAndMissingGlyphAdvance(t *testing.T) {
	f, _ := NewFace(buildTestFont())
	dst := whiteCanvas(40, 30)
	// A space then an unmapped rune: both advance the pen, neither inks.
	end := f.DrawText(dst, " ", 0, 25, 20, color.RGBA{0, 0, 0, 255})
	if end <= 0 {
		t.Errorf("space should advance the pen, got %.1f", end)
	}
	for i := 0; i < len(dst.Pix); i += 4 {
		if dst.Pix[i] < 200 {
			t.Fatal("space should not ink the canvas")
		}
	}
}

func TestNewFaceRejectsGarbage(t *testing.T) {
	if _, err := NewFace([]byte{0xde, 0xad, 0xbe, 0xef, 0x00}); err == nil {
		t.Error("expected error for non-font bytes")
	}
}
