// Package pptx implements Cognita's PPTX (PresentationML) parser.
//
// A PPTX file is an Office Open XML package. This package reads it through
// internal/parser/ooxml and converts each slide into an ir.Page: title
// placeholders become headings, body text becomes paragraphs and bullet
// lists, and embedded tables and pictures become table and image blocks.
// It produces a fully structured document and needs no layout analysis.
package pptx

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/parser/ooxml"
)

// Parser converts PPTX bytes into the IR. It is stateless and safe for
// concurrent use.
type Parser struct{}

// New returns a PPTX parser.
func New() parser.Parser { return &Parser{} }

// Format returns ir.FormatPPTX.
func (*Parser) Format() ir.Format { return ir.FormatPPTX }

// Parse reads a PPTX container and converts every slide into a page.
func (*Parser) Parse(ctx context.Context, data []byte) (*parser.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("pptx: %w", err)
	}
	parts, err := ooxml.Read(data)
	if err != nil {
		return nil, err
	}

	slides, err := slideOrder(parts)
	if err != nil {
		return nil, err
	}

	var pages []*ir.Page
	for i, slidePath := range slides {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("pptx: %w", err)
		}
		part, ok := parts[slidePath]
		if !ok {
			continue
		}
		root, err := ooxml.Parse(part)
		if err != nil {
			return nil, err
		}
		rels, err := ooxml.ParseRels(parts[ooxml.RelsPathFor(slidePath)])
		if err != nil {
			return nil, err
		}
		sc := &slideContext{parts: parts, rels: rels, baseDir: path.Dir(slidePath)}
		pages = append(pages, sc.page(i+1, root))
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("pptx: presentation has no readable slides")
	}

	core := ooxml.ParseCore(parts["docProps/core.xml"])
	doc := &ir.Document{
		SourceFormat: ir.FormatPPTX,
		Metadata:     coreMetadata(core, len(pages)),
		Pages:        pages,
	}
	doc.AssignIDs()
	return &parser.Result{Document: doc}, nil
}

// slideOrder returns slide part paths in presentation order, resolved
// through the presentation relationships.
func slideOrder(parts ooxml.Container) ([]string, error) {
	presXML, ok := parts["ppt/presentation.xml"]
	if !ok {
		return nil, fmt.Errorf("pptx: package has no ppt/presentation.xml")
	}
	root, err := ooxml.Parse(presXML)
	if err != nil {
		return nil, err
	}
	rels, err := ooxml.ParseRels(parts["ppt/_rels/presentation.xml.rels"])
	if err != nil {
		return nil, err
	}
	var out []string
	if lst := root.Child("sldIdLst"); lst != nil {
		for _, id := range lst.Elements("sldId") {
			if rel, ok := rels[id.RelAttr("id")]; ok {
				out = append(out, rel.Resolve("ppt"))
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("pptx: presentation lists no slides")
	}
	return out, nil
}

func coreMetadata(c ooxml.Core, pageCount int) ir.Metadata {
	md := ir.Metadata{
		Title:      c.Title,
		Author:     c.Author,
		Subject:    c.Subject,
		Keywords:   c.Keywords,
		Language:   c.Language,
		CreatedAt:  c.Created,
		ModifiedAt: c.Modified,
		PageCount:  pageCount,
	}
	if len(c.Additional) > 0 {
		md.Custom = map[string]any{}
		for k, v := range c.Additional {
			md.Custom[k] = v
		}
	}
	return md
}

func mimeForExt(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".tiff", ".tif":
		return "image/tiff"
	case ".svg":
		return "image/svg+xml"
	}
	return "application/octet-stream"
}
