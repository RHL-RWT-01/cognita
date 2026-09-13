// Package primitive defines the low-level positioned elements that
// coordinate-based parsers (PDF, and future image/OCR parsers) extract from
// a file before any structural understanding exists.
//
// Primitives are the input to the layout engine (internal/layout), which
// groups them into IR blocks. Keeping primitives format-agnostic is what
// lets a single layout engine serve every coordinate-based format.
//
// Coordinate convention: origin at the TOP-LEFT of the page, Y grows
// downward, units are points (1/72 inch). Parsers whose native coordinate
// system differs (PDF uses bottom-left) must convert before emitting.
package primitive

// Document is a parsed but not yet structurally analyzed document.
type Document struct {
	// Metadata carries document-level metadata keyed by well-known names
	// ("title", "author", "subject", "keywords", "creator", "producer",
	// "created", "modified" - dates in RFC 3339).
	Metadata map[string]string
	Pages    []*Page
	// Fonts holds embedded font programs referenced by fragments' FontRef,
	// deduped across the document. Consumed by the renderer to reconstruct
	// pages with the original glyph outlines.
	Fonts []FontProgram
	// Bookmarks is the document's own navigation tree (PDF /Outlines), if any.
	Bookmarks []Bookmark
}

// Bookmark is one entry in the document's author-provided outline (a PDF
// bookmark), pointing at a page and nesting child entries.
type Bookmark struct {
	Title    string
	Page     int // 1-based target page (0 if the destination did not resolve)
	Children []Bookmark
}

// Link is a clickable region on a page: an external URI or an internal jump to
// another page. Rect is in the page's top-left-origin point space.
type Link struct {
	X, Y, W, H float64
	URI        string // external target ("" for internal links)
	Page       int    // internal target page, 1-based (0 for external links)
}

// FontProgram is an embedded font file (TrueType, OpenType, or bare CFF)
// extracted verbatim from the source so pages can be re-rendered with the
// document's own typefaces.
type FontProgram struct {
	// Ref is the stable key fragments use to select this program (the raw,
	// subset-qualified BaseFont name for PDF).
	Ref string
	// Format is one of "truetype", "opentype", "cff".
	Format string
	Data   []byte
}

// Page holds the primitives of one page.
type Page struct {
	Number    int // 1-based
	Width     float64
	Height    float64
	Fragments []Fragment
	Images    []Image
	// Rules and Highlights are decoration graphics used to recover
	// underline/strikethrough/highlight styling on nearby text; VRules
	// are vertical bars used as table column borders.
	Rules      []Rule
	VRules     []VRule
	Highlights []Highlight
	// Preview is the page's own raster (a scan or uploaded image), kept
	// separate from content Images so consuming an image for OCR does not
	// lose the page's visual record.
	Preview *Image
	// Links are the page's clickable link annotations.
	Links []Link
}

// Fragment is a run of text with uniform styling at a known position.
// Fragments are typically fractions of a line (one PDF show-text operation).
type Fragment struct {
	Text string
	// X, Y is the top-left corner of the fragment's bounding box.
	X, Y          float64
	Width, Height float64
	// Baseline is the Y coordinate of the text baseline (top-left origin).
	Baseline float64
	FontName string
	// FontRef selects the embedded program in Document.Fonts to render this
	// run with (empty when the font is not embedded).
	FontRef  string
	FontSize float64
	Bold     bool
	Italic   bool
	// Decorations detected from page graphics (rules/fills near the text).
	Underline     bool
	Strikethrough bool
	Highlight     bool
	// Color as "#rrggbb" if known.
	Color string
}

// Rule is a thin filled or stroked horizontal bar - the graphic form of
// underlines, strikethroughs and table borders.
type Rule struct {
	X, Y, W, H float64 // top-left origin, points
	Color      string  // "#rrggbb" if known
}

// VRule is a thin vertical bar - the graphic form of table column borders.
type VRule struct {
	X, Y, W, H float64
	Color      string
}

// Highlight is a filled rectangle wide and tall enough to sit behind text
// (marker-pen highlights, colored callout boxes).
type Highlight struct {
	X, Y, W, H float64
	Color      string
}

// Image is a raster image placed on the page.
type Image struct {
	Name          string
	MIME          string
	X, Y          float64 // top-left corner
	Width, Height float64 // display size on page, in points
	PixelWidth    int
	PixelHeight   int
	Data          []byte
}
