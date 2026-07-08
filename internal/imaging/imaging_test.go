package imaging

import (
	"image"
	"image/color"
	"testing"
)

func TestBinarizeSeparatesInkFromPaper(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 10, 10))
	for i := range g.Pix {
		g.Pix[i] = 240 // paper
	}
	g.Pix[5*g.Stride+5] = 10 // ink
	g.Pix[5*g.Stride+6] = 20

	bm := Binarize(g)
	if !bm.At(5, 5) || !bm.At(6, 5) {
		t.Error("ink pixels not detected")
	}
	if bm.At(0, 0) {
		t.Error("paper detected as ink")
	}
}

func TestBinarizeInvertsLightOnDark(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 10, 10))
	// Dark background, two light pixels.
	for i := range g.Pix {
		g.Pix[i] = 15
	}
	g.Pix[2*g.Stride+2] = 240
	g.Pix[2*g.Stride+3] = 240

	bm := Binarize(g)
	if !bm.At(2, 2) {
		t.Error("light-on-dark text not treated as ink")
	}
	if bm.At(0, 0) {
		t.Error("dark background treated as ink after inversion")
	}
}

func TestComponents(t *testing.T) {
	bm := NewBitmap(20, 10)
	// Two separate blobs and one single-pixel noise dot.
	for x := 2; x < 6; x++ {
		for y := 2; y < 6; y++ {
			bm.Set(x, y, true)
		}
	}
	for x := 10; x < 13; x++ {
		bm.Set(x, 4, true)
	}
	bm.Set(18, 8, true) // noise

	comps := Components(bm, 2)
	if len(comps) != 2 {
		t.Fatalf("want 2 components, got %d: %+v", len(comps), comps)
	}
	if comps[0].Box.W() != 4 || comps[0].Box.H() != 4 {
		t.Errorf("blob 1 box: %+v", comps[0].Box)
	}
}

func TestDeskewRecoversRotation(t *testing.T) {
	// Three horizontal bars, rotated 3°, must deskew back to level.
	bm := NewBitmap(400, 200)
	for _, y := range []int{50, 100, 150} {
		for x := 20; x < 380; x++ {
			bm.Set(x, y, true)
		}
	}
	rotated := Rotate(bm, 3)
	fixed, angle := Deskew(rotated, 5)
	if a := angle; a > -2 || a < -4 {
		t.Errorf("estimated shear %v°, want ≈-3°", a)
	}
	if s := slope(fixed); s > 0.01 || s < -0.01 {
		t.Errorf("residual slope %v after deskew", s)
	}
	if s := slope(rotated); s < 0.04 {
		t.Errorf("sanity: rotation did not introduce slope (%v)", s)
	}
}

// slope measures the mean ink-row drift between the left and right
// quarters of the bitmap.
func slope(bm *Bitmap) float64 {
	firstY, lastY := 0.0, 0.0
	firstN, lastN := 0, 0
	for y := 0; y < bm.H; y++ {
		for x := 0; x < bm.W; x++ {
			if !bm.Pix[y*bm.W+x] {
				continue
			}
			if x < bm.W/4 {
				firstY += float64(y)
				firstN++
			} else if x > 3*bm.W/4 {
				lastY += float64(y)
				lastN++
			}
		}
	}
	if firstN == 0 || lastN == 0 {
		return 0
	}
	return (lastY/float64(lastN) - firstY/float64(firstN)) / (float64(bm.W) / 2)
}

func TestDrawScaledAlphaBlend(t *testing.T) {
	// White canvas; source has an opaque red left half and a fully
	// transparent right half.
	dst := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for i := range dst.Pix {
		dst.Pix[i] = 255
	}
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	src.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 255, A: 0}) // hidden junk

	DrawScaled(dst, image.Rect(0, 0, 4, 2), src)

	if r, g, b, _ := dst.At(0, 0).RGBA(); r>>8 != 255 || g>>8 != 0 || b>>8 != 0 {
		t.Errorf("opaque pixel = %d,%d,%d, want red", r>>8, g>>8, b>>8)
	}
	if r, g, b, _ := dst.At(3, 0).RGBA(); r>>8 != 255 || g>>8 != 255 || b>>8 != 255 {
		t.Errorf("transparent source must leave canvas white, got %d,%d,%d", r>>8, g>>8, b>>8)
	}

	// 50% alpha blends toward the canvas.
	src50 := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	src50.SetNRGBA(0, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 128})
	DrawScaled(dst, image.Rect(0, 1, 1, 2), src50)
	if r, _, _, _ := dst.At(0, 1).RGBA(); r>>8 < 100 || r>>8 > 155 {
		t.Errorf("50%% black over white should be mid-gray, got %d", r>>8)
	}
}

func TestScaleToGridDensity(t *testing.T) {
	bm := NewBitmap(4, 4)
	// Fill the left half.
	for y := 0; y < 4; y++ {
		bm.Set(0, y, true)
		bm.Set(1, y, true)
	}
	grid := ScaleToGrid(bm, 2, 2)
	want := []float64{1, 0, 1, 0}
	for i := range want {
		if grid[i] != want[i] {
			t.Fatalf("grid = %v, want %v", grid, want)
		}
	}
}
