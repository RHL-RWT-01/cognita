// Package markdown implements the Markdown exporter.
//
// It consumes only the IR: headings become #-prefixed lines, lists become
// bullet/numbered items with nesting, tables become GitHub-flavored pipe
// tables, and span styling maps to **bold**, *italic* and [links](...).
// Page furniture (headers, footers, page numbers) renders as plain lines:
// it is part of the page's visible text and consumers that want body-only
// output can filter by block type in the IR.
package markdown

import (
	"fmt"
	"io"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// Exporter renders the IR as Markdown.
type Exporter struct{}

// New returns a Markdown exporter.
func New() *Exporter { return &Exporter{} }

func (e *Exporter) Name() string        { return "markdown" }
func (e *Exporter) ContentType() string { return "text/markdown; charset=utf-8" }

func (e *Exporter) Export(doc *ir.Document, w io.Writer) error {
	r := &renderer{}
	for _, page := range doc.Pages {
		for _, b := range page.Blocks {
			r.block(b, 0)
		}
	}
	_, err := io.WriteString(w, r.String())
	return err
}

type renderer struct {
	sb strings.Builder
}

func (r *renderer) String() string {
	out := strings.TrimRight(r.sb.String(), "\n")
	if out == "" {
		return ""
	}
	return out + "\n"
}

// block renders one block followed by a blank separator line.
func (r *renderer) block(b *ir.Block, depth int) {
	switch b.Type {
	case ir.Header, ir.Footer, ir.PageNumber:
		// Page furniture is part of the page's visible text: render it as
		// a plain styled line so no content is lost.
		if t := inline(b); t != "" {
			r.line(t)
		}
		return
	case ir.Heading:
		level := b.Level
		if level < 1 {
			level = 1
		}
		if level > 6 {
			level = 6
		}
		r.line(strings.Repeat("#", level) + " " + inline(b))
	case ir.List:
		r.list(b, depth)
	case ir.ListItem:
		// A bare list item outside a list: render as bullet.
		r.line("- " + inline(b))
	case ir.Table:
		r.table(b)
	case ir.Image:
		if md := imageMarkdown(b); md != "" {
			r.line(md)
		}
	case ir.Quote:
		for _, ln := range strings.Split(inline(b), "\n") {
			r.sb.WriteString("> " + ln + "\n")
		}
		r.sb.WriteString("\n")
		return
	case ir.Code:
		r.sb.WriteString("```\n" + strings.TrimRight(b.Text, "\n") + "\n```\n\n")
		return
	case ir.Caption:
		r.line("*" + inline(b) + "*")
	default: // Paragraph and anything unknown
		if t := inline(b); t != "" {
			r.line(t)
		}
	}
	for _, c := range b.Children {
		if b.Type != ir.List { // list children already rendered
			r.block(c, depth)
		}
	}
}

func (r *renderer) line(s string) {
	r.sb.WriteString(s + "\n\n")
}

// list renders a List block; nested lists are indented by 4 spaces per level.
func (r *renderer) list(b *ir.Block, depth int) {
	ordered, _ := b.Metadata["ordered"].(bool)
	indent := strings.Repeat("    ", depth)
	n := 0
	for _, item := range b.Children {
		if item.Type == ir.List { // nested list without intermediate item
			r.list(item, depth+1)
			continue
		}
		n++
		marker := "-"
		if ordered {
			marker = fmt.Sprintf("%d.", n)
		}
		r.sb.WriteString(indent + marker + " " + inline(item) + "\n")
		for _, c := range item.Children {
			if c.Type == ir.List {
				r.list(c, depth+1)
			}
		}
	}
	if depth == 0 {
		r.sb.WriteString("\n")
	}
}

// table renders a GFM pipe table. Cell text is flattened to a single line.
func (r *renderer) table(b *ir.Block) {
	td := b.TableData
	if td == nil || len(td.Rows) == 0 {
		return
	}
	cols := 0
	for _, row := range td.Rows {
		if len(row.Cells) > cols {
			cols = len(row.Cells)
		}
	}
	if cols == 0 {
		return
	}
	writeRow := func(row *ir.TableRow) {
		r.sb.WriteString("|")
		for i := 0; i < cols; i++ {
			text := ""
			if i < len(row.Cells) {
				text = cellInline(row.Cells[i])
			}
			r.sb.WriteString(" " + text + " |")
		}
		r.sb.WriteString("\n")
	}
	writeRow(td.Rows[0])
	r.sb.WriteString("|" + strings.Repeat(" --- |", cols) + "\n")
	for _, row := range td.Rows[1:] {
		writeRow(row)
	}
	r.sb.WriteString("\n")
}

func cellInline(c *ir.TableCell) string {
	parts := make([]string, 0, len(c.Blocks))
	for _, b := range c.Blocks {
		if t := inline(b); t != "" {
			parts = append(parts, t)
		}
	}
	return escapeCell(strings.Join(parts, " "))
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", "\\|")
}

// mdEscape lists the inline-significant Markdown characters escaped in body
// text so literal content is not misread as formatting.
var mdEscape = strings.NewReplacer(
	`\`, `\\`,
	"`", "\\`",
	"*", `\*`,
	"_", `\_`,
	"[", `\[`,
	"]", `\]`,
)

// escapeMD escapes Markdown-significant characters in literal text.
func escapeMD(s string) string {
	if s == "" {
		return s
	}
	return mdEscape.Replace(s)
}

// linkDest renders a link destination, wrapping it in angle brackets when
// it contains spaces or parentheses that would otherwise break the link.
func linkDest(s string) string {
	if strings.ContainsAny(s, " ()") {
		return "<" + strings.ReplaceAll(s, ">", "%3E") + ">"
	}
	return s
}

func imageMarkdown(b *ir.Block) string {
	// Images without an author-provided description contribute no text
	// content; internal resource names ("im1") would only pollute the
	// output, so such images are omitted from markdown entirely.
	if b.ImageData == nil || b.ImageData.AltText == "" {
		return ""
	}
	alt := strings.ReplaceAll(escapeMD(b.ImageData.AltText), "\n", " ")
	return fmt.Sprintf("![%s](%s)", alt, linkDest(b.ImageData.Name))
}

// inline renders a block's spans with Markdown inline styling, falling back
// to the plain text when there are no spans.
func inline(b *ir.Block) string {
	if len(b.Spans) == 0 {
		return strings.ReplaceAll(escapeMD(b.Text), "\n", " ")
	}
	var sb strings.Builder
	for _, sp := range b.Spans {
		sb.WriteString(spanMarkdown(sp))
	}
	return strings.ReplaceAll(sb.String(), "\n", " ")
}

func spanMarkdown(sp ir.Span) string {
	text := sp.Text
	if strings.TrimSpace(text) == "" {
		return text
	}
	// Styling markers must hug the text, so keep surrounding space outside.
	lead := text[:len(text)-len(strings.TrimLeft(text, " \t"))]
	trail := text[len(strings.TrimRight(text, " \t")):]
	core := escapeMD(strings.TrimRight(strings.TrimLeft(text, " \t"), " \t"))
	if sp.Style != nil {
		// Super/subscript wrap innermost so emphasis markers stay outside
		// the HTML tags; underline/strikethrough/highlight wrap outermost.
		if sp.Style.Superscript {
			core = "<sup>" + core + "</sup>"
		} else if sp.Style.Subscript {
			core = "<sub>" + core + "</sub>"
		}
		if sp.Style.Bold && sp.Style.Italic {
			core = "***" + core + "***"
		} else if sp.Style.Bold {
			core = "**" + core + "**"
		} else if sp.Style.Italic {
			core = "*" + core + "*"
		}
		if sp.Style.Underline {
			core = "<u>" + core + "</u>"
		}
		if sp.Style.Strikethrough {
			core = "~~" + core + "~~"
		}
		if sp.Style.Highlight {
			core = "<mark>" + core + "</mark>"
		}
	}
	if sp.Link != "" {
		core = "[" + core + "](" + linkDest(sp.Link) + ")"
	}
	return lead + core + trail
}
