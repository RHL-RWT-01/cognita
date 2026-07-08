package docx

import (
	"context"
	"fmt"
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// converter holds the resolved supporting parts while the body is
// translated into IR blocks.
type converter struct {
	styles    *styleSheet
	numbering *numbering
	rels      relationships
	parts     map[string][]byte
}

// convertBody parses word/document.xml and returns the document pages.
func (c *converter) convertBody(ctx context.Context, data []byte) ([]*ir.Page, error) {
	root, err := parseXMLTree(data)
	if err != nil {
		return nil, fmt.Errorf("docx: parse word/document.xml: %w", err)
	}
	body := root.child("body")
	if body == nil {
		return nil, fmt.Errorf("docx: word/document.xml has no w:body element")
	}
	b := newBuilder(true)
	if err := c.convertBlockChildren(ctx, body, b); err != nil {
		return nil, err
	}
	return b.finish(), nil
}

// convertBlockChildren converts the block-level children of an element
// (a body, sdtContent or table cell) into the builder.
func (c *converter) convertBlockChildren(ctx context.Context, parent *xmlNode, b *builder) error {
	for _, ch := range parent.children {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("docx: %w", err)
		}
		switch ch.name.Local {
		case "p":
			c.convertParagraph(ch, b)
		case "tbl":
			b.add(c.convertTable(ctx, ch))
		case "sdt":
			if content := ch.child("sdtContent"); content != nil {
				if err := c.convertBlockChildren(ctx, content, b); err != nil {
					return err
				}
			}
		default:
			// sectPr, bookmarks, proofing marks, etc. carry no content.
		}
	}
	return nil
}

// inline events produced while walking a paragraph's runs, in document
// order.
type eventKind int

const (
	evSpan eventKind = iota
	evImage
	evPageBreak
)

type event struct {
	kind eventKind
	span ir.Span
	img  *ir.Block
}

// convertParagraph converts one w:p into zero or more blocks: a text
// block (paragraph, heading or list item), image blocks for embedded
// pictures, and page breaks where explicit breaks occur.
func (c *converter) convertParagraph(p *xmlNode, b *builder) {
	var styleID string
	var directOutline *int
	var directNum *numRef
	if pPr := p.child("pPr"); pPr != nil {
		if ps := pPr.child("pStyle"); ps != nil {
			styleID = ps.attr("val")
		}
		if o := pPr.child("outlineLvl"); o != nil {
			if v, err := strconv.Atoi(o.attr("val")); err == nil {
				directOutline = &v
			}
		}
		directNum = parseNumRef(pPr.child("numPr"))
		if pb := pPr.child("pageBreakBefore"); pb != nil && onOff(pb.attr("val")) {
			b.pageBreak()
		}
	}

	headingLevel := c.headingLevel(styleID, directOutline)
	isList, ordered, listLevel := c.listInfo(styleID, directNum)

	events := c.collectInline(p, c.styles.runPropsFor(styleID), "")

	var spans []ir.Span
	var images []*ir.Block
	flushSegment := func() {
		spans = mergeSpans(spans)
		if len(spans) > 0 {
			blk := &ir.Block{Spans: spans, Text: joinSpanText(spans)}
			switch {
			case headingLevel > 0:
				blk.Type = ir.Heading
				blk.Level = headingLevel
				b.add(blk)
			case isList:
				blk.Type = ir.ListItem
				b.addListItem(listEntry{level: listLevel, ordered: ordered, item: blk})
			default:
				blk.Type = ir.Paragraph
				b.add(blk)
			}
		}
		for _, img := range images {
			b.add(img)
		}
		spans, images = nil, nil
	}
	for _, ev := range events {
		switch ev.kind {
		case evSpan:
			spans = append(spans, ev.span)
		case evImage:
			images = append(images, ev.img)
		case evPageBreak:
			flushSegment()
			b.pageBreak()
		}
	}
	flushSegment()
}

// headingLevel resolves the heading level of a paragraph: heading-family
// style IDs (Heading1..Heading9, Title, including styles based on them)
// win, then a direct w:outlineLvl, then an outline level inherited from
// the style chain. 0 means "not a heading".
func (c *converter) headingLevel(styleID string, direct *int) int {
	if lvl := c.styles.headingLevel(styleID); lvl > 0 {
		return lvl
	}
	if direct != nil && *direct >= 0 && *direct <= 8 {
		return *direct + 1
	}
	if o := c.styles.outlineFor(styleID); o != nil && *o >= 0 && *o <= 8 {
		return *o + 1
	}
	return 0
}

