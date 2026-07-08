// Package text implements the plain-text exporter. It flattens the IR into
// readable text: blocks separated by blank lines, list items prefixed with
// simple markers, table rows as tab-separated lines. Page furniture
// (headers, footers, page numbers) is omitted.
package text

import (
	"fmt"
	"io"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// Exporter renders the IR as plain text.
type Exporter struct{}

// New returns a plain-text exporter.
func New() *Exporter { return &Exporter{} }

func (e *Exporter) Name() string        { return "text" }
func (e *Exporter) ContentType() string { return "text/plain; charset=utf-8" }

func (e *Exporter) Export(doc *ir.Document, w io.Writer) error {
	var sb strings.Builder
	for _, page := range doc.Pages {
		for _, b := range page.Blocks {
			writeBlock(&sb, b, 0)
		}
	}
	out := strings.TrimRight(sb.String(), "\n")
	if out != "" {
		out += "\n"
	}
	_, err := io.WriteString(w, out)
	return err
}

func writeBlock(sb *strings.Builder, b *ir.Block, depth int) {
	switch b.Type {
	case ir.Header, ir.Footer, ir.PageNumber:
		return
	case ir.List:
		writeList(sb, b, depth)
		if depth == 0 {
			sb.WriteString("\n")
		}
		return
	case ir.Table:
		writeTable(sb, b)
		return
	case ir.Image:
		name := "image"
		if b.ImageData != nil && b.ImageData.Name != "" {
			name = b.ImageData.Name
		}
		sb.WriteString("[" + name + "]\n\n")
		return
	default:
		if t := strings.TrimSpace(b.Text); t != "" {
			sb.WriteString(t + "\n\n")
		}
	}
	for _, c := range b.Children {
		writeBlock(sb, c, depth)
	}
}

func writeList(sb *strings.Builder, b *ir.Block, depth int) {
	ordered, _ := b.Metadata["ordered"].(bool)
	indent := strings.Repeat("  ", depth)
	n := 0
	for _, item := range b.Children {
		if item.Type == ir.List {
			writeList(sb, item, depth+1)
			continue
		}
		n++
		marker := "-"
		if ordered {
			marker = fmt.Sprintf("%d.", n)
		}
		sb.WriteString(indent + marker + " " + strings.ReplaceAll(item.Text, "\n", " ") + "\n")
		for _, c := range item.Children {
			if c.Type == ir.List {
				writeList(sb, c, depth+1)
			}
		}
	}
}

func writeTable(sb *strings.Builder, b *ir.Block) {
	if b.TableData == nil {
		return
	}
	for _, row := range b.TableData.Rows {
		cells := make([]string, len(row.Cells))
		for i, c := range row.Cells {
			cells[i] = strings.ReplaceAll(c.CellText(), "\n", " ")
		}
		sb.WriteString(strings.Join(cells, "\t") + "\n")
	}
	sb.WriteString("\n")
}
