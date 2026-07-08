// Package image implements the raster-image parser (PNG, JPEG, GIF): the
// entry point for scanned pages and photos of documents.
//
// The parser itself is deliberately minimal - it emits one page whose sole
// content is the full-page image primitive. Text recovery belongs to the
// OCR pipeline stage (internal/ocr), which treats a scanned PDF page and
// an uploaded image identically; structure recovery then belongs to the
// layout engine. Single responsibility, one flow for every raster source.
package image

import (
	"bytes"
	"context"
	"fmt"
	stdimage "image"
	_ "image/gif"  // register decoder
	_ "image/jpeg" // register decoder
	_ "image/png"  // register decoder

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/primitive"
)

// Parser implements parser.Parser for raster images.
type Parser struct{}

// New returns the image parser.
func New() parser.Parser { return &Parser{} }

// Format returns "image".
func (*Parser) Format() ir.Format { return ir.FormatImage }

// Parse wraps the image in a one-page primitive document. Page dimensions
// are the pixel dimensions (1px treated as 1pt; the layout engine is
// unit-agnostic).
func (*Parser) Parse(ctx context.Context, data []byte) (*parser.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, kind, err := stdimage.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("image: undecodable image: %w", err)
	}
	w, h := float64(cfg.Width), float64(cfg.Height)
	pageImage := primitive.Image{
		Name:        "page-1",
		MIME:        "image/" + kind,
		X:           0,
		Y:           0,
		Width:       w,
		Height:      h,
		PixelWidth:  cfg.Width,
		PixelHeight: cfg.Height,
		Data:        data,
	}
	page := &primitive.Page{
		Number:  1,
		Width:   w,
		Height:  h,
		Images:  []primitive.Image{pageImage},
		Preview: &pageImage,
	}
	return &parser.Result{Primitives: &primitive.Document{
		Metadata: map[string]string{},
		Pages:    []*primitive.Page{page},
	}}, nil
}
