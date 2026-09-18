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
	// StructTree is the document's author-declared logical structure (a PDF
	// tagged-content /StructTreeRoot), if any. When present, it gives the
	// layout engine ground-truth reading order and semantics instead of
	// heuristics. nil means the document is untagged; the engine then falls
	// back to geometric structure recovery. Leaves reference on-page content
	// through (Page, MCID) pairs that match Fragment.MCID / Image.MCID.
	StructTree *StructNode
}

// StructNode is one element of a document's logical structure tree. Roles are
// normalized to the standard tag set ("Document", "Sect", "H1".."H6", "P",
// "L", "LI", "Lbl", "LBody", "Table", "TR", "TH", "TD", "Figure", "Caption",
// "Code", ...); producer-specific roles are mapped through the source's role
// map before they reach here. A node either groups child nodes or references
// marked content on a page (or both).
type StructNode struct {
	Role string
	// Page is the 1-based page the node's own marked content lives on (0 when
	// the node only groups children). MCIDs are the marked-content ids on that
	// page whose fragments/images belong directly to this node.
	Page     int
	MCIDs    []int
	Children []*StructNode
	// Attrs carries structure attributes that survive to the IR: "ColSpan",
	// "RowSpan" (table cells), "Alt" (figure alternate text), "ActualText".
	Attrs map[string]string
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
	// Paths are recovered vector graphics (charts, diagrams, logos) - painted
	// paths that are not plain text-decoration bars or table rules. The layout
	// engine clusters and rasterizes them into figure images.
	Paths []Path
}

// Point is a 2-D coordinate in the page's top-left-origin point space.
type Point struct{ X, Y float64 }

// Path is a painted vector graphic in device space: one or more subpaths
// (polylines; Bézier curves already flattened) with the fill/stroke that
// painted them. Axis-aligned rules and text-decoration bars are captured
// separately (Rule/VRule/Highlight) and never appear here.
type Path struct {
	Subpaths    [][]Point
	Fill        bool
	Stroke      bool
	FillColor   string // "#rrggbb" if known
	StrokeColor string // "#rrggbb" if known
	Width       float64 // stroke width in points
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
	// MCID is the marked-content id joining this fragment to a StructTree
	// leaf; -1 when the fragment carries no marked-content id. Meaningful
	// only when Document.StructTree is non-nil (tagged PDF).
	MCID int
	// Artifact marks content the producer tagged as page furniture
	// (/Artifact: running heads, page numbers, backgrounds). In tagged mode
	// these are dropped from the body as declared furniture.
	Artifact bool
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
	// MCID joins this image to a StructTree leaf (typically a /Figure); -1
	// when none. Meaningful only when Document.StructTree is non-nil.
	MCID int
	// Artifact marks the image as declared page furniture (/Artifact).
	Artifact bool
}
