// Package search implements deterministic full-text search across parsed
// documents. It scans the IR block tree — no embeddings, no external index —
// ranking blocks by how many query terms they contain and how often, weighted
// by block type, and returns block-level hits with citations and snippets so an
// AI application can ground an answer back to the exact source region.
package search

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cognita/cognita/internal/ir"
)

// Hit is one matching block, addressable by its ref for citation/locate.
type Hit struct {
	DocumentID    string       `json:"document_id"`
	DocumentTitle string       `json:"document_title,omitempty"`
	Ref           string       `json:"ref"`
	Type          ir.BlockType `json:"type"`
	Page          int          `json:"page"`
	HeadingPath   []string     `json:"heading_path,omitempty"`
	Snippet       string       `json:"snippet"`
	Score         float64      `json:"score"`
	Matches       int          `json:"matches"` // distinct query terms matched
}

// Options tunes a search.
type Options struct {
	// Limit caps the hits returned (default 20, hard cap 200).
	Limit int
	// SnippetChars is the approximate snippet window (default 240).
	SnippetChars int
}

// Query searches the documents for q and returns the top hits, most relevant
// first. Deterministic: identical inputs yield identical output.
func Query(docs []*ir.Document, q string, opts Options) []Hit {
	terms := tokenize(q)
	if len(terms) == 0 {
		return nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	window := opts.SnippetChars
	if window <= 0 {
		window = 240
	}

	var hits []Hit
	for _, d := range docs {
		if d == nil {
			continue
		}
		title := d.Metadata.Title
		if title == "" {
			title = d.ID
		}
		searchDoc(d, title, terms, window, &hits)
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if hits[i].DocumentID != hits[j].DocumentID {
			return hits[i].DocumentID < hits[j].DocumentID
		}
		return hits[i].Ref < hits[j].Ref
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func searchDoc(d *ir.Document, title string, terms []string, window int, out *[]Hit) {
	var headings []string
	setHeading := func(level int, text string) {
		if level < 1 {
			level = 1
		}
		if level > len(headings)+1 {
			level = len(headings) + 1
		}
		headings = append(headings[:level-1], text)
	}

	var visit func(b *ir.Block, page int)
	visit = func(b *ir.Block, page int) {
		if b.Type == ir.Heading {
			setHeading(b.Level, b.Text)
		}
		if text := b.Text; strings.TrimSpace(text) != "" {
			if h, ok := scoreBlock(text, terms, typeWeight(b.Type), window); ok {
				h.DocumentID = d.ID
				h.DocumentTitle = title
				h.Ref = b.ID
				h.Type = b.Type
				h.Page = pageOf(b, page)
				h.HeadingPath = append([]string(nil), headings...)
				*out = append(*out, h)
			}
		}
		for _, c := range b.Children {
			visit(c, page)
		}
		if b.TableData != nil {
			for _, row := range b.TableData.Rows {
				for _, cell := range row.Cells {
					for _, cb := range cell.Blocks {
						visit(cb, page)
					}
				}
			}
		}
	}
	for _, p := range d.Pages {
		for _, b := range p.Blocks {
			visit(b, p.Number)
		}
	}
}

func pageOf(b *ir.Block, page int) int {
	if b.Page > 0 {
		return b.Page
	}
	return page
}

// scoreBlock scores one block's text against the terms. ok is false when no
// term matches.
func scoreBlock(text string, terms []string, weight float64, window int) (Hit, bool) {
	lower := strings.ToLower(text)
	matched, occ := 0, 0
	for _, t := range terms {
		if c := strings.Count(lower, t); c > 0 {
			matched++
			occ += c
		}
	}
	if matched == 0 {
		return Hit{}, false
	}
	// Matching more distinct terms dominates; frequency and field weight refine.
	score := float64(matched)*100 + float64(occ)*weight
	return Hit{Score: score, Matches: matched, Snippet: snippet(text, lower, terms, window)}, true
}

func typeWeight(t ir.BlockType) float64 {
	switch t {
	case ir.Heading:
		return 3
	case ir.Caption:
		return 2
	case ir.Code, ir.Table:
		return 1.5
	default:
		return 1
	}
}

// snippet returns a window of text around the earliest term match, snapped to
// rune boundaries, with ellipses where it was cut.
func snippet(text, lower string, terms []string, window int) string {
	pos := -1
	for _, t := range terms {
		if i := strings.Index(lower, t); i >= 0 && (pos < 0 || i < pos) {
			pos = i
		}
	}
	if pos < 0 {
		pos = 0
	}
	start := pos - window/2
	if start < 0 {
		start = 0
	}
	end := start + window
	if end > len(text) {
		end = len(text)
		start = end - window
		if start < 0 {
			start = 0
		}
	}
	start = snapRune(text, start, +1)
	end = snapRune(text, end, -1)
	if end < start {
		end = start
	}
	snip := strings.TrimSpace(text[start:end])
	if start > 0 {
		snip = "…" + snip
	}
	if end < len(text) {
		snip = snip + "…"
	}
	return snip
}

// snapRune moves i to the nearest rune boundary in the given direction.
func snapRune(s string, i, dir int) int {
	if i <= 0 {
		return 0
	}
	if i >= len(s) {
		return len(s)
	}
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i += dir
	}
	return i
}

// tokenize lowercases the query and splits it into unique alphanumeric terms.
func tokenize(q string) []string {
	fields := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	seen := map[string]bool{}
	var out []string
	for _, f := range fields {
		if len(f) < 2 || seen[f] { // drop single chars and duplicates
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}
