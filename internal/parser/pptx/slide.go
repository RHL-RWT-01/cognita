package pptx

import (
	"strings"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser/ooxml"
)

// slideContext carries the resources needed to resolve one slide.
type slideContext struct {
	parts   ooxml.Container
	rels    ooxml.Rels
	baseDir string
}

// page walks the slide shape tree and produces the page. The title
// placeholder is emitted first as a heading; remaining shapes follow in
// document order.
func (sc *slideContext) page(number int, root *ooxml.Node) *ir.Page {
	page := &ir.Page{Number: number}
	tree := root.Find("spTree")
	if tree == nil {
		return page
	}

	var title *ir.Block
	var body []*ir.Block
	for _, shape := range tree.Children {
		switch shape.Local() {
		case "sp":
			if isTitle(shape) {
				if b := textShapeHeading(shape); b != nil && title == nil {
					title = b
					continue
				}
			}
			body = append(body, textShapeBlocks(shape)...)
		case "pic":
			if b := sc.pictureBlock(shape); b != nil {
				body = append(body, b)
			}
		case "graphicFrame":
			if b := tableBlock(shape); b != nil {
				body = append(body, b)
			}
		}
	}

	if title != nil {
		page.Blocks = append(page.Blocks, title)
	}
	page.Blocks = append(page.Blocks, body...)
	return page
}

// isTitle reports whether a shape is a title placeholder.
func isTitle(shape *ooxml.Node) bool {
	ph := shape.Find("ph")
	if ph == nil {
		return false
	}
	switch ph.Attr("type") {
	case "title", "ctrTitle":
		return true
	}
	return false
}

// paragraph is one <a:p>: its text and outline level.
type paragraph struct {
	text  string
	level int
}

// shapeParagraphs collects the non-empty paragraphs of a shape's text body.
func shapeParagraphs(shape *ooxml.Node) []paragraph {
	body := shape.Child("txBody")
	if body == nil {
		return nil
	}
	var out []paragraph
	for _, p := range body.Elements("p") {
		var sb strings.Builder
		for _, node := range p.Children {
			switch node.Local() {
			case "r": // text run
				if t := node.Child("t"); t != nil {
					sb.WriteString(t.CharData)
				}
			case "br":
				sb.WriteString("\n")
			}
		}
		text := strings.TrimRight(sb.String(), " ")
		if strings.TrimSpace(text) == "" {
			continue
		}
		level := 0
		if pr := p.Child("pPr"); pr != nil {
			level = atoi(pr.Attr("lvl"))
		}
		out = append(out, paragraph{text: text, level: level})
	}
	return out
}

// textShapeHeading renders a title shape as a single heading block.
func textShapeHeading(shape *ooxml.Node) *ir.Block {
	paras := shapeParagraphs(shape)
	if len(paras) == 0 {
		return nil
	}
	text := paras[0].text
	for _, p := range paras[1:] {
		text += " " + p.text
	}
	return &ir.Block{Type: ir.Heading, Level: 1, Text: text, Spans: []ir.Span{{Text: text}}}
}

// textShapeBlocks renders a non-title shape: a single paragraph becomes a
// Paragraph, multiple paragraphs become a bullet list nested by level.
func textShapeBlocks(shape *ooxml.Node) []*ir.Block {
	paras := shapeParagraphs(shape)
	switch len(paras) {
	case 0:
		return nil
	case 1:
		if paras[0].level == 0 {
			t := paras[0].text
			return []*ir.Block{{Type: ir.Paragraph, Text: t, Spans: []ir.Span{{Text: t}}}}
		}
	}
	return []*ir.Block{buildList(paras)}
}

// buildList nests paragraphs into a List by outline level.
func buildList(paras []paragraph) *ir.Block {
	root := &ir.Block{Type: ir.List, Metadata: map[string]any{"ordered": false}}
	// lists[l] is the open List at depth l; items[l] its most recent item.
	lists := map[int]*ir.Block{0: root}
	var lastItem *ir.Block
	lastLevel := 0
	for _, p := range paras {
		item := &ir.Block{Type: ir.ListItem, Level: p.level, Text: p.text, Spans: []ir.Span{{Text: p.text}}}
		if p.level > lastLevel && lastItem != nil {
			sub := &ir.Block{Type: ir.List, Level: p.level, Metadata: map[string]any{"ordered": false}}
			lastItem.Children = append(lastItem.Children, sub)
			lists[p.level] = sub
		}
		parent := lists[p.level]
		if parent == nil {
			parent = root
		}
		parent.Children = append(parent.Children, item)
		lastItem = item
		lastLevel = p.level
	}
	return root
}

// pictureBlock resolves a <p:pic> into an image block.
func (sc *slideContext) pictureBlock(shape *ooxml.Node) *ir.Block {
	blip := shape.Find("blip")
	if blip == nil {
		return nil
	}
	rid := blip.RelAttr("embed")
	rel, ok := sc.rels[rid]
	if !ok || rel.External {
		return nil
	}
	target := rel.Resolve(sc.baseDir)
	data, ok := sc.parts[target]
	if !ok {
		return nil
	}
	name := target[strings.LastIndexByte(target, '/')+1:]
	alt := ""
	if cNvPr := shape.Find("cNvPr"); cNvPr != nil {
		alt = cNvPr.Attr("descr")
	}
	return &ir.Block{Type: ir.Image, ImageData: &ir.ImageData{
		Name:    name,
		MIME:    mimeForExt(name),
		AltText: alt,
		Data:    data,
	}}
}

// tableBlock resolves a graphicFrame that carries an <a:tbl>.
func tableBlock(frame *ooxml.Node) *ir.Block {
	tbl := frame.Find("tbl")
	if tbl == nil {
		return nil
	}
	td := &ir.TableData{}
	for _, tr := range tbl.Elements("tr") {
		row := &ir.TableRow{}
		for _, tc := range tr.Elements("tc") {
			text := cellText(tc)
			cell := &ir.TableCell{Blocks: []*ir.Block{{
				Type: ir.Paragraph, Text: text, Spans: []ir.Span{{Text: text}},
			}}}
			if s := atoi(tc.Attr("gridSpan")); s > 1 {
				cell.ColSpan = s
			}
			if s := atoi(tc.Attr("rowSpan")); s > 1 {
				cell.RowSpan = s
			}
			// Cells continued by a horizontal or vertical merge are skipped.
			if tc.Attr("hMerge") == "1" || tc.Attr("vMerge") == "1" {
				continue
			}
			row.Cells = append(row.Cells, cell)
		}
		if len(row.Cells) > 0 {
			td.Rows = append(td.Rows, row)
		}
	}
	if len(td.Rows) == 0 {
		return nil
	}
	return &ir.Block{Type: ir.Table, TableData: td}
}

// cellText concatenates the text of a table cell's paragraphs.
func cellText(tc *ooxml.Node) string {
	var parts []string
	for _, t := range tc.FindAll("t") {
		if t.CharData != "" {
			parts = append(parts, t.CharData)
		}
	}
	return strings.Join(parts, " ")
}

func atoi(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		n = n*10 + int(s[i]-'0')
	}
	return n
}
