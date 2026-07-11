package vlm

import (
	"regexp"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// BlocksFromMarkdown converts one page's Markdown transcription into IR
// blocks. It understands the constructs the transcription prompt asks the
// model to emit: ATX headings, paragraphs, nested bullet/numbered lists,
// GFM pipe tables, fenced code, blockquotes, images and inline styling
// (bold, italic, strikethrough, code, links, <u>/<sup>/<sub>/<mark>).
func BlocksFromMarkdown(md string) []*ir.Block {
	p := &mdParser{lines: strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")}
	return p.blocks()
}

type mdParser struct {
	lines []string
	i     int
}

var (
	reHeading  = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	reListItem = regexp.MustCompile(`^(\s*)([-*+]|\d{1,3}[.)])\s+(.*)$`)
	reTableRow = regexp.MustCompile(`^\s*\|.*\|\s*$`)
	reTableSep = regexp.MustCompile(`^\s*\|(\s*:?-+:?\s*\|)+\s*$`)
	reHRule    = regexp.MustCompile(`^\s*(?:-{3,}|\*{3,}|_{3,})\s*$`)
	reImage    = regexp.MustCompile(`^!\[([^\]]*)\]\(([^)]*)\)$`)
	reFence    = regexp.MustCompile("^\\s*```")
)

func (p *mdParser) blocks() []*ir.Block {
	var out []*ir.Block
	for p.i < len(p.lines) {
		line := p.lines[p.i]
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			p.i++
		case reFence.MatchString(line):
			out = append(out, p.codeBlock())
		case reHeading.MatchString(trimmed):
			m := reHeading.FindStringSubmatch(trimmed)
			out = append(out, spanBlock(ir.Heading, len(m[1]), m[2]))
			p.i++
		case strings.HasPrefix(trimmed, ">"):
			out = append(out, p.quoteBlock())
		case reTableRow.MatchString(line):
			if b := p.tableBlock(); b != nil {
				out = append(out, b)
			}
		case reListItem.MatchString(line):
			out = append(out, p.listBlock())
		case reHRule.MatchString(trimmed):
			p.i++ // horizontal rules carry no content
		case reImage.MatchString(trimmed):
			m := reImage.FindStringSubmatch(trimmed)
			out = append(out, &ir.Block{
				Type:      ir.Image,
				ImageData: &ir.ImageData{AltText: m[1], Name: m[2]},
			})
			p.i++
		default:
			out = append(out, p.paragraph())
		}
	}
	return out
}

// paragraph consumes consecutive plain lines into one Paragraph block.
func (p *mdParser) paragraph() *ir.Block {
	var parts []string
	for p.i < len(p.lines) {
		line := p.lines[p.i]
		t := strings.TrimSpace(line)
		if t == "" || reFence.MatchString(line) || reHeading.MatchString(t) ||
			strings.HasPrefix(t, ">") || reTableRow.MatchString(line) ||
			reListItem.MatchString(line) || reHRule.MatchString(t) || reImage.MatchString(t) {
			break
		}
		parts = append(parts, t)
		p.i++
	}
	return spanBlock(ir.Paragraph, 0, strings.Join(parts, " "))
}

func (p *mdParser) codeBlock() *ir.Block {
	fence := strings.TrimSpace(p.lines[p.i])
	lang := strings.TrimPrefix(fence, "```")
	p.i++
	var code []string
	for p.i < len(p.lines) && !reFence.MatchString(p.lines[p.i]) {
		code = append(code, p.lines[p.i])
		p.i++
	}
	if p.i < len(p.lines) {
		p.i++ // closing fence
	}
	b := &ir.Block{Type: ir.Code, Text: strings.Join(code, "\n")}
	if lang = strings.TrimSpace(lang); lang != "" {
		b.Metadata = map[string]any{"language": lang}
	}
	return b
}

func (p *mdParser) quoteBlock() *ir.Block {
	var parts []string
	for p.i < len(p.lines) {
		t := strings.TrimSpace(p.lines[p.i])
		if !strings.HasPrefix(t, ">") {
			break
		}
		parts = append(parts, strings.TrimPrefix(strings.TrimPrefix(t, ">"), " "))
		p.i++
	}
	return spanBlock(ir.Quote, 0, strings.Join(parts, " "))
}

// tableBlock parses a GFM pipe table. The separator row marks one header
// row; a table without a separator is data-only.
func (p *mdParser) tableBlock() *ir.Block {
	var rows []string
	for p.i < len(p.lines) && reTableRow.MatchString(p.lines[p.i]) {
		rows = append(rows, p.lines[p.i])
		p.i++
	}
	td := &ir.TableData{}
	for idx, row := range rows {
		if reTableSep.MatchString(row) {
			if idx == 1 {
				td.HeaderRows = 1
			}
			continue
		}
		tr := &ir.TableRow{}
		for _, cell := range splitTableRow(row) {
			cb := spanBlock(ir.Paragraph, 0, cell)
			tr.Cells = append(tr.Cells, &ir.TableCell{Blocks: []*ir.Block{cb}})
		}
		td.Rows = append(td.Rows, tr)
	}
	if len(td.Rows) == 0 {
		return nil
	}
	return &ir.Block{Type: ir.Table, TableData: td}
}

// splitTableRow splits "| a | b |" into cell strings, honoring \| escapes.
func splitTableRow(row string) []string {
	row = strings.TrimSpace(row)
	row = strings.TrimPrefix(row, "|")
	row = strings.TrimSuffix(row, "|")
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(row); i++ {
		switch {
		case row[i] == '\\' && i+1 < len(row) && row[i+1] == '|':
			cur.WriteString(`\|`)
			i++
		case row[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(row[i])
		}
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

// listBlock parses one contiguous list (until a blank line or non-list
// line), building nested List/ListItem blocks from indentation.
func (p *mdParser) listBlock() *ir.Block {
	type frame struct {
		list   *ir.Block
		indent int
	}
	first := reListItem.FindStringSubmatch(p.lines[p.i])
	root := newList(first[2])
	stack := []frame{{list: root, indent: indentWidth(first[1])}}

	for p.i < len(p.lines) {
		m := reListItem.FindStringSubmatch(p.lines[p.i])
		if m == nil {
			break
		}
		ind := indentWidth(m[1])
		top := &stack[len(stack)-1]
		switch {
		case ind > top.indent && len(top.list.Children) > 0:
			// Deeper: open a nested list under the last item.
			parent := top.list.Children[len(top.list.Children)-1]
			nested := newList(m[2])
			nested.Level = len(stack)
			parent.Children = append(parent.Children, nested)
			stack = append(stack, frame{list: nested, indent: ind})
		case ind < top.indent:
			for len(stack) > 1 && ind < stack[len(stack)-1].indent {
				stack = stack[:len(stack)-1]
			}
		}
		cur := stack[len(stack)-1].list
		item := spanBlock(ir.ListItem, 0, m[3])
		item.Level = len(stack) - 1
		cur.Children = append(cur.Children, item)
		p.i++
	}
	return root
}

func newList(marker string) *ir.Block {
	b := &ir.Block{Type: ir.List}
	if marker != "-" && marker != "*" && marker != "+" {
		b.Metadata = map[string]any{"ordered": true}
	}
	return b
}

func indentWidth(s string) int {
	w := 0
	for _, r := range s {
		if r == '\t' {
			w += 4
		} else {
			w++
		}
	}
	return w
}

// spanBlock builds a block whose content is inline Markdown.
func spanBlock(t ir.BlockType, level int, md string) *ir.Block {
	spans := parseInline(md)
	b := &ir.Block{Type: t, Level: level, Spans: spans}
	var sb strings.Builder
	for _, sp := range spans {
		sb.WriteString(sp.Text)
	}
	b.Text = sb.String()
	if len(spans) == 1 && spans[0].Style == nil && spans[0].Link == "" {
		b.Spans = nil // plain text needs no span structure
	}
	return b
}

// inlineState is the styling context while walking inline Markdown.
type inlineState struct {
	style ir.Style
	link  string
}

func (st inlineState) span(text string) ir.Span {
	sp := ir.Span{Text: text, Link: st.link}
	if st.style != (ir.Style{}) {
		s := st.style
		sp.Style = &s
	}
	return sp
}

// parseInline converts inline Markdown into styled spans.
func parseInline(md string) []ir.Span {
	var spans []ir.Span
	walkInline(md, inlineState{}, &spans)
	return coalesce(spans)
}

var reLink = regexp.MustCompile(`^\[((?:[^\[\]\\]|\\.)*)\]\(([^)]*)\)`)
var reInlineImage = regexp.MustCompile(`^!\[([^\]]*)\]\(([^)]*)\)`)
var reHTMLTag = regexp.MustCompile(`^</?(u|sup|sub|mark|br)\s*/?>`)

func walkInline(s string, st inlineState, out *[]ir.Span) {
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			*out = append(*out, st.span(text.String()))
			text.Reset()
		}
	}
	for i := 0; i < len(s); {
		// Backslash escapes.
		if s[i] == '\\' && i+1 < len(s) {
			text.WriteByte(s[i+1])
			i += 2
			continue
		}
		// Inline code: content kept verbatim, backticks dropped.
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				flush()
				st2 := st
				st2.style.FontName = "monospace"
				*out = append(*out, st2.span(s[i+1:i+1+end]))
				i += end + 2
				continue
			}
		}
		// Emphasis and strikethrough.
		if marker, styled := matchEmphasis(s[i:]); marker != "" {
			flush()
			inner, rest := untilMarker(s[i+len(marker):], marker)
			st2 := st
			styled(&st2.style)
			walkInline(inner, st2, out)
			s = rest
			i = 0
			continue
		}
		// Inline HTML styling tags the prompt allows.
		if s[i] == '<' {
			if m := reHTMLTag.FindString(s[i:]); m != "" {
				tag := strings.Trim(m, "</> ")
				if tag == "br" || tag == "br/" {
					text.WriteByte('\n')
					i += len(m)
					continue
				}
				closing := strings.HasPrefix(m, "</")
				closeTag := "</" + tag + ">"
				if !closing {
					if end := strings.Index(s[i:], closeTag); end >= 0 {
						flush()
						st2 := st
						switch tag {
						case "u":
							st2.style.Underline = true
						case "sup":
							st2.style.Superscript = true
						case "sub":
							st2.style.Subscript = true
						case "mark":
							st2.style.Highlight = true
						}
						walkInline(s[i+len(m):i+end], st2, out)
						i += end + len(closeTag)
						continue
					}
				}
				i += len(m) // stray tag: drop it
				continue
			}
		}
		// Inline image: keep the description as text.
		if s[i] == '!' {
			if m := reInlineImage.FindStringSubmatch(s[i:]); m != nil {
				text.WriteString(m[1])
				i += len(m[0])
				continue
			}
		}
		// Link.
		if s[i] == '[' {
			if m := reLink.FindStringSubmatch(s[i:]); m != nil {
				flush()
				st2 := st
				st2.link = strings.TrimSpace(m[2])
				walkInline(m[1], st2, out)
				i += len(m[0])
				continue
			}
		}
		text.WriteByte(s[i])
		i++
	}
	flush()
}

