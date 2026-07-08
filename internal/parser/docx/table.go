package docx

import (
	"context"
	"strconv"

	"github.com/cognita/cognita/internal/ir"
)

// convertTable converts a w:tbl into a Table block.
//
// Horizontal merges (w:gridSpan) map to TableCell.ColSpan. Vertical
// merges use w:vMerge: a cell with w:vMerge w:val="restart" opens a merge
// and a cell with w:vMerge (no val, or val="continue") in a later row
// continues it. Continued cells are folded into the opening cell - the
// opening cell's RowSpan grows and the continued cell is omitted from its
// row. Cell content is parsed recursively, so cells may contain
// paragraphs, lists and nested tables.
func (c *converter) convertTable(ctx context.Context, tbl *xmlNode) *ir.Block {
	td := &ir.TableData{Rows: []*ir.TableRow{}}
	// vOpen tracks, per starting grid column, the cell an open vertical
	// merge should extend.
	vOpen := map[int]*ir.TableCell{}
	var merged []*ir.TableCell
	headerRun := true

	for _, tr := range tbl.childrenNamed("tr") {
		row := &ir.TableRow{Cells: []*ir.TableCell{}}
		col := 0
		isHeader := false
		if trPr := tr.child("trPr"); trPr != nil {
			if th := trPr.child("tblHeader"); th != nil && onOff(th.attr("val")) {
				isHeader = true
			}
		}
		// Columns whose merge continues in this row; other open merges end.
		continued := map[int]bool{}

		for _, tc := range tr.childrenNamed("tc") {
			span := 1
			vMerge := "" // "", "restart" or "continue"
			if tcPr := tc.child("tcPr"); tcPr != nil {
				if gs := tcPr.child("gridSpan"); gs != nil {
					if v, err := strconv.Atoi(gs.attr("val")); err == nil && v > 1 {
						span = v
					}
				}
				if vm := tcPr.child("vMerge"); vm != nil {
					if v := vm.attr("val"); v == "restart" {
						vMerge = "restart"
					} else {
						vMerge = "continue"
					}
				}
			}

			if vMerge == "continue" {
				if open := vOpen[col]; open != nil {
					open.RowSpan++
					continued[col] = true
					col += span
					continue
				}
				// A continuation with nothing to continue is malformed;
				// treat it as an ordinary cell.
			}

			cell := &ir.TableCell{Blocks: c.convertCellBlocks(ctx, tc)}
			if span > 1 {
				cell.ColSpan = span
			}
			if vMerge == "restart" {
				cell.RowSpan = 1 // grows as continuations arrive
				vOpen[col] = cell
				merged = append(merged, cell)
				continued[col] = true
			}
			row.Cells = append(row.Cells, cell)
			col += span
		}

		// Close merges not continued in this row.
		for start := range vOpen {
			if !continued[start] {
				delete(vOpen, start)
			}
		}

		td.Rows = append(td.Rows, row)
		if isHeader && headerRun {
			td.HeaderRows++
		} else {
			headerRun = false
		}
	}

	// A restart that was never continued is not a merge.
	for _, cell := range merged {
		if cell.RowSpan == 1 {
			cell.RowSpan = 0
		}
	}
	return &ir.Block{Type: ir.Table, TableData: td}
}

// convertCellBlocks parses the block-level content of a w:tc. Page breaks
// inside cells do not split pages.
func (c *converter) convertCellBlocks(ctx context.Context, tc *xmlNode) []*ir.Block {
	b := newBuilder(false)
	// Context cancellation surfaces via the body-level walk; content
	// conversion itself cannot fail once the XML tree is parsed.
	_ = c.convertBlockChildren(ctx, tc, b)
	return b.finish()[0].Blocks
}
