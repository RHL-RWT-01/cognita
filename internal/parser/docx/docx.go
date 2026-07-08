// Package docx implements Cognita's DOCX parser.
//
// A DOCX file is a ZIP container of Office Open XML (WordprocessingML)
// parts. This package reads the container with archive/zip and the parts
// with encoding/xml - no third-party dependencies - and converts the
// document directly into the Cognita IR. Because WordprocessingML makes
// document structure explicit (styles, numbering, tables), no layout
// analysis is required: Parse returns a parser.Result with Document set
// and Primitives nil.
//
// Parts consumed:
//
//	word/document.xml            body content (required)
//	word/styles.xml              style definitions, basedOn inheritance
//	word/numbering.xml           list definitions (bullet vs numbered)
//	word/_rels/document.xml.rels hyperlink and image relationship targets
//	docProps/core.xml            Dublin Core metadata
//	docProps/app.xml             application metadata
//	word/media/*                 embedded image bytes
//
// DOCX has no fixed pagination, so the whole body becomes a single
// ir.Page unless explicit page breaks (w:br w:type="page" or the
// paragraph property w:pageBreakBefore) split it. Soft pagination hints
// (w:lastRenderedPageBreak) are ignored.
package docx

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
)

// Parser converts DOCX bytes into the IR. It is stateless and therefore
// safe for concurrent use; identical input yields identical output.
type Parser struct{}

// New returns a DOCX parser. The caller (the document manager) is
// responsible for registering it; this package does not self-register.
func New() parser.Parser { return &Parser{} }

// Format returns ir.FormatDOCX.
func (*Parser) Format() ir.Format { return ir.FormatDOCX }

// Parse reads a DOCX container and converts it into a fully structured
// ir.Document. Malformed input yields an error, never a panic.
func (*Parser) Parse(ctx context.Context, data []byte) (*parser.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("docx: %w", err)
	}
	parts, err := readContainer(data)
	if err != nil {
		return nil, err
	}
	docXML, ok := parts["word/document.xml"]
	if !ok {
		return nil, fmt.Errorf("docx: container has no word/document.xml part")
	}

	styles, err := parseStyles(parts["word/styles.xml"])
	if err != nil {
		return nil, err
	}
	nums, err := parseNumbering(parts["word/numbering.xml"])
	if err != nil {
		return nil, err
	}
	rels, err := parseRelationships(parts["word/_rels/document.xml.rels"])
	if err != nil {
		return nil, err
	}
	meta, err := parseMetadata(parts["docProps/core.xml"], parts["docProps/app.xml"])
	if err != nil {
		return nil, err
	}

	conv := &converter{styles: styles, numbering: nums, rels: rels, parts: parts}
	pages, err := conv.convertBody(ctx, docXML)
	if err != nil {
		return nil, err
	}

	meta.PageCount = len(pages)
	doc := &ir.Document{
		ID:           documentID(data),
		SourceFormat: ir.FormatDOCX,
		Metadata:     meta,
		Pages:        pages,
	}
	doc.AssignIDs()
	return &parser.Result{Document: doc}, nil
}

// readContainer opens the ZIP archive and reads every part into memory,
// keyed by its normalized (no leading slash) archive path.
func readContainer(data []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("docx: open zip container: %w", err)
	}
	parts := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("docx: open part %q: %w", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("docx: read part %q: %w", f.Name, err)
		}
		parts[strings.TrimPrefix(f.Name, "/")] = b
	}
	return parts, nil
}

// documentID derives the deterministic document identifier: the SHA-256
// hex digest of the raw input bytes.
func documentID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