// listInfo resolves whether a paragraph is a list item, whether the list
// is ordered, and its 0-based nesting level. A direct w:numPr wins over a
// style-inherited one; numId "0" explicitly removes numbering.
func (c *converter) listInfo(styleID string, direct *numRef) (isList, ordered bool, level int) {
	ref := direct
	if ref == nil {
		ref = c.styles.numRefFor(styleID)
	}
	if ref == nil || ref.numID == "" || ref.numID == "0" {
		return false, false, 0
	}
	return true, c.numbering.isOrdered(ref.numID, ref.ilvl), ref.ilvl
}

// fldSimpleHyperlinkRe extracts the target of a HYPERLINK field code.
var fldSimpleHyperlinkRe = regexp.MustCompile(`HYPERLINK\s+"([^"]+)"`)

// collectInline walks the inline content of a paragraph (or hyperlink,
// tracked-change wrapper, ...) and emits ordered events. base carries the
// style-inherited run properties; link the enclosing hyperlink target.
// Tracked changes are resolved by accepting insertions (w:ins) and
// skipping deletions (w:del).
func (c *converter) collectInline(parent *xmlNode, base runProps, link string) []event {
	var evs []event
	for _, ch := range parent.children {
		switch ch.name.Local {
		case "r":
			evs = append(evs, c.runEvents(ch, base, link)...)
		case "hyperlink":
			l := c.hyperlinkTarget(ch)
			if l == "" {
				l = link
			}
			evs = append(evs, c.collectInline(ch, base, l)...)
		case "ins", "moveTo", "smartTag", "dir", "bdo":
			evs = append(evs, c.collectInline(ch, base, link)...)
		case "sdt":
			if content := ch.child("sdtContent"); content != nil {
				evs = append(evs, c.collectInline(content, base, link)...)
			}
		case "fldSimple":
			l := link
			if m := fldSimpleHyperlinkRe.FindStringSubmatch(ch.attr("instr")); m != nil {
				l = m[1]
			}
			evs = append(evs, c.collectInline(ch, base, l)...)
		default:
			// pPr, del, moveFrom, bookmarks, proofErr, comments: skipped.
		}
	}
	return evs
}

// runEvents converts one w:r into events. Effective character properties
// are: direct w:rPr merged over the referenced character style's resolved
// properties, merged over the paragraph style's resolved properties.
func (c *converter) runEvents(r *xmlNode, base runProps, link string) []event {
	props := base
	if rPr := r.child("rPr"); rPr != nil {
		if rs := rPr.child("rStyle"); rs != nil {
			props = c.styles.runPropsFor(rs.attr("val")).mergedOver(props)
		}
		props = parseRunProps(rPr).mergedOver(props)
	}
	style := props.irStyle()

	var evs []event
	text := func(s string) {
		sp := ir.Span{Text: s, Link: link}
		if style != nil {
			cp := *style
			sp.Style = &cp
		}
		evs = append(evs, event{kind: evSpan, span: sp})
	}
	for _, ch := range r.children {
		switch ch.name.Local {
		case "t":
			text(ch.text)
		case "tab":
			text("\t")
		case "br":
			if ch.attr("type") == "page" {
				evs = append(evs, event{kind: evPageBreak})
			} else {
				text("\n")
			}
		case "cr":
			text("\n")
		case "noBreakHyphen":
			text("-")
		case "drawing":
			if img := c.imageFromDrawing(ch); img != nil {
				evs = append(evs, event{kind: evImage, img: img})
			}
		case "pict", "object":
			if img := c.imageFromVML(ch); img != nil {
				evs = append(evs, event{kind: evImage, img: img})
			}
		default:
			// delText, lastRenderedPageBreak, rPr, fldChar, instrText, sym:
			// deleted text and soft pagination hints are intentionally
			// dropped; complex field codes are not resolved.
		}
	}
	return evs
}

// hyperlinkTarget resolves a w:hyperlink to a link target: the r:id
// relationship for external links, or "#anchor" for links to internal
// bookmarks (w:anchor).
func (c *converter) hyperlinkTarget(h *xmlNode) string {
	if id := h.attr("id"); id != "" {
		if rel, ok := c.rels[id]; ok && rel.target != "" {
			return rel.target
		}
	}
	if a := h.attr("anchor"); a != "" {
		return "#" + a
	}
	return ""
}

// EMU conversions: 914400 EMU = 1 inch = 72 pt = 96 px.
const emuPerInch = 914400

func emuToPx(emu int64) int     { return int(math.Round(float64(emu) * 96 / emuPerInch)) }
func emuToPt(emu int64) float64 { return float64(emu) * 72 / emuPerInch }
func ptToPx(pt float64) int     { return int(math.Round(pt * 96 / 72)) }

