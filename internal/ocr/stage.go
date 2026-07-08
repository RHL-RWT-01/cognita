package ocr

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"sort"
	"unicode"

	"github.com/cognita/cognita/internal/imaging"
	"github.com/cognita/cognita/internal/primitive"
)

// Stage plugs OCR into the parse pipeline as a primitive transformer: any
// page that has (almost) no native text but carries raster images - a
// scanned PDF page, an uploaded photo - gets its images recognized and the
// resulting words added as ordinary text fragments. Downstream, the layout
// engine treats them exactly like born-digital text.
type Stage struct {
	engine Engine
	// minNativeFragments: pages with at least this many native text
	// fragments are considered born-digital and skipped.
	minNativeFragments int
	// minCoverage: an image must cover at least this fraction of the page
	// area to be OCR'd (avoids running OCR on logos and figures).
	minCoverage float64
}

// NewStage wraps an engine as a pipeline stage.
func NewStage(e Engine) *Stage {
	// Coverage at 0.35: real letter scans are often placed with generous
	// margins (a 48%-of-page scan is still the page's content), while
	// logos and figures stay well below a third of the page.
	return &Stage{engine: e, minNativeFragments: 3, minCoverage: 0.35}
}

func (s *Stage) Name() string { return "ocr" }

// Process OCRs qualifying pages in place. Failures on individual images
// degrade to skipping that image: a bad scan must not fail the document.
func (s *Stage) Process(ctx context.Context, pd *primitive.Document) error {
	if s.engine == nil {
		return nil
	}
	ocred := false
	for _, page := range pd.Pages {
		// A page qualifies for OCR when it has (almost) no native text, or
		// when the text it has is gibberish: scans often carry a broken
		// invisible text layer from an earlier OCR tool, and a synthetic
		// font with a fake cmap decodes to noise.
		garbled := textLooksGarbled(page.Fragments)
		if len(page.Fragments) >= s.minNativeFragments && !garbled {
			continue
		}
		replaced := false
		remaining := page.Images[:0]
		for _, img := range page.Images {
			if len(img.Data) == 0 || !s.covers(page, img) {
				remaining = append(remaining, img)
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			words, err := s.recognizeImage(ctx, img)
			if err != nil || len(words) == 0 {
				remaining = append(remaining, img)
				continue
			}
			// The scan has been converted to text: consume it as a content
			// image so it does not linger as an image block, but keep it as
			// the page's preview raster.
			if garbled && !replaced {
				page.Fragments = nil // discard the broken text layer
				replaced = true
			}
			page.Fragments = append(page.Fragments, words...)
			if page.Preview == nil {
				scan := img
				page.Preview = &scan
			}
			ocred = true
		}
		page.Images = remaining

		// Striped scans: fax and scanner pipelines emit the page as a
		// stack of full-width strips, none of which clears the coverage
		// gate alone. Stitch them and recognize the composite.
		if len(page.Fragments) < s.minNativeFragments || garbled {
			if words, strip := s.recognizeStrips(ctx, page); len(words) > 0 {
				if garbled {
					page.Fragments = nil
				}
				page.Fragments = append(page.Fragments, words...)
				if page.Preview == nil {
					page.Preview = strip
				}
				page.Images = nil // the strips ARE the page
				ocred = true
			}
		}
	}
	if ocred {
		if pd.Metadata == nil {
			pd.Metadata = map[string]string{}
		}
		pd.Metadata["ocr_engine"] = s.engine.Name()
	}
	return nil
}

// textLooksGarbled reports whether a page's native text reads as decoding
// noise rather than language: control characters present, or letters and
// digits nearly absent from a non-trivial amount of text.
func textLooksGarbled(frags []primitive.Fragment) bool {
	total, sane, control := 0, 0, 0
	for _, f := range frags {
		for _, r := range f.Text {
			if r == ' ' || r == '\n' || r == '\t' {
				continue
			}
			total++
			switch {
			case r < 0x20 || (r >= 0x7F && r < 0xA0):
				control++
			case unicode.IsLetter(r) || unicode.IsDigit(r):
				sane++
			}
		}
	}
	if total < 40 {
		return false // too little text to judge
	}
	return control > total/20 || sane < total*2/5
}

// covers reports whether the image occupies enough of the page to be the
// page content rather than a figure.
func (s *Stage) covers(page *primitive.Page, img primitive.Image) bool {
	if page.Width <= 0 || page.Height <= 0 {
		return true // page without dimensions: image parser page
	}
	frac := (img.Width * img.Height) / (page.Width * page.Height)
	return frac >= s.minCoverage
}

// recognizeStrips detects a vertically tiled scan (several full-width
// strips that together cover most of the page), stitches the strips into
// one raster and OCRs it. Returns the recognized words and the composite
// as a preview image.
func (s *Stage) recognizeStrips(ctx context.Context, page *primitive.Page) ([]primitive.Fragment, *primitive.Image) {
	if page.Width <= 0 || page.Height <= 0 || len(page.Images) < 3 {
		return nil, nil
	}
	strips := make([]primitive.Image, 0, len(page.Images))
	var area float64
	for _, img := range page.Images {
		if len(img.Data) == 0 || img.Width < 0.8*page.Width || img.Height <= 0 {
			continue
		}
		strips = append(strips, img)
		area += img.Width * img.Height
	}
	if len(strips) < 3 || area < 0.6*page.Width*page.Height {
		return nil, nil
	}
	sort.SliceStable(strips, func(i, j int) bool { return strips[i].Y < strips[j].Y })

	// Decode and stack at native resolution.
	var decoded []image.Image
	canvasW, canvasH := 0, 0
	for _, st := range strips {
		im, err := imaging.Decode(st.Data)
		if err != nil {
			return nil, nil
		}
		decoded = append(decoded, im)
		b := im.Bounds()
		if b.Dx() > canvasW {
			canvasW = b.Dx()
		}
		canvasH += b.Dy()
	}
	if canvasW == 0 || canvasH == 0 || canvasW*canvasH > 80_000_000 {
		return nil, nil
	}
	canvas := image.NewRGBA(image.Rect(0, 0, canvasW, canvasH))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	y := 0
	for _, im := range decoded {
		b := im.Bounds()
		draw.Draw(canvas, image.Rect(0, y, b.Dx(), y+b.Dy()), im, b.Min, draw.Src)
		y += b.Dy()
	}

	if err := ctx.Err(); err != nil {
		return nil, nil
	}
	res, err := s.engine.Recognize(ctx, canvas)
	if err != nil || res.Width == 0 || res.Height == 0 {
		return nil, nil
	}
	// Placement: union of the strips on the page.
	minX, minY := strips[0].X, strips[0].Y
	maxX, maxY := strips[0].X+strips[0].Width, strips[0].Y+strips[0].Height
	for _, st := range strips[1:] {
		minX = math.Min(minX, st.X)
		minY = math.Min(minY, st.Y)
		maxX = math.Max(maxX, st.X+st.Width)
		maxY = math.Max(maxY, st.Y+st.Height)
	}
	sx := (maxX - minX) / float64(res.Width)
	sy := (maxY - minY) / float64(res.Height)
	if sx == 0 || sy == 0 {
		return nil, nil
	}
	frags := make([]primitive.Fragment, 0, len(res.Words))
	for _, w := range res.Words {
		if w.Text == "" {
			continue
		}
		frags = append(frags, primitive.Fragment{
			Text:     w.Text,
			X:        minX + w.X*sx,
			Y:        minY + w.Y*sy,
			Width:    w.W * sx,
			Height:   w.H * sy,
			Baseline: minY + (w.Y+w.H)*sy,
			FontName: "OCR",
			FontSize: w.H * sy,
		})
	}
	var buf bytes.Buffer
	preview := &primitive.Image{Name: "stitched-scan", MIME: "image/png", X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY, PixelWidth: canvasW, PixelHeight: canvasH}
	if err := png.Encode(&buf, canvas); err == nil {
		preview.Data = buf.Bytes()
	}
	return frags, preview
}

// recognizeImage OCRs one placed image and maps word boxes from image
// pixel space into the page's point space using the image's placement.
func (s *Stage) recognizeImage(ctx context.Context, img primitive.Image) ([]primitive.Fragment, error) {
	decoded, err := imaging.Decode(img.Data)
	if err != nil {
		return nil, fmt.Errorf("ocr: image %s: %w", img.Name, err)
	}
	res, err := s.engine.Recognize(ctx, decoded)
	if err != nil {
		return nil, err
	}
	if res.Width == 0 || res.Height == 0 {
		return nil, nil
	}
	// Pixel to point scale from the image's on-page display size.
	sx := img.Width / float64(res.Width)
	sy := img.Height / float64(res.Height)
	if sx == 0 || sy == 0 {
		sx, sy = 1, 1
	}
	frags := make([]primitive.Fragment, 0, len(res.Words))
	for _, w := range res.Words {
		if w.Text == "" {
			continue
		}
		frags = append(frags, primitive.Fragment{
			Text:     w.Text,
			X:        img.X + w.X*sx,
			Y:        img.Y + w.Y*sy,
			Width:    w.W * sx,
			Height:   w.H * sy,
			Baseline: img.Y + (w.Y+w.H)*sy,
			FontName: "OCR",
			FontSize: w.H * sy,
		})
	}
	return frags, nil
}