// matchEmphasis reports the emphasis marker at the start of s (longest
// first) and how it modifies a style. Empty marker means no match.
func matchEmphasis(s string) (string, func(*ir.Style)) {
	for _, c := range []struct {
		marker string
		apply  func(*ir.Style)
	}{
		{"***", func(st *ir.Style) { st.Bold, st.Italic = true, true }},
		{"**", func(st *ir.Style) { st.Bold = true }},
		{"~~", func(st *ir.Style) { st.Strikethrough = true }},
		{"*", func(st *ir.Style) { st.Italic = true }},
		{"__", func(st *ir.Style) { st.Bold = true }},
		{"_", func(st *ir.Style) { st.Italic = true }},
	} {
		if !strings.HasPrefix(s, c.marker) {
			continue
		}
		rest := s[len(c.marker):]
		// A marker must open against non-space text and have a closer.
		if rest == "" || rest[0] == ' ' {
			continue
		}
		if idx := strings.Index(rest, c.marker); idx > 0 {
			return c.marker, c.apply
		}
	}
	return "", nil
}

// untilMarker splits s at the first occurrence of marker, returning the
// content before it and everything after it.
func untilMarker(s, marker string) (inner, rest string) {
	if idx := strings.Index(s, marker); idx >= 0 {
		return s[:idx], s[idx+len(marker):]
	}
	return s, ""
}

// coalesce merges adjacent spans with identical styling.
func coalesce(spans []ir.Span) []ir.Span {
	var out []ir.Span
	for _, sp := range spans {
		if sp.Text == "" {
			continue
		}
		if n := len(out); n > 0 && sameStyle(out[n-1], sp) {
			out[n-1].Text += sp.Text
			continue
		}
		out = append(out, sp)
	}
	return out
}

func sameStyle(a, b ir.Span) bool {
	if a.Link != b.Link {
		return false
	}
	switch {
	case a.Style == nil && b.Style == nil:
		return true
	case a.Style == nil || b.Style == nil:
		return false
	default:
		return *a.Style == *b.Style
	}
}
