// Package xlsx implements Cognita's XLSX (SpreadsheetML) parser.
//
// An XLSX file is an Office Open XML package. This package reads it through
// internal/parser/ooxml and converts each worksheet into an ir.Page whose
// content is a single Table block, resolving shared strings, inline
// strings, booleans and serial-date values. It has no dependencies beyond
// the standard library and produces a fully structured document, so no
// layout analysis is required.
package xlsx

import (
	"context"
	"fmt"
	"sort"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/parser/ooxml"
)

// maxCells caps the number of table cells emitted per workbook to keep
// memory bounded on pathologically sparse or huge sheets.
const maxCells = 500_000

// maxCols caps the column span of any sheet.
const maxCols = 1024

// Parser converts XLSX bytes into the IR. It is stateless and safe for
// concurrent use.
type Parser struct{}

// New returns an XLSX parser.
func New() parser.Parser { return &Parser{} }

// Format returns ir.FormatXLSX.
func (*Parser) Format() ir.Format { return ir.FormatXLSX }

// Parse reads an XLSX container and converts every worksheet into a page.
func (*Parser) Parse(ctx context.Context, data []byte) (*parser.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("xlsx: %w", err)
	}
	parts, err := ooxml.Read(data)
	if err != nil {
		return nil, err
	}

	shared, err := parseSharedStrings(parts["xl/sharedStrings.xml"])
	if err != nil {
		return nil, err
	}
	styles, err := parseStyles(parts["xl/styles.xml"])
	if err != nil {
		return nil, err
	}
	sheets, err := workbookSheets(parts)
	if err != nil {
		return nil, err
	}

	wb := &workbook{shared: shared, styles: styles, budget: maxCells}
	var pages []*ir.Page
	for i, sh := range sheets {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("xlsx: %w", err)
		}
		part, ok := parts[sh.path]
		if !ok {
			continue
		}
		page, err := wb.sheetPage(i+1, sh.name, part)
		if err != nil {
			return nil, err
		}
		pages = append(pages, page)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("xlsx: workbook has no readable worksheets")
	}

	core := ooxml.ParseCore(parts["docProps/core.xml"])
	doc := &ir.Document{
		SourceFormat: ir.FormatXLSX,
		Metadata:     coreMetadata(core, len(pages)),
		Pages:        pages,
	}
	doc.AssignIDs()
	return &parser.Result{Document: doc}, nil
}

// sheetRef identifies a worksheet part and its display name in tab order.
type sheetRef struct {
	name string
	path string
}

// workbookSheets returns the worksheets in tab order, resolving each
// sheet's r:id through the workbook relationships.
func workbookSheets(parts ooxml.Container) ([]sheetRef, error) {
	wbXML, ok := parts["xl/workbook.xml"]
	if !ok {
		return nil, fmt.Errorf("xlsx: package has no xl/workbook.xml")
	}
	root, err := ooxml.Parse(wbXML)
	if err != nil {
		return nil, err
	}
	rels, err := ooxml.ParseRels(parts["xl/_rels/workbook.xml.rels"])
	if err != nil {
		return nil, err
	}
	var out []sheetRef
	if sheets := root.Child("sheets"); sheets != nil {
		for _, s := range sheets.Elements("sheet") {
			rid := s.RelAttr("id")
			rel, ok := rels[rid]
			if !ok {
				continue
			}
			out = append(out, sheetRef{
				name: s.Attr("name"),
				path: rel.Resolve("xl"),
			})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("xlsx: workbook lists no worksheets")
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

// sortedKeys returns the sorted integer keys of a map, used to iterate
// sparse rows and columns in order.
func sortedKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}
