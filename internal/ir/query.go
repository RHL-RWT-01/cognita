package ir

import "strings"

// Selector is a deterministic query over the IR — the "SELECT ... WHERE" a
// retrieval pipeline runs against the document's structure instead of guessing
// with embeddings. All set fields are ANDed together.
type Selector struct {
	// Type restricts to these block types (any match). Empty means all.
	Type []BlockType `json:"type,omitempty"`
	// HeadingPath keeps only blocks whose active heading breadcrumb contains
	// this string (case-insensitive).
	HeadingPath string `json:"heading_path,omitempty"`
	// Page restricts to a page range: [from] or [from,to] (1-based, inclusive).
	Page []int `json:"page,omitempty"`
	// Contains keeps only blocks whose text contains this string (case-insensitive).
	Contains string `json:"contains,omitempty"`
	// MinConfidence / MaxConfidence bound the block confidence. MaxConfidence
	// of 0 means "no upper bound".
	MinConfidence float64 `json:"min_confidence,omitempty"`
	MaxConfidence float64 `json:"max_confidence,omitempty"`
	// HasBBox, when true, keeps only blocks that carry geometry.
	HasBBox bool `json:"has_bbox,omitempty"`
	// Limit caps the number of matches (0 means default 200; hard cap 1000).
	Limit int `json:"limit,omitempty"`
}

// QueryMatch is one block returned by a Query, with the context needed to cite
// and locate it.
type QueryMatch struct {
	BlockID     string    `json:"block_id"`
	Type        BlockType `json:"type"`
	Page        int       `json:"page"`
	BBox        *BBox     `json:"bbox,omitempty"`
	Confidence  float64   `json:"confidence"`
	HeadingPath []string  `json:"heading_path,omitempty"`
	Text        string    `json:"text,omitempty"`
}

// Query returns the blocks matching the selector, in reading order. It tracks
// the active heading breadcrumb as it walks so heading_path filtering and output
// are accurate. List items and table-cell blocks are included.
func (d *Document) Query(sel Selector) []QueryMatch {
	limit := sel.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	typeSet := map[BlockType]bool{}
	for _, t := range sel.Type {
		typeSet[t] = true
	}
	pageFrom, pageTo := 0, 0
	if len(sel.Page) == 1 {
		pageFrom, pageTo = sel.Page[0], sel.Page[0]
	} else if len(sel.Page) >= 2 {
		pageFrom, pageTo = sel.Page[0], sel.Page[1]
	}
	contains := strings.ToLower(sel.Contains)
	headFilter := strings.ToLower(sel.HeadingPath)

	var out []QueryMatch
	var headings []string // active heading stack

	setHeading := func(level int, text string) {
		if level < 1 {
			level = 1
		}
		if level > len(headings)+1 {
			level = len(headings) + 1
		}
		headings = append(headings[:level-1], text)
	}

	var visit func(b *Block, page int)
	visit = func(b *Block, page int) {
		if len(out) >= limit {
			return
		}
		if b.Type == Heading {
			setHeading(b.Level, b.Text)
		}
		if d.matches(b, page, typeSet, pageFrom, pageTo, contains, headFilter, headings, sel) {
			path := append([]string(nil), headings...)
			out = append(out, QueryMatch{
				BlockID: b.ID, Type: b.Type, Page: page, BBox: b.BBox,
				Confidence: b.Confidence, HeadingPath: path, Text: b.Text,
			})
		}
		for _, c := range b.Children {
			visit(c, page)
		}
	}

	for _, p := range d.Pages {
		for _, b := range p.Blocks {
			visit(b, p.Number)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func (d *Document) matches(b *Block, page int, typeSet map[BlockType]bool, pageFrom, pageTo int, contains, headFilter string, headings []string, sel Selector) bool {
	if len(typeSet) > 0 && !typeSet[b.Type] {
		return false
	}
	if pageFrom > 0 && (page < pageFrom || page > pageTo) {
		return false
	}
	if sel.MinConfidence > 0 && b.Confidence < sel.MinConfidence {
		return false
	}
	if sel.MaxConfidence > 0 && b.Confidence > sel.MaxConfidence {
		return false
	}
	if sel.HasBBox && b.BBox == nil {
		return false
	}
	if contains != "" && !strings.Contains(strings.ToLower(b.Text), contains) {
		return false
	}
	if headFilter != "" && !strings.Contains(strings.ToLower(strings.Join(headings, " > ")), headFilter) {
		return false
	}
	return true
}
