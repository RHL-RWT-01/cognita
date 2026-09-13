package render

import (
	"fmt"
	"image"
	"image/color"

	"github.com/cognita/cognita/internal/font"
	"github.com/cognita/cognita/internal/glyph"
	"github.com/cognita/cognita/internal/ir"
)

// drawFidelity renders a born-digital page at high fidelity: page graphics
// (images, table grids) are drawn from the blocks, then every positioned text
// run is painted with the document's own embedded font via the pure-Go glyph
// engine. Runs whose font cannot be resolved or mapped fall back to the
// bitmap font so text is never lost.
func drawFidelity(p *ir.Page, faces map[string]*glyph.Face, s float64) *image.RGBA {
	img := drawGeometricGraphics(p, s)
	for _, run := range p.TextRuns {
		if run == nil || run.Text == "" {
			continue
		}
		col := parseHexColor(run.Color, colText)
		if face := faces[run.FontRef]; face != nil && faceCanRender(face, run.Text) {
			face.DrawText(img, run.Text, run.X*s, run.Baseline*s, run.FontSize*s, col)
			continue
		}
		// Bitmap fallback, positioned so its em box sits on the run baseline.
		cell := (run.FontSize * s) / font.EmRows
		top := run.Baseline*s - 0.8*run.FontSize*s
		font.DrawString(img, run.Text, run.X*s, top, cell, col, false)
	}
	return img
}

// buildFaces parses each embedded font program into a renderable face, keyed
// by ref. Programs that fail to parse are skipped (their runs fall back).
func buildFaces(progs []*ir.FontProgram) map[string]*glyph.Face {
	if len(progs) == 0 {
		return nil
	}
	m := make(map[string]*glyph.Face, len(progs))
	for _, fp := range progs {
		if fp == nil || len(fp.Data) == 0 || fp.Ref == "" {
			continue
		}
		if f, err := glyph.NewFace(fp.Data); err == nil {
			m[fp.Ref] = f
		}
	}
	return m
}

// faceCanRender reports whether a face maps at least one visible rune of text
// to a real glyph (guards against cmap-less CFF programs shaping to nothing).
func faceCanRender(f *glyph.Face, text string) bool {
	for _, r := range text {
		if r == ' ' {
			continue
		}
		if f.GlyphIndex(r) != 0 {
			return true
		}
	}
	return false
}

// parseHexColor parses "#rrggbb", returning def on any malformed input.
func parseHexColor(hex string, def color.RGBA) color.RGBA {
	if len(hex) != 7 || hex[0] != '#' {
		return def
	}
	var r, g, b int
	if _, err := fmt.Sscanf(hex[1:], "%02x%02x%02x", &r, &g, &b); err != nil {
		return def
	}
	return color.RGBA{uint8(r), uint8(g), uint8(b), 255}
}
