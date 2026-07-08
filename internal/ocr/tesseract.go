package ocr

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cognita/cognita/internal/imaging"
)

// OCR preprocessing constants. Tesseract's LSTM recognizer is trained on
// ~300-DPI text; scans and photocopies are frequently 150-200 DPI, at which
// accuracy drops sharply. We upscale so the longest side reaches ocrTargetPx
// (roughly 300 DPI for an A4 page) and always tell Tesseract the resolution,
// since a PNG without a DPI tag makes it fall back to 70 DPI.
const (
	ocrTargetPx = 3300
	ocrDPI      = 300
	ocrMaxScale = 3.0
)

// Tesseract adapts a locally installed Tesseract binary to the Engine
// interface. It shells out per image and parses Tesseract's TSV output, so
// there is no CGo and no Go dependency - installing the binary is the only
// requirement.
type Tesseract struct {
	path  string
	langs string
}

// NewTesseract locates the binary (explicit path or $PATH discovery) and
// returns an engine, or an error when Tesseract is not available.
func NewTesseract(path, langs string) (*Tesseract, error) {
	if path == "" {
		path = "tesseract"
	}
	resolved, err := exec.LookPath(path)
	if err != nil {
		return nil, fmt.Errorf("ocr: tesseract not found (%w); install it or use the builtin engine", err)
	}
	if langs == "" {
		langs = "eng"
	}
	return &Tesseract{path: resolved, langs: langs}, nil
}

func (t *Tesseract) Name() string { return "tesseract" }

// Languages lists the language codes Tesseract has trained data for, minus
// the "osd" orientation model. It shells out to `tesseract --list-langs`.
func (t *Tesseract) Languages(ctx context.Context) ([]string, error) {
	out, err := exec.CommandContext(ctx, t.path, "--list-langs").Output()
	if err != nil {
		return nil, fmt.Errorf("ocr: list languages: %w", err)
	}
	var langs []string
	for _, line := range strings.Split(string(out), "\n") {
		l := strings.TrimSpace(line)
		// Skip the header line and the orientation-only model.
		if l == "" || l == "osd" || strings.HasPrefix(l, "List of") || strings.Contains(l, "/") {
			continue
		}
		langs = append(langs, l)
	}
	return langs, nil
}

// Recognize writes the image to a temporary PNG, invokes Tesseract in TSV
// mode and converts its word rows into Words.
func (t *Tesseract) Recognize(ctx context.Context, img image.Image) (*Result, error) {
	dir, err := os.MkdirTemp("", "cognita-ocr-*")
	if err != nil {
		return nil, fmt.Errorf("ocr: temp dir: %w", err)
	}
	defer os.RemoveAll(dir)

	// Upscale low-resolution scans and anti-alias the hard bilevel edges that
	// come out of CCITT/threshold sources; both markedly help recognition.
	img = preprocessForOCR(img)

	inPath := filepath.Join(dir, "page.png")
	f, err := os.Create(inPath)
	if err != nil {
		return nil, fmt.Errorf("ocr: temp file: %w", err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return nil, fmt.Errorf("ocr: encode: %w", err)
	}
	f.Close()

	// A per-request override (the document's language, chosen by the caller)
	// wins over the engine's configured default.
	langs := t.langs
	if l, ok := languagesFrom(ctx); ok {
		langs = l
	}

	// --dpi avoids Tesseract's 70-DPI fallback; preserve_interword_spaces keeps
	// scripts without word spaces (e.g. Thai) from being reflowed into noise.
	cmd := exec.CommandContext(ctx, t.path, inPath, "stdout",
		"-l", langs,
		"--psm", "3",
		"--dpi", strconv.Itoa(ocrDPI),
		"-c", "preserve_interword_spaces=1",
		"tsv")
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ocr: tesseract failed: %v: %s", err, strings.TrimSpace(stderr.String()))
	}

	// Word boxes are in the (possibly upscaled) image's pixel space; report the
	// same dimensions so callers map coordinates back consistently.
	b := img.Bounds()
	res := &Result{Width: b.Dx(), Height: b.Dy()}
	res.Words = parseTSV(out.String())
	return res, nil
}

// preprocessForOCR upscales an image so its longest side is at least
// ocrTargetPx (capped at ocrMaxScale×), using bilinear interpolation to
// soften bilevel edges. Images already at high resolution are returned as-is.
func preprocessForOCR(src image.Image) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	longest := w
	if h > longest {
		longest = h
	}
	factor := float64(ocrTargetPx) / float64(longest)
	if factor <= 1.05 {
		return src // already sharp enough
	}
	if factor > ocrMaxScale {
		factor = ocrMaxScale
	}
	return upscaleBilinearGray(src, factor)
}

// upscaleBilinearGray resamples src to grayscale at the given scale factor.
func upscaleBilinearGray(src image.Image, factor float64) *image.Gray {
	g := imaging.Gray(src)
	w, h := g.Bounds().Dx(), g.Bounds().Dy()
	nw, nh := int(float64(w)*factor), int(float64(h)*factor)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewGray(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		fy := (float64(y)+0.5)/factor - 0.5
		y0 := int(math.Floor(fy))
		ty := fy - float64(y0)
		y0c, y1c := clampInt(y0, 0, h-1), clampInt(y0+1, 0, h-1)
		for x := 0; x < nw; x++ {
			fx := (float64(x)+0.5)/factor - 0.5
			x0 := int(math.Floor(fx))
			tx := fx - float64(x0)
			x0c, x1c := clampInt(x0, 0, w-1), clampInt(x0+1, 0, w-1)
			p00 := float64(g.Pix[y0c*g.Stride+x0c])
			p10 := float64(g.Pix[y0c*g.Stride+x1c])
			p01 := float64(g.Pix[y1c*g.Stride+x0c])
			p11 := float64(g.Pix[y1c*g.Stride+x1c])
			top := p00 + (p10-p00)*tx
			bot := p01 + (p11-p01)*tx
			dst.Pix[y*dst.Stride+x] = uint8(top + (bot-top)*ty + 0.5)
		}
	}
	return dst
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// parseTSV converts Tesseract TSV output into words. Columns:
// level page block par line word left top width height conf text.
// Word rows have level 5; conf is 0-100, -1 for non-word rows.
func parseTSV(tsv string) []Word {
	var words []Word
	for i, line := range strings.Split(tsv, "\n") {
		if i == 0 { // header
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 12 {
			continue
		}
		if cols[0] != "5" {
			continue
		}
		text := strings.TrimSpace(cols[11])
		if text == "" {
			continue
		}
		left, err1 := strconv.Atoi(cols[6])
		top, err2 := strconv.Atoi(cols[7])
		width, err3 := strconv.Atoi(cols[8])
		height, err4 := strconv.Atoi(cols[9])
		conf, err5 := strconv.ParseFloat(cols[10], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil {
			continue
		}
		if conf < 0 {
			conf = 0
		}
		words = append(words, Word{
			Text: text,
			X:    float64(left), Y: float64(top),
			W: float64(width), H: float64(height),
			Confidence: conf / 100,
		})
	}
	return words
}