// imageFromDrawing converts a DrawingML w:drawing (inline or anchored)
// into an Image block, resolving the a:blip r:embed relationship to the
// media part bytes. Non-picture drawings (charts, shapes) yield nil.
func (c *converter) imageFromDrawing(d *xmlNode) *ir.Block {
	blip := d.find("blip")
	if blip == nil {
		return nil
	}
	relID := blip.attr("embed")
	if relID == "" {
		relID = blip.attr("link")
	}
	img := &ir.ImageData{}
	blk := &ir.Block{Type: ir.Image, ImageData: img}
	if ext := d.find("extent"); ext != nil {
		cx, errX := strconv.ParseInt(ext.attr("cx"), 10, 64)
		cy, errY := strconv.ParseInt(ext.attr("cy"), 10, 64)
		if errX == nil && errY == nil && cx > 0 && cy > 0 {
			img.Width = emuToPx(cx)
			img.Height = emuToPx(cy)
			blk.Metadata = map[string]any{
				"width_pt":  emuToPt(cx),
				"height_pt": emuToPt(cy),
			}
		}
	}
	if docPr := d.find("docPr"); docPr != nil {
		img.Name = docPr.attr("name")
		img.AltText = docPr.attr("descr")
	}
	c.attachMedia(img, relID)
	return blk
}

// imageFromVML converts a legacy VML w:pict / w:object with v:imagedata
// into an Image block. Sizes come from the shape's CSS-like style
// attribute (pt units) when available.
func (c *converter) imageFromVML(p *xmlNode) *ir.Block {
	idata := p.find("imagedata")
	if idata == nil {
		return nil
	}
	relID := idata.attr("id")
	img := &ir.ImageData{Name: idata.attr("title")}
	blk := &ir.Block{Type: ir.Image, ImageData: img}
	if shape := p.find("shape"); shape != nil {
		if w, h, ok := vmlShapeSizePt(shape.attr("style")); ok {
			img.Width = ptToPx(w)
			img.Height = ptToPx(h)
			blk.Metadata = map[string]any{"width_pt": w, "height_pt": h}
		}
		if img.AltText == "" {
			img.AltText = shape.attr("alt")
		}
	}
	c.attachMedia(img, relID)
	return blk
}

// vmlShapeSizePt extracts width/height in points from a VML style string
// such as "width:120pt;height:80.5pt".
func vmlShapeSizePt(style string) (w, h float64, ok bool) {
	for _, decl := range strings.Split(style, ";") {
		k, v, found := strings.Cut(decl, ":")
		if !found {
			continue
		}
		v = strings.TrimSpace(v)
		if !strings.HasSuffix(v, "pt") {
			continue
		}
		f, err := strconv.ParseFloat(strings.TrimSuffix(v, "pt"), 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(k) {
		case "width":
			w = f
		case "height":
			h = f
		}
	}
	return w, h, w > 0 && h > 0
}

// attachMedia resolves an image relationship ID to the media part and
// fills the image name, MIME type and raw bytes. Missing relationships or
// parts degrade gracefully to an image block without bytes.
func (c *converter) attachMedia(img *ir.ImageData, relID string) {
	if relID == "" {
		return
	}
	rel, ok := c.rels[relID]
	if !ok || rel.target == "" || rel.external() {
		return
	}
	partPath := resolvePartPath("word", rel.target)
	if img.Name == "" {
		img.Name = path.Base(partPath)
	}
	img.MIME = mimeFromExt(path.Ext(partPath))
	img.Data = c.parts[partPath]
}

// mimeFromExt maps a media file extension to a MIME type.
func mimeFromExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".svg":
		return "image/svg+xml"
	case ".webp":
		return "image/webp"
	case ".emf":
		return "image/emf"
	case ".wmf":
		return "image/wmf"
	default:
		return "application/octet-stream"
	}
}

// mergeSpans drops empty spans and coalesces adjacent spans that share
// style and link, so each Block carries the minimal uniform runs.
func mergeSpans(spans []ir.Span) []ir.Span {
	var out []ir.Span
	for _, s := range spans {
		if s.Text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Link == s.Link && styleEqual(out[n-1].Style, s.Style) {
			out[n-1].Text += s.Text
			continue
		}
		out = append(out, s)
	}
	return out
}

func styleEqual(a, b *ir.Style) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// joinSpanText concatenates span texts into the block's plain text.
func joinSpanText(spans []ir.Span) string {
	var sb strings.Builder
	for _, s := range spans {
		sb.WriteString(s.Text)
	}
	return sb.String()
}
