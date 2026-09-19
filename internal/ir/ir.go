package ir

import (
	"fmt"
	"strings"
	"time"
)

// Format identifies the source document format a Document was parsed from.
// It is informational only: consumers of the IR must not branch on it.
type Format string

const (
	FormatPDF   Format = "pdf"
	FormatDOCX  Format = "docx"
	FormatXLSX  Format = "xlsx"
	FormatPPTX  Format = "pptx"
	FormatHTML  Format = "html"
	FormatEmail Format = "email" // RFC 5322 message (.eml)
	FormatImage Format = "image" // PNG, JPEG, GIF - scanned pages, photos
)

// IRVersion is the semantic version of the IR schema. It is stamped on every
// Document so SDKs and downstream consumers can pin to and validate against a
// known shape — the IR is Cognita's stable "compiler target" / ABI.
const IRVersion = "1.0.0"

// Document is the root of the IR.
type Document struct {
	// IRVersion is the IR schema version this document conforms to.
	IRVersion string `json:"ir_version,omitempty"`
	// ID is a deterministic identifier for the document (content hash).
	ID string `json:"id"`
	// SourceFormat records the original file format. Informational only.
	SourceFormat Format   `json:"source_format"`
	Metadata     Metadata `json:"metadata"`
	Pages        []*Page  `json:"pages"`
	// Outline is the nested section tree derived from headings — the
	// document's structural "AST". Populated by Analyze.
	Outline []*OutlineNode `json:"outline,omitempty"`
	// Diagnostics are analysis findings (compiler-style warnings) about the
	// parse: low-confidence regions, likely-missed structure, etc. Populated
	// by Analyze.
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Edges are resolved cross-references between blocks (a "Figure 3" mention
	// to the figure, a caption to its figure/table). The reading-order flow
	// plus these edges make the document a navigable graph. Populated by Analyze.
	Edges []Edge `json:"edges,omitempty"`
	// Fonts holds the embedded font programs referenced by page TextRuns'
	// FontRef, so the renderer can reconstruct born-digital pages with the
	// document's own typefaces. Present only when the source embedded fonts.
	Fonts []*FontProgram `json:"fonts,omitempty"`
	// Bookmarks is the document's author-provided navigation tree (e.g. PDF
	// bookmarks / TOC). Distinct from Outline, which is derived from headings.
	Bookmarks []*Bookmark `json:"bookmarks,omitempty"`
}

// Bookmark is one entry in the document's author-provided outline (PDF
// bookmarks), pointing at a target page and nesting children.
type Bookmark struct {
	Title    string      `json:"title"`
	Page     int         `json:"page,omitempty"` // 1-based; 0 when unresolved
	Children []*Bookmark `json:"children,omitempty"`
}

// Link is a clickable region on a page — an external URI or an internal jump
// to another page — captured from the source's link annotations.
type Link struct {
	BBox *BBox  `json:"bbox"`
	URI  string `json:"uri,omitempty"`  // external target
	Page int    `json:"page,omitempty"` // internal target page (1-based)
}

// FontProgram is an embedded font file (TrueType, OpenType, or bare CFF)
// carried alongside the IR so pages can be rendered with their original
// glyph outlines rather than a substitute face.
type FontProgram struct {
	// Ref is the key TextRun.FontRef uses to select this program.
	Ref string `json:"ref"`
	// Format is one of "truetype", "opentype", "cff".
	Format string `json:"format,omitempty"`
	// Data is the raw font program (base64 in JSON).
	Data []byte `json:"data,omitempty"`
}

// Metadata holds document-level metadata. Well-known fields are typed;
// anything else goes into Custom.
type Metadata struct {
	Title      string     `json:"title,omitempty"`
	Author     string     `json:"author,omitempty"`
	Subject    string     `json:"subject,omitempty"`
	Keywords   string     `json:"keywords,omitempty"`
	Creator    string     `json:"creator,omitempty"`
	Producer   string     `json:"producer,omitempty"`
	Language   string     `json:"language,omitempty"`
	CreatedAt  *time.Time `json:"created_at,omitempty"`
	ModifiedAt *time.Time `json:"modified_at,omitempty"`
	PageCount  int        `json:"page_count"`
	// Stats are derived document statistics (word/token counts, block-type
	// histogram, confidence). Populated by Analyze.
	Stats *Stats `json:"stats,omitempty"`
	// Custom holds format- or producer-specific metadata that has no
	// dedicated field. New enrichment stages may also write here.
	Custom map[string]any `json:"custom,omitempty"`
}

// Page is a single page (PDF) or a synthetic page/section (formats such as
// DOCX that have no fixed pagination use a single page unless explicit page
// breaks are present).
type Page struct {
	Number int     `json:"number"` // 1-based
	Width  float64 `json:"width,omitempty"`
	Height float64 `json:"height,omitempty"`
	// Unit is the unit of Width/Height and all bounding boxes on the page,
	// typically "pt" (1/72 inch).
	Unit   string   `json:"unit,omitempty"`
	Blocks []*Block `json:"blocks"`
	// Images collects every content image on the page in one place: the
	// binary payload plus placement and metadata. Image blocks in the
	// reading-order flow reference entries here via Block.ImageRef, so
	// payloads are stored exactly once.
	Images []*PageImage `json:"images,omitempty"`
	// Preview is the page's raster image when the source provided one (the
	// original scan of a scanned page or uploaded image). Born-digital
	// pages have no stored preview; the page renderer (internal/render)
	// produces one on demand.
	Preview *ImageData `json:"preview,omitempty"`
	// TextRuns are the page's positioned text fragments captured verbatim
	// from the source (exact baseline, position, size, color, and the font
	// they were set in). They are the high-fidelity reconstruction layer:
	// the renderer draws them with the embedded fonts (Document.Fonts) to
	// reproduce the original page, independent of how blocks grouped the text.
	// Present only for born-digital pages that carry positioned text.
	TextRuns []*TextRun `json:"text_runs,omitempty"`
	// Links are the page's clickable link annotations (external URIs and
	// internal page jumps), each with the region it covers.
	Links []*Link `json:"links,omitempty"`
}

// TextRun is one positioned run of text on a page (typically one show-text
// operation: a word or a short span on a single baseline).
type TextRun struct {
	// X is the left edge of the run in page units (top-left origin).
	X float64 `json:"x"`
	// Baseline is the Y of the text baseline in page units.
	Baseline float64 `json:"baseline"`
	// FontSize is the on-page em size in points.
	FontSize float64 `json:"font_size"`
	// FontRef selects the embedded program in Document.Fonts; empty when the
	// run's font was not embedded (the renderer substitutes a face).
	FontRef string `json:"font_ref,omitempty"`
	// Color is "#rrggbb" if known.
	Color string `json:"color,omitempty"`
	Text  string `json:"text"`
}

// PageImage is one content image of a page: payload, placement and the
// block that anchors it in the reading order.
type PageImage struct {
	// ID is deterministic within the document, e.g. "p1-img0".
	ID string `json:"id"`
	// BlockID is the Image block that places this image in reading order.
	BlockID string `json:"block_id,omitempty"`
	Name    string `json:"name,omitempty"`
	MIME    string `json:"mime,omitempty"`
	Width   int    `json:"width,omitempty"`  // pixels
	Height  int    `json:"height,omitempty"` // pixels
	BBox    *BBox  `json:"bbox,omitempty"`   // placement on the page
	AltText string `json:"alt_text,omitempty"`
	Data    []byte `json:"data,omitempty"` // base64 in JSON
}

// BlockType enumerates the kinds of structural blocks Cognita understands.
type BlockType string

const (
	Heading    BlockType = "heading"
	Paragraph  BlockType = "paragraph"
	Table      BlockType = "table"
	Image      BlockType = "image"
	List       BlockType = "list"
	ListItem   BlockType = "list_item"
	Quote      BlockType = "quote"
	Code       BlockType = "code"
	Header     BlockType = "header"
	Footer     BlockType = "footer"
	Caption    BlockType = "caption"
	PageNumber BlockType = "page_number"
	Footnote   BlockType = "footnote"
)

// BBox is an axis-aligned bounding box. The origin is the top-left corner
// of the page; Y grows downward. Units match Page.Unit.
type BBox struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Style captures character/appearance styling for a block or span.
type Style struct {
	FontName      string  `json:"font_name,omitempty"`
	FontSize      float64 `json:"font_size,omitempty"`
	Bold          bool    `json:"bold,omitempty"`
	Italic        bool    `json:"italic,omitempty"`
	Underline     bool    `json:"underline,omitempty"`
	Strikethrough bool    `json:"strikethrough,omitempty"`
	Superscript   bool    `json:"superscript,omitempty"`
	Subscript     bool    `json:"subscript,omitempty"`
	// Highlight marks text drawn over a colored highlight (e.g. marker pen).
	Highlight bool   `json:"highlight,omitempty"`
	Color     string `json:"color,omitempty"` // e.g. "#rrggbb"
}

// Span is a run of inline text with uniform styling, optionally a hyperlink.
type Span struct {
	Text  string `json:"text"`
	Style *Style `json:"style,omitempty"`
	// Link is the hyperlink target if this span is a link.
	Link string `json:"link,omitempty"`
}

// Block is the fundamental structural unit of the IR.
type Block struct {
	// ID is unique within the document and deterministic for a given input
	// (derived from page and reading order, e.g. "p2-b7").
	ID   string    `json:"id"`
	Type BlockType `json:"type"`
	// Page is the 1-based page number the block belongs to.
	Page int   `json:"page"`
	BBox *BBox `json:"bbox,omitempty"`
	// ReadingOrder is the 0-based position of the block in the natural
	// reading sequence of its page.
	ReadingOrder int `json:"reading_order"`
	// Confidence in [0,1] that the block's type/content is correct.
	// Structured formats (DOCX) report 1.0; layout analysis may report less.
	Confidence float64 `json:"confidence"`
	// Level is the heading level (1-9) for Heading blocks and the nesting
	// depth (0-based) for List/ListItem blocks.
	Level int `json:"level,omitempty"`
	// Text is the plain-text content of the block (concatenated spans).
	Text string `json:"text,omitempty"`
	// Spans carries the styled inline content. May be empty for container
	// blocks (List, Table) whose content lives in Children/TableData.
	Spans []Span `json:"spans,omitempty"`
	Style *Style `json:"style,omitempty"`
	// Children holds nested blocks: list items under a List, nested lists
	// under a ListItem, etc.
	Children []*Block `json:"children,omitempty"`
	// TableData is set when Type == Table.
	TableData *TableData `json:"table,omitempty"`
	// ImageData is set when Type == Image. After Document.CollectImages
	// runs (the manager calls it as the final pipeline step) the binary
	// payload lives in Page.Images and this holds metadata only.
	ImageData *ImageData `json:"image,omitempty"`
	// ImageRef is the Page.Images entry ID this Image block refers to.
	ImageRef string `json:"image_ref,omitempty"`
	// Metadata is an open extension point (e.g. "ordered": true on lists,
	// future: embeddings, semantic labels, entities, summaries).
	Metadata map[string]any `json:"metadata,omitempty"`
}

// TableData is the structured content of a Table block.
type TableData struct {
	Rows []*TableRow `json:"rows"`
	// HeaderRows is how many leading rows are header rows (0 if unknown).
	HeaderRows int `json:"header_rows,omitempty"`
}

// TableRow is one row of a table.
type TableRow struct {
	Cells []*TableCell `json:"cells"`
}

// TableCell is one cell; its content is itself a sequence of blocks so
// cells can contain paragraphs, lists or nested tables.
type TableCell struct {
	Blocks  []*Block `json:"blocks"`
	RowSpan int      `json:"row_span,omitempty"` // 0 or 1 => no span
	ColSpan int      `json:"col_span,omitempty"`
}

// ImageData is the content of an Image block. Data is base64 in JSON.
type ImageData struct {
	Name   string `json:"name,omitempty"`
	MIME   string `json:"mime,omitempty"`
	Width  int    `json:"width,omitempty"`  // pixels, if known
	Height int    `json:"height,omitempty"` // pixels, if known
	Data   []byte `json:"data,omitempty"`
	// AltText is the author-provided description, if any.
	AltText string `json:"alt_text,omitempty"`
}

// PlainText returns the block's text; for container blocks it concatenates
// the text of children (and table cells) recursively.
func (b *Block) PlainText() string {
	if b == nil {
		return ""
	}
	var sb strings.Builder
	b.writePlainText(&sb)
	return sb.String()
}

func (b *Block) writePlainText(sb *strings.Builder) {
	if b.Text != "" {
		sb.WriteString(b.Text)
	}
	if b.TableData != nil {
		for _, row := range b.TableData.Rows {
			for ci, cell := range row.Cells {
				if ci > 0 {
					sb.WriteString("\t")
				}
				for bi, cb := range cell.Blocks {
					if bi > 0 {
						sb.WriteString(" ")
					}
					cb.writePlainText(sb)
				}
			}
			sb.WriteString("\n")
		}
	}
	for i, c := range b.Children {
		if i > 0 || b.Text != "" {
			sb.WriteString("\n")
		}
		c.writePlainText(sb)
	}
}

// CellText returns the concatenated plain text of a table cell.
func (c *TableCell) CellText() string {
	parts := make([]string, 0, len(c.Blocks))
	for _, b := range c.Blocks {
		if t := b.PlainText(); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

// CollectImages moves image payloads out of the block tree into each
// page's Images array: every Image block gets a deterministic ImageRef
// ("p1-img0"), its metadata is copied to the page-level entry together
// with the bytes, and the block keeps metadata only. Calling it again is a
// no-op for already-collected blocks. Run after AssignIDs.
func (d *Document) CollectImages() {
	for _, p := range d.Pages {
		n := len(p.Images)
		for _, b := range p.Blocks {
			collectBlockImages(b, p, &n)
		}
	}
}

func collectBlockImages(b *Block, p *Page, n *int) {
	if b.Type == Image && b.ImageData != nil && b.ImageRef == "" {
		id := fmt.Sprintf("p%d-img%d", p.Number, *n)
		*n++
		p.Images = append(p.Images, &PageImage{
			ID:      id,
			BlockID: b.ID,
			Name:    b.ImageData.Name,
			MIME:    b.ImageData.MIME,
			Width:   b.ImageData.Width,
			Height:  b.ImageData.Height,
			BBox:    b.BBox,
			AltText: b.ImageData.AltText,
			Data:    b.ImageData.Data,
		})
		b.ImageRef = id
		b.ImageData.Data = nil
	}
	for _, c := range b.Children {
		collectBlockImages(c, p, n)
	}
	if b.TableData != nil {
		for _, row := range b.TableData.Rows {
			for _, cell := range row.Cells {
				for _, cb := range cell.Blocks {
					collectBlockImages(cb, p, n)
				}
			}
		}
	}
}

// ImageByRef finds a page's image entry by its ID.
func (p *Page) ImageByRef(ref string) *PageImage {
	for _, im := range p.Images {
		if im.ID == ref {
			return im
		}
	}
	return nil
}

// StripImageData returns a copy of the document with every embedded binary
// image payload removed - block images and page previews keep their
// metadata (name, MIME, dimensions) but not their bytes. The receiver is
// not modified, so stored documents can be served stripped safely.
func (d *Document) StripImageData() *Document {
	if d == nil {
		return nil
	}
	out := *d
	out.Pages = make([]*Page, len(d.Pages))
	for i, p := range d.Pages {
		np := *p
		if p.Preview != nil && len(p.Preview.Data) > 0 {
			pv := *p.Preview
			pv.Data = nil
			np.Preview = &pv
		}
		if len(p.Images) > 0 {
			np.Images = make([]*PageImage, len(p.Images))
			for j, im := range p.Images {
				ni := *im
				ni.Data = nil
				np.Images[j] = &ni
			}
		}
		np.Blocks = stripBlocksImageData(p.Blocks)
		out.Pages[i] = &np
	}
	return &out
}

func stripBlocksImageData(blocks []*Block) []*Block {
	if blocks == nil {
		return nil
	}
	out := make([]*Block, len(blocks))
	for i, b := range blocks {
		nb := *b
		if b.ImageData != nil && len(b.ImageData.Data) > 0 {
			im := *b.ImageData
			im.Data = nil
			nb.ImageData = &im
		}
		nb.Children = stripBlocksImageData(b.Children)
		if b.TableData != nil {
			td := *b.TableData
			td.Rows = make([]*TableRow, len(b.TableData.Rows))
			for ri, r := range b.TableData.Rows {
				nr := *r
				nr.Cells = make([]*TableCell, len(r.Cells))
				for ci, c := range r.Cells {
					nc := *c
					nc.Blocks = stripBlocksImageData(c.Blocks)
					nr.Cells[ci] = &nc
				}
				td.Rows[ri] = &nr
			}
			nb.TableData = &td
		}
		out[i] = &nb
	}
	return out
}

// BlockID builds the canonical deterministic block ID for a page number and
// reading-order index.
func BlockID(page, order int) string {
	return fmt.Sprintf("p%d-b%d", page, order)
}

// AssignIDs walks the document and assigns deterministic IDs and reading
// order to every block that does not have them yet. Parsers may call this
// once after construction instead of tracking counters themselves.
func (d *Document) AssignIDs() {
	for _, p := range d.Pages {
		order := 0
		for _, b := range p.Blocks {
			assignBlockIDs(b, p.Number, &order)
		}
	}
}

func assignBlockIDs(b *Block, page int, order *int) {
	b.Page = page
	b.ReadingOrder = *order
	b.ID = BlockID(page, *order)
	*order++
	if b.Confidence == 0 {
		b.Confidence = 1.0
	}
	for _, c := range b.Children {
		assignBlockIDs(c, page, order)
	}
	if b.TableData != nil {
		for _, row := range b.TableData.Rows {
			for _, cell := range row.Cells {
				for _, cb := range cell.Blocks {
					assignBlockIDs(cb, page, order)
				}
			}
		}
	}
}
