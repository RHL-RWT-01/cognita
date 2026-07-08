// Package html implements the HTML exporter: semantic, dependency-free
// markup (h1-h6, p, ul/ol, table, blockquote, pre, figure) suitable for
// embedding. Like every exporter it consumes only the IR. Images with data
// are inlined as data: URIs so the output is self-contained.
package html

import (
	"encoding/base64"
	"fmt"
	"html"
	"io"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// Exporter renders the IR as an HTML fragment.
type Exporter struct{}

// New returns an HTML exporter.
func New() *Exporter { return &Exporter{} }

func (e *Exporter) Name() string        { return "html" }
func (e *Exporter) ContentType() string { return "text/html; charset=utf-8" }

func (e *Exporter) Export(doc *ir.Document, w io.Writer) error {
	var sb strings.Builder
	for _, page := range doc.Pages {
		for _, b := range page.Blocks {
			renderBlock(&sb, page, b)
		}
	}
	_, err := io.WriteString(w, sb.String())
	return err
}

func renderBlock(sb *strings.Builder, page *ir.Page, b *ir.Block) {
	switch b.Type {
	case ir.Header, ir.Footer, ir.PageNumber:
		return
	case ir.Heading:
		level := b.Level
		if level < 1 {
			level = 1
		}
		if level > 6 {
			level = 6
		}
		fmt.Fprintf(sb, "<h%d>%s</h%d>\n", level, inline(b), level)
	case ir.List:
		renderList(sb, page, b)
	case ir.Table:
		renderTable(sb, b)
	case ir.Image:
		renderImage(sb, page, b)
	case ir.Quote:
		fmt.Fprintf(sb, "<blockquote><p>%s</p></blockquote>\n", inline(b))
	case ir.Code:
		fmt.Fprintf(sb, "<pre><code>%s</code></pre>\n", html.EscapeString(b.Text))
	case ir.Caption:
		fmt.Fprintf(sb, "<p class=\"caption\"><em>%s</em></p>\n", inline(b))
	default:
		if t := inline(b); t != "" {
			fmt.Fprintf(sb, "<p>%s</p>\n", t)
		}
	}
	if b.Type != ir.List {
		for _, c := range b.Children {
			renderBlock(sb, page, c)
		}
	}
}

func renderList(sb *strings.Builder, page *ir.Page, b *ir.Block) {
	tag := "ul"
	if ordered, _ := b.Metadata["ordered"].(bool); ordered {
		tag = "ol"
	}
	fmt.Fprintf(sb, "<%s>\n", tag)
	for _, item := range b.Children {
		if item.Type == ir.List {
			renderList(sb, page, item)
			continue
		}
		fmt.Fprintf(sb, "<li>%s", inline(item))
		for _, c := range item.Children {
			if c.Type == ir.List {
				renderList(sb, page, c)
			}
		}
		sb.WriteString("</li>\n")
	}
	fmt.Fprintf(sb, "</%s>\n", tag)
}

func renderTable(sb *strings.Builder, b *ir.Block) {
	td := b.TableData
	if td == nil || len(td.Rows) == 0 {
		return
	}
	sb.WriteString("<table>\n")
	headerRows := td.HeaderRows
	if headerRows == 0 && len(td.Rows) > 1 {
		headerRows = 1
	}
	for ri, row := range td.Rows {
		cellTag := "td"
		if ri < headerRows {
			cellTag = "th"
		}
		sb.WriteString("<tr>")
		for _, cell := range row.Cells {
			attrs := ""
			if cell.ColSpan > 1 {
				attrs += fmt.Sprintf(" colspan=\"%d\"", cell.ColSpan)
			}
			if cell.RowSpan > 1 {
				attrs += fmt.Sprintf(" rowspan=\"%d\"", cell.RowSpan)
			}
			fmt.Fprintf(sb, "<%s%s>", cellTag, attrs)
			for _, cb := range cell.Blocks {
				if t := inline(cb); t != "" {
					sb.WriteString(t)
					sb.WriteString(" ")
				}
			}
			fmt.Fprintf(sb, "</%s>", cellTag)
		}
		sb.WriteString("</tr>\n")
	}
	sb.WriteString("</table>\n")
}

func renderImage(sb *strings.Builder, page *ir.Page, b *ir.Block) {
	img := b.ImageData
	if img == nil {
		return
	}
	alt := html.EscapeString(img.AltText)
	// Payload location depends on pipeline stage: collected documents keep
	// bytes in Page.Images (via the block's ImageRef), raw ones on the block.
	data, mime := img.Data, img.MIME
	if len(data) == 0 && b.ImageRef != "" && page != nil {
		if pi := page.ImageByRef(b.ImageRef); pi != nil {
			data, mime = pi.Data, pi.MIME
		}
	}
	if len(data) > 0 && mime != "" {
		fmt.Fprintf(sb, "<figure><img src=\"data:%s;base64,%s\" alt=\"%s\"></figure>\n",
			mime, base64.StdEncoding.EncodeToString(data), alt)
		return
	}
	fmt.Fprintf(sb, "<figure><img src=\"%s\" alt=\"%s\"></figure>\n", html.EscapeString(img.Name), alt)
}

// inline renders a block's spans with semantic inline tags.
func inline(b *ir.Block) string {
	if len(b.Spans) == 0 {
		return html.EscapeString(strings.ReplaceAll(b.Text, "\n", " "))
	}
	var sb strings.Builder
	for _, sp := range b.Spans {
		text := html.EscapeString(strings.ReplaceAll(sp.Text, "\n", " "))
		if sp.Style != nil {
			if sp.Style.Bold {
				text = "<strong>" + text + "</strong>"
			}
			if sp.Style.Italic {
				text = "<em>" + text + "</em>"
			}
			if sp.Style.Underline {
				text = "<u>" + text + "</u>"
			}
		}
		if sp.Link != "" {
			text = fmt.Sprintf("<a href=\"%s\">%s</a>", html.EscapeString(sp.Link), text)
		}
		sb.WriteString(text)
	}
	return sb.String()
}
