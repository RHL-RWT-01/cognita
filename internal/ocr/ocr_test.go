package ocr

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/imaging"
	"github.com/cognita/cognita/internal/primitive"
)

func recognizeText(t *testing.T, text string, scale int) *Result {
	t.Helper()
	img := font.RenderText(text, scale)
	res, err := NewBuiltin().Recognize(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func resultText(res *Result) string {
	var parts []string
	for _, w := range res.Words {
		parts = append(parts, w.Text)
	}
	return strings.Join(parts, " ")
}

func TestBuiltinRecognizesOwnFont(t *testing.T) {
	for _, tc := range []string{
		"HELLO WORLD",
		"The quick brown fox",
		"Totals: 12,345.67 (approx)",
		"MIXED case Words 42",
	} {
		res := recognizeText(t, tc, 3)
		if got := resultText(res); got != tc {
			t.Errorf("scale 3: got %q, want %q", got, tc)
		}
	}
}

func TestBuiltinAcrossScales(t *testing.T) {
	const text = "Scanned Document 2024"
	for _, scale := range []int{2, 4, 6} {
		res := recognizeText(t, text, scale)
		if got := resultText(res); got != text {
			t.Errorf("scale %d: got %q, want %q", scale, got, text)
		}
	}
}

func TestBuiltinMultiline(t *testing.T) {
	res := recognizeText(t, "First line\nSecond line", 3)
	if got := resultText(res); got != "First line Second line" {
		t.Fatalf("got %q", got)
	}
	// Words on the second line must sit below the first.
	firstY := res.Words[0].Y
	lastY := res.Words[len(res.Words)-1].Y
	if lastY <= firstY {
		t.Errorf("line ordering: first at y=%v, last at y=%v", firstY, lastY)
	}
}

func TestBuiltinWordBoxesAndConfidence(t *testing.T) {
	res := recognizeText(t, "AB CD", 4)
	if len(res.Words) != 2 {
		t.Fatalf("want 2 words, got %+v", res.Words)
	}
	a, b := res.Words[0], res.Words[1]
	if a.X >= b.X {
		t.Errorf("word order: %v then %v", a.X, b.X)
	}
	if b.X <= a.X+a.W {
		t.Errorf("boxes overlap: a ends %v, b starts %v", a.X+a.W, b.X)
	}
	for _, w := range res.Words {
		if w.Confidence <= 0.5 || w.Confidence > 1 {
			t.Errorf("confidence out of range: %+v", w)
		}
		if w.W <= 0 || w.H <= 0 {
			t.Errorf("degenerate box: %+v", w)
		}
	}
}

func TestBuiltinSkewedInput(t *testing.T) {
	// Render, then rotate the bitmap by 2° and expect deskew to recover it.
	img := font.RenderText("ROTATED TEXT HERE", 4)
	bm := imaging.Binarize(imaging.Gray(img))
	rot := imaging.Rotate(bm, 2)
	// Convert back to an image for the engine.
	g := bitmapToGray(rot)
	res, err := NewBuiltin().Recognize(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	got := resultText(res)
	if got != "ROTATED TEXT HERE" {
		t.Errorf("after 2° skew: got %q", got)
	}
}

func TestBuiltinEmptyImage(t *testing.T) {
	res, err := NewBuiltin().Recognize(context.Background(), font.RenderText(" ", 2))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Words) != 0 {
		t.Errorf("blank image produced words: %+v", res.Words)
	}
}

func TestBuiltinDeterminism(t *testing.T) {
	a := recognizeText(t, "Deterministic output required", 3)
	b := recognizeText(t, "Deterministic output required", 3)
	if resultText(a) != resultText(b) {
		t.Error("non-deterministic recognition")
	}
}

func TestSelectEngines(t *testing.T) {
	if e, err := Select(Config{Engine: "builtin"}); err != nil || e.Name() != "builtin" {
		t.Errorf("builtin: %v, %v", e, err)
	}
	if e, err := Select(Config{Engine: "off"}); err != nil || e != nil {
		t.Errorf("off: %v, %v", e, err)
	}
	if _, err := Select(Config{Engine: "bogus"}); err == nil {
		t.Error("bogus engine must error")
	}
	// auto falls back to builtin when tesseract is missing.
	if e, err := Select(Config{Engine: "auto", TesseractPath: "/definitely/not/here"}); err != nil || e.Name() != "builtin" {
		t.Errorf("auto fallback: %v, %v", e, err)
	}
}

func TestParseTSV(t *testing.T) {
	tsv := "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
		"1\t1\t0\t0\t0\t0\t0\t0\t640\t480\t-1\t\n" +
		"5\t1\t1\t1\t1\t1\t10\t20\t80\t30\t96.5\tHello\n" +
		"5\t1\t1\t1\t1\t2\t100\t20\t90\t30\t88.0\tworld\n" +
		"5\t1\t1\t1\t1\t3\t200\t20\t10\t30\t95.0\t \n"
	words := parseTSV(tsv)
	if len(words) != 2 {
		t.Fatalf("want 2 words, got %+v", words)
	}
	if words[0].Text != "Hello" || words[0].X != 10 || words[0].Confidence != 0.965 {
		t.Errorf("word 0: %+v", words[0])
	}
	if words[1].Text != "world" {
		t.Errorf("word 1: %+v", words[1])
	}
}

func TestStageOCRsImageOnlyPage(t *testing.T) {
	// Encode a rendered page as PNG and wrap it as a scanned-page primitive.
	img := font.RenderText("Scanned page content", 3)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	w := float64(img.Bounds().Dx())
	h := float64(img.Bounds().Dy())
	pd := &primitive.Document{Pages: []*primitive.Page{{
		Number: 1, Width: w, Height: h,
		Images: []primitive.Image{{
			Name: "scan", MIME: "image/png",
			X: 0, Y: 0, Width: w, Height: h,
			PixelWidth: img.Bounds().Dx(), PixelHeight: img.Bounds().Dy(),
			Data: buf.Bytes(),
		}},
	}}}

	stage := NewStage(NewBuiltin())
	if err := stage.Process(context.Background(), pd); err != nil {
		t.Fatal(err)
	}
	page := pd.Pages[0]
	if len(page.Fragments) != 3 {
		t.Fatalf("want 3 word fragments, got %+v", page.Fragments)
	}
	var texts []string
	for _, f := range page.Fragments {
		texts = append(texts, f.Text)
	}
	if strings.Join(texts, " ") != "Scanned page content" {
		t.Errorf("fragments: %v", texts)
	}
	if pd.Metadata["ocr_engine"] != "builtin" {
		t.Errorf("ocr_engine metadata missing: %v", pd.Metadata)
	}
}

func TestStageSkipsBornDigitalPages(t *testing.T) {
	frags := []primitive.Fragment{
		{Text: "native", X: 1}, {Text: "text", X: 2}, {Text: "here", X: 3},
	}
	pd := &primitive.Document{Pages: []*primitive.Page{{
		Number: 1, Width: 612, Height: 792,
		Fragments: append([]primitive.Fragment{}, frags...),
		Images: []primitive.Image{{
			Name: "photo", Data: []byte("not even an image"),
			X: 0, Y: 0, Width: 612, Height: 792,
		}},
	}}}
	stage := NewStage(NewBuiltin())
	if err := stage.Process(context.Background(), pd); err != nil {
		t.Fatal(err)
	}
	if len(pd.Pages[0].Fragments) != len(frags) {
		t.Errorf("born-digital page was modified: %+v", pd.Pages[0].Fragments)
	}
}

func TestStageSkipsSmallImages(t *testing.T) {
	img := font.RenderText("logo", 2)
	var buf bytes.Buffer
	png.Encode(&buf, img)
	pd := &primitive.Document{Pages: []*primitive.Page{{
		Number: 1, Width: 612, Height: 792,
		Images: []primitive.Image{{ // covers ~1% of the page
			Name: "logo", Data: buf.Bytes(),
			X: 10, Y: 10, Width: 60, Height: 20,
			PixelWidth: img.Bounds().Dx(), PixelHeight: img.Bounds().Dy(),
		}},
	}}}
	stage := NewStage(NewBuiltin())
	if err := stage.Process(context.Background(), pd); err != nil {
		t.Fatal(err)
	}
	if len(pd.Pages[0].Fragments) != 0 {
		t.Errorf("small figure was OCR'd: %+v", pd.Pages[0].Fragments)
	}
}

// bitmapToGray renders a bitmap back into a grayscale image (ink = black).
func bitmapToGray(bm *imaging.Bitmap) *image.Gray {
	g := image.NewGray(image.Rect(0, 0, bm.W, bm.H))
	for i := range g.Pix {
		g.Pix[i] = 255
	}
	for y := 0; y < bm.H; y++ {
		for x := 0; x < bm.W; x++ {
			if bm.Pix[y*bm.W+x] {
				g.Pix[y*g.Stride+x] = 0
			}
		}
	}
	return g
}
