package textnorm

import (
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// Document normalizes every text field of an IR document in place: block
// text, span text and table cell content. Code blocks keep their layout
// whitespace; all other text is cleaned as prose. Metadata strings are
// normalized too. It preserves the invariant that a block's Text equals the
// concatenation of its span texts.
func Document(doc *ir.Document) {
	if doc == nil {
		return
	}
	doc.Metadata.Title = collapse(Clean(doc.Metadata.Title))
	doc.Metadata.Author = collapse(Clean(doc.Metadata.Author))
	doc.Metadata.Subject = collapse(Clean(doc.Metadata.Subject))
	doc.Metadata.Keywords = collapse(Clean(doc.Metadata.Keywords))
	for _, p := range doc.Pages {
		for _, b := range p.Blocks {
			normalizeBlock(b)
		}
	}
}

func normalizeBlock(b *ir.Block) {
	if b == nil {
		return
	}
	switch {
	case b.Type == ir.Code:
		b.Text = CleanCode(b.Text)
	case len(b.Spans) > 0:
		var sb strings.Builder
		for i := range b.Spans {
			b.Spans[i].Text = Clean(b.Spans[i].Text)
			sb.WriteString(b.Spans[i].Text)
		}
		b.Text = sb.String()
	default:
		b.Text = Clean(b.Text)
	}

	for _, c := range b.Children {
		normalizeBlock(c)
	}
	if b.TableData != nil {
		for _, row := range b.TableData.Rows {
			for _, cell := range row.Cells {
				for _, cb := range cell.Blocks {
					normalizeBlock(cb)
				}
			}
		}
	}
}

// collapse trims and single-spaces a short metadata string.
func collapse(s string) string {
	return strings.TrimSpace(s)
}
