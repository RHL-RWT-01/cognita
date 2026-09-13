// Package csv exports a document's tables as CSV. Every Table block in reading
// order is written out; multiple tables are separated by a blank line. It
// consumes only the IR and is deterministic.
package csv

import (
	"encoding/csv"
	"io"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// Exporter renders document tables to CSV.
type Exporter struct{}

// New returns a CSV exporter.
func New() *Exporter { return &Exporter{} }

func (e *Exporter) Name() string        { return "csv" }
func (e *Exporter) ContentType() string { return "text/csv; charset=utf-8" }

// Export writes every table in the document as CSV, in reading order.
func (e *Exporter) Export(doc *ir.Document, w io.Writer) error {
	cw := csv.NewWriter(w)
	first := true
	for _, p := range doc.Pages {
		for _, b := range p.Blocks {
			forEachTable(b, func(t *ir.Block) {
				if !first {
					_ = cw.Write(nil) // blank line between tables
				}
				first = false
				writeTable(cw, t.TableData)
			})
		}
	}
	cw.Flush()
	return cw.Error()
}

func writeTable(cw *csv.Writer, t *ir.TableData) {
	if t == nil {
		return
	}
	for _, row := range t.Rows {
		rec := make([]string, len(row.Cells))
		for i, c := range row.Cells {
			rec[i] = strings.ReplaceAll(c.CellText(), "\n", " ")
		}
		_ = cw.Write(rec)
	}
}

// forEachTable visits every Table block reachable from b (including tables
// nested inside list items or table cells), in reading order.
func forEachTable(b *ir.Block, fn func(*ir.Block)) {
	if b.Type == ir.Table {
		fn(b)
	}
	for _, c := range b.Children {
		forEachTable(c, fn)
	}
	if b.TableData != nil {
		for _, row := range b.TableData.Rows {
			for _, cell := range row.Cells {
				for _, cb := range cell.Blocks {
					if cb.Type == ir.Table {
						forEachTable(cb, fn)
					}
				}
			}
		}
	}
}
