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
		// Clean trims whitespace at a span's start as if it began a line,
		// but between spans that whitespace is a real word separator
		// ("...the " + "bold" + " rest"): carry it over as a single space.
		var sb strings.Builder
		pendingSep := false
		for i := range b.Spans {
			raw := b.Spans[i].Text
			cleaned := Clean(raw)
			if cleaned == "" {
				pendingSep = pendingSep || raw != ""
				b.Spans[i].Text = ""
				continue
			}
			if sb.Len() > 0 && (pendingSep || startsWithSpace(raw)) && !endsWithSpace(sb.String()) {
				cleaned = " " + cleaned
			}
			pendingSep = false
			b.Spans[i].Text = cleaned
			sb.WriteString(cleaned)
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

// startsWithSpace reports whether s begins with horizontal whitespace
// (including the exotic spaces Clean folds).
func startsWithSpace(s string) bool {
	for _, r := range s {
		return r == ' ' || r == '\t' || spaceLike(r)
	}
	return false
}

// endsWithSpace reports whether s ends in whitespace.
func endsWithSpace(s string) bool {
	if s == "" {
		return false
	}
	switch s[len(s)-1] {
	case ' ', '\t', '\n':
		return true
	}
	return false
}
