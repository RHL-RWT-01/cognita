package html

import (
	"encoding/base64"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// walker accumulates IR blocks while traversing the DOM.
type walker struct {
	blocks []*ir.Block
}

// style is the inline styling in force while building spans.
type style struct {
	bold, italic, underline bool
}

// containerTags are grouping elements walked through transparently.
var containerTags = map[string]bool{
	"#root": true, "html": true, "body": true, "div": true, "section": true,
	"article": true, "main": true, "header": true, "footer": true,
	"nav": true, "aside": true, "form": true, "fieldset": true,
	"figure": true, "address": true, "dl": true, "dd": true, "dt": true,
	"thead": true, "tbody": true, "tfoot": true, "head": true,
}

// walkBlocks emits block-level blocks for a sequence of sibling nodes,
// flushing runs of inline content into paragraphs.
func (w *walker) walkBlocks(nodes []*node) {
	var pending []ir.Span
	flush := func() {
		if b := blockFromSpans(ir.Paragraph, 0, pending); b != nil {
			w.blocks = append(w.blocks, b)
		}
		pending = nil
	}
	for _, n := range nodes {
		if n.tag == "" {
			pending = appendText(pending, n.text, style{}, "")
			continue
		}
		if isInline(n.tag) {
			pending = collectSpans(pending, n, style{}, "", false)
			continue
		}
		flush()
		w.emitBlock(n)
	}
	flush()
}

// emitBlock converts one block-level element into IR.
func (w *walker) emitBlock(el *node) {
	switch el.tag {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		spans := collectSpans(nil, el, style{}, "", false)
		if b := blockFromSpans(ir.Heading, int(el.tag[1]-'0'), spans); b != nil {
			w.blocks = append(w.blocks, b)
		}
	case "p":
		spans := collectSpans(nil, el, style{}, "", false)
		if b := blockFromSpans(ir.Paragraph, 0, spans); b != nil {
			w.blocks = append(w.blocks, b)
		}
	case "ul", "ol":
		if list := emitList(el); list != nil {
			w.blocks = append(w.blocks, list)
		}
	case "table":
		if tbl := emitTable(el); tbl != nil {
			w.blocks = append(w.blocks, tbl)
		}
	case "blockquote":
		spans := collectSpans(nil, el, style{}, "", false)
		if b := blockFromSpans(ir.Quote, 0, spans); b != nil {
			w.blocks = append(w.blocks, b)
		}
	case "pre":
		text := strings.Trim(textContent(el), "\n")
		if text != "" {
			w.blocks = append(w.blocks, &ir.Block{Type: ir.Code, Text: text})
		}
	case "figcaption":
		spans := collectSpans(nil, el, style{}, "", false)
		if b := blockFromSpans(ir.Caption, 0, spans); b != nil {
			w.blocks = append(w.blocks, b)
		}
	case "img":
		if b := imageBlock(el); b != nil {
			w.blocks = append(w.blocks, b)
		}
	case "hr", "script", "style", "title":
		// no textual content
	default:
		if containerTags[el.tag] {
			w.walkBlocks(el.children)
		} else {
			// Unknown block: treat its content as a paragraph.
			spans := collectSpans(nil, el, style{}, "", false)
			if b := blockFromSpans(ir.Paragraph, 0, spans); b != nil {
				w.blocks = append(w.blocks, b)
			}
		}
	}
}

// emitList converts a ul/ol element into a List block.
func emitList(el *node) *ir.Block {
	list := &ir.Block{Type: ir.List, Metadata: map[string]any{"ordered": el.tag == "ol"}}
	for _, li := range el.children {
		if li.tag != "li" {
			continue
		}
		spans := collectSpans(nil, li, style{}, "", true)
		item := blockFromSpans(ir.ListItem, 0, spans)
		if item == nil {
			item = &ir.Block{Type: ir.ListItem}
		}
		for _, c := range li.children {
			if c.tag == "ul" || c.tag == "ol" {
				if sub := emitList(c); sub != nil {
					item.Children = append(item.Children, sub)
				}
			}
		}
		list.Children = append(list.Children, item)
	}
	if len(list.Children) == 0 {
		return nil
	}
	return list
}

// emitTable converts a table element into a Table block.
func emitTable(el *node) *ir.Block {
	var rows []*node
	var collect func(n *node)
	collect = func(n *node) {
		for _, c := range n.children {
			switch c.tag {
			case "tr":
				rows = append(rows, c)
			case "thead", "tbody", "tfoot":
				collect(c)
			}
		}
	}
	collect(el)
	if len(rows) == 0 {
		return nil
	}

	td := &ir.TableData{}
	headerRows := 0
	headerDone := false
	for _, tr := range rows {
		row := &ir.TableRow{}
		allTH := true
		for _, cell := range tr.children {
			if cell.tag != "td" && cell.tag != "th" {
				continue
			}
			if cell.tag != "th" {
				allTH = false
			}
			text := strings.TrimSpace(textContent(cell))
			tc := &ir.TableCell{Blocks: []*ir.Block{{
				Type: ir.Paragraph, Text: text, Spans: []ir.Span{{Text: text}},
			}}}
			tc.ColSpan = atoiDefault(cell.attr("colspan"), 0)
			tc.RowSpan = atoiDefault(cell.attr("rowspan"), 0)
			row.Cells = append(row.Cells, tc)
		}
		if len(row.Cells) == 0 {
			continue
		}
		if allTH && !headerDone {
			headerRows++
		} else {
			headerDone = true
		}
		td.Rows = append(td.Rows, row)
	}
	if len(td.Rows) == 0 {
		return nil
	}
	td.HeaderRows = headerRows
	return &ir.Block{Type: ir.Table, TableData: td}
}

// imageBlock converts an img element, decoding data: URIs to bytes.
func imageBlock(el *node) *ir.Block {
	src := el.attr("src")
	if src == "" {
		return nil
	}
	img := &ir.ImageData{Name: src, AltText: el.attr("alt")}
	if mime, data, ok := decodeDataURI(src); ok {
		img.Name = ""
		img.MIME = mime
		img.Data = data
	}
	return &ir.Block{Type: ir.Image, ImageData: img}
}

// decodeDataURI parses a data: URI of the form data:<mime>;base64,<data>.
func decodeDataURI(src string) (mime string, data []byte, ok bool) {
	if !strings.HasPrefix(src, "data:") {
		return "", nil, false
	}
	meta, payload, found := strings.Cut(src[len("data:"):], ",")
	if !found || !strings.Contains(meta, "base64") {
		return "", nil, false
	}
	mime, _, _ = strings.Cut(meta, ";")
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if err != nil {
		return "", nil, false
	}
	return mime, decoded, true
}

// --- inline collection ---------------------------------------------------------

var inlineTags = map[string]bool{
	"a": true, "b": true, "strong": true, "i": true, "em": true, "u": true,
	"span": true, "code": true, "small": true, "sub": true, "sup": true,
	"mark": true, "cite": true, "abbr": true, "label": true, "s": true,
	"del": true, "ins": true, "q": true, "time": true, "big": true,
	"tt": true, "kbd": true, "var": true, "samp": true, "font": true,
	"br": true, "wbr": true,
}

func isInline(tag string) bool { return inlineTags[tag] }

// collectSpans appends the inline content of a node subtree to spans,
// applying styling. When skipLists is set, ul/ol subtrees are ignored (used
// to build list-item text without duplicating nested items).
func collectSpans(spans []ir.Span, n *node, st style, link string, skipLists bool) []ir.Span {
	for _, c := range n.children {
		switch {
		case c.tag == "":
			spans = appendText(spans, c.text, st, link)
		case c.tag == "br":
			spans = append(spans, ir.Span{Text: "\n"})
		case skipLists && (c.tag == "ul" || c.tag == "ol"):
			continue
		case c.tag == "b" || c.tag == "strong":
			ns := st
			ns.bold = true
			spans = collectSpans(spans, c, ns, link, skipLists)
		case c.tag == "i" || c.tag == "em" || c.tag == "cite" || c.tag == "var":
			ns := st
			ns.italic = true
			spans = collectSpans(spans, c, ns, link, skipLists)
		case c.tag == "u" || c.tag == "ins":
			ns := st
			ns.underline = true
			spans = collectSpans(spans, c, ns, link, skipLists)
		case c.tag == "a":
			l := c.attr("href")
			if l == "" {
				l = link
			}
			spans = collectSpans(spans, c, st, l, skipLists)
		case c.tag == "img":
			if alt := c.attr("alt"); alt != "" {
				spans = appendText(spans, alt, st, link)
			}
		default:
			spans = collectSpans(spans, c, st, link, skipLists)
		}
	}
	return spans
}

// appendText adds collapsed text as a styled span.
func appendText(spans []ir.Span, text string, st style, link string) []ir.Span {
	text = collapseSpaces(text)
	if text == "" {
		return spans
	}
	sp := ir.Span{Text: text, Link: link}
	if st.bold || st.italic || st.underline {
		sp.Style = &ir.Style{Bold: st.bold, Italic: st.italic, Underline: st.underline}
	}
	return append(spans, sp)
}

// blockFromSpans builds a block from spans, trimming outer whitespace.
// Returns nil when the content is empty.
func blockFromSpans(typ ir.BlockType, level int, spans []ir.Span) *ir.Block {
	spans = trimSpans(spans)
	var sb strings.Builder
	for _, s := range spans {
		sb.WriteString(s.Text)
	}
	text := sb.String()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return &ir.Block{Type: typ, Level: level, Text: text, Spans: spans}
}

// trimSpans removes leading/trailing whitespace across the span sequence.
func trimSpans(spans []ir.Span) []ir.Span {
	for len(spans) > 0 && strings.TrimSpace(spans[0].Text) == "" {
		spans = spans[1:]
	}
	for len(spans) > 0 && strings.TrimSpace(spans[len(spans)-1].Text) == "" {
		spans = spans[:len(spans)-1]
	}
	if len(spans) > 0 {
		spans[0].Text = strings.TrimLeft(spans[0].Text, " ")
		spans[len(spans)-1].Text = strings.TrimRight(spans[len(spans)-1].Text, " ")
	}
	return spans
}

// textContent returns the concatenated text of a subtree. Block boundaries
// insert a space; <br> and <pre> newlines are preserved.
func textContent(n *node) string {
	var sb strings.Builder
	var walk func(n *node, pre bool)
	walk = func(n *node, pre bool) {
		if n.tag == "" {
			if pre {
				sb.WriteString(n.text)
			} else {
				sb.WriteString(collapseSpaces(n.text))
			}
			return
		}
		if n.tag == "br" {
			sb.WriteString("\n")
			return
		}
		isPre := pre || n.tag == "pre"
		for _, c := range n.children {
			walk(c, isPre)
		}
		if blockLevel[n.tag] && !isPre {
			sb.WriteString(" ")
		}
	}
	walk(n, n.tag == "pre")
	return sb.String()
}

// collapseSpaces replaces runs of ASCII whitespace with a single space.
func collapseSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for i := 0; i < len(s); i++ {
		if isSpace(s[i]) {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteByte(s[i])
	}
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return def
		}
		n = n*10 + int(s[i]-'0')
	}
	return n
}
