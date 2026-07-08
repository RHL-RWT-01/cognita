// Package ocr provides optical character recognition as a pluggable
// subsystem. An Engine turns a raster image into positioned words; the
// pipeline stage in stage.go feeds those words into the standard primitive
// to layout flow, so OCR'd documents get the same structure recovery as
// born-digital ones.
//
// Two engines ship today:
//
//   - builtin: a zero-dependency pure-Go engine (binarize to deskew  to
//     segment to template classification). Designed for clean
//     machine-printed text; it is deterministic and always available.
//   - tesseract: an adapter that shells out to a locally installed
//     Tesseract binary for production-quality recognition.
//
// Engine selection is configuration ("auto" prefers tesseract when
// installed and falls back to builtin), so deployments upgrade OCR quality
// by installing a binary - no code changes.
package ocr

import (
	"context"
	"fmt"
	"image"
)

// Word is one recognized token with its pixel-space bounding box
// (top-left origin) and a confidence in [0,1].
type Word struct {
	Text       string
	X, Y, W, H float64
	Confidence float64
}

// Result is the outcome of recognizing one image.
type Result struct {
	Words []Word
	// Width, Height are the dimensions of the analyzed image in pixels.
	Width, Height int
}

// Engine recognizes text in images. Implementations must be safe for
// concurrent use and deterministic for identical input.
type Engine interface {
	Name() string
	Recognize(ctx context.Context, img image.Image) (*Result, error)
}

// Lister is implemented by engines that can report the language codes they
// have trained data for, so the API can offer them to callers.
type Lister interface {
	Languages(ctx context.Context) ([]string, error)
}

// Config selects and configures an engine.
type Config struct {
	// Engine is "auto", "builtin", "tesseract" or "off".
	Engine string
	// TesseractPath overrides binary discovery via $PATH.
	TesseractPath string
	// Languages is the Tesseract language spec, e.g. "eng" or "eng+deu".
	Languages string
}

// Select builds the configured engine. It returns (nil, nil) when OCR is
// disabled.
func Select(cfg Config) (Engine, error) {
	switch cfg.Engine {
	case "off":
		return nil, nil
	case "builtin":
		return NewBuiltin(), nil
	case "tesseract":
		return NewTesseract(cfg.TesseractPath, cfg.Languages)
	case "auto", "":
		if t, err := NewTesseract(cfg.TesseractPath, cfg.Languages); err == nil {
			return t, nil
		}
		return NewBuiltin(), nil
	}
	return nil, fmt.Errorf("ocr: unknown engine %q (want auto, builtin, tesseract or off)", cfg.Engine)
}
