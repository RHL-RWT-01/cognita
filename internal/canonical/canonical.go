// Package canonical projects the internal block-tree IR (internal/ir) into the
// canonical, machine-readable Document representation that the public API
// exposes. It is a pure, deterministic projection: it adds no new parsing and
// holds no source of truth of its own — the ir.Document remains authoritative,
// and everything here (sections, flat elements, assets, relationships) is
// derived from it. Chunks and other outputs are, in turn, derived from this
// projection, so there is exactly one path from source to structure.
//
// The design separates physical reality (a page, a bbox, per-page reading
// order, source block ids) from semantic structure (sections, hierarchy,
// relationships): the same element carries both, but the two are never
// conflated. Extracted content is never promoted to a heading without the IR
// having classified it as one.
package canonical

import "cognita/internal/ir"

// SchemaVersion is the version of the canonical output schema. Bump it when
// field semantics change so consumers can evolve safely.
const SchemaVersion = "1.0"

// Document is the canonical, projected representation of a parsed document.
type Document struct {
	SchemaVersion string         `json:"schema_version"`
	Document      DocInfo        `json:"document"`
	Metadata      ir.Metadata    `json:"metadata"`
	Pages         []*Page        `json:"pages"`
	Elements      []*Element     `json:"elements"`
	Relationships []Relationship `json:"relationships,omitempty"`
	Assets        []*Asset       `json:"assets,omitempty"`
}

// DocInfo is the top-level document identity.
type DocInfo struct {
	ID         string `json:"id"`
	Title      string `json:"title,omitempty"`
	SourceType string `json:"source_type,omitempty"`
	PageCount  int    `json:"page_count"`
}

// Page is a first-class physical page. Elements lists the ids of the content
// elements physically on the page, in reading order (headers/footers included,
// section containers excluded — those live in the element hierarchy).
type Page struct {
	ID       string   `json:"id"`
	Number   int      `json:"number"`
	Width    float64  `json:"width,omitempty"`
	Height   float64  `json:"height,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Elements []string `json:"elements"`
	// Regions are the ids of the physical column/region elements detected on
	// the page (present only for multi-column pages).
	Regions []string `json:"regions,omitempty"`
}

// Source ties an element back to the exact IR blocks it was projected from, so
// any value can be traced to its origin without re-parsing.
type Source struct {
	BlockIDs []string `json:"block_ids,omitempty"`
}

// Element is one typed unit of the document. Sections are container elements
// (Title + Children); everything else is content. A content element carries its
// physical location (Page, BBox, Source) and its place in both the reading
// flow (PrevID/NextID) and the hierarchy (ParentID/SectionID).
type Element struct {
	ID   string `json:"id"`
	Type string `json:"type"`

	Page int      `json:"page,omitempty"`
	BBox *ir.BBox `json:"bbox,omitempty"`
	Source *Source `json:"source,omitempty"`

	ParentID  string `json:"parent_id,omitempty"`
	SectionID string `json:"section_id,omitempty"`
	// RegionID is the physical column/region the element sits in, when the page
	// is multi-column. Physical grouping, kept separate from SectionID.
	RegionID string `json:"region_id,omitempty"`
	PrevID   string `json:"prev_id,omitempty"`
	NextID   string `json:"next_id,omitempty"`

	// Level is the heading/section level (1-based) or list nesting depth.
	Level int `json:"level,omitempty"`
	// Title is the section title (a section's heading text).
	Title string `json:"title,omitempty"`
	// Children are the ids of a section's direct children, in reading order.
	Children []string `json:"children,omitempty"`

	Text string `json:"text,omitempty"`

	// Type-specific payloads.
	Table   *Table `json:"table,omitempty"`
	List    *List  `json:"list,omitempty"`
	AssetID string `json:"asset_id,omitempty"` // figure/image -> Asset.ID
	Caption string `json:"caption,omitempty"`  // figure caption text, if resolved
	Marker  string `json:"marker,omitempty"`   // footnote marker, if any

	ContentHash string `json:"content_hash,omitempty"`
}

// Table is a structured table: named columns and rows of grounded cells. It is
// never flattened into prose.
type Table struct {
	Columns    []Column `json:"columns,omitempty"`
	Rows       []Row    `json:"rows"`
	HeaderRows int      `json:"header_rows,omitempty"`
}

// Column is a table column header.
type Column struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Row is one table row.
type Row struct {
	ID    string `json:"id"`
	Cells []Cell `json:"cells"`
}

// Cell is one table cell with its own grounding (bbox + source) and, when the
// source provides evidence, row/column spans.
type Cell struct {
	ID      string   `json:"id"`
	Text    string   `json:"text,omitempty"`
	Row     int      `json:"row"`
	Column  int      `json:"column"`
	RowSpan int      `json:"row_span,omitempty"`
	ColSpan int      `json:"col_span,omitempty"`
	BBox    *ir.BBox `json:"bbox,omitempty"`
	Source  *Source  `json:"source,omitempty"`
}

// List is a structured (optionally ordered, optionally nested) list.
type List struct {
	Ordered bool       `json:"ordered"`
	Items   []ListItem `json:"items"`
}

// ListItem is one list item, which may nest a sub-list's items.
type ListItem struct {
	Text     string     `json:"text,omitempty"`
	Children []ListItem `json:"children,omitempty"`
	Source   *Source    `json:"source,omitempty"`
}

// Asset is a binary payload (an image) stored once and referenced by elements
// via AssetID, so binary data is never duplicated across elements.
type Asset struct {
	ID     string   `json:"id"`
	Type   string   `json:"type"`
	Page   int      `json:"page,omitempty"`
	MIME   string   `json:"mime_type,omitempty"`
	Width  int      `json:"width,omitempty"`
	Height int      `json:"height,omitempty"`
	BBox   *ir.BBox `json:"bbox,omitempty"`
	Data   []byte   `json:"data,omitempty"`
}

// Relationship is an explicit typed edge between two elements. Vocabulary:
// "contains", "has_caption", "caption_of", "references".
type Relationship struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Type   string `json:"type"`
}
