package ir

import (
	"regexp"
	"strconv"
	"strings"
)

// Edge is a resolved relationship between two blocks — the symbol table of the
// document graph.
type Edge struct {
	From string `json:"from"` // source block id
	To   string `json:"to"`   // target block id
	Type string `json:"type"` // "reference" | "caption"
}

// refRe matches in-text references like "Figure 3", "Fig. 2", "Table 10".
var refRe = regexp.MustCompile(`(?i)\b(figure|fig\.?|table)\s+(\d{1,3})\b`)

// buildEdges resolves cross-references deterministically: "Figure N"/"Table N"
// mentions to the Nth figure/table, and caption blocks to the nearest
// figure/table. It never guesses beyond an exact ordinal or adjacency match.
func (d *Document) buildEdges() []Edge {
	// Number figures (images) and tables in reading order.
	type ref struct {
		id   string
		kind string // "figure" | "table"
	}
	var order []ref
	var figures, tables []string
	d.walk(func(b *Block, _ int) {
		switch b.Type {
		case Image:
			figures = append(figures, b.ID)
			order = append(order, ref{b.ID, "figure"})
		case Table:
			tables = append(tables, b.ID)
			order = append(order, ref{b.ID, "table"})
		}
	})

	var edges []Edge
	seen := map[string]bool{}
	add := func(from, to, typ string) {
		if from == "" || to == "" || from == to {
			return
		}
		k := from + "\x00" + to + "\x00" + typ
		if seen[k] {
			return
		}
		seen[k] = true
		edges = append(edges, Edge{From: from, To: to, Type: typ})
	}

	// "Figure N" / "Table N" mentions -> the Nth figure/table.
	d.walk(func(b *Block, _ int) {
		if b.Text == "" {
			return
		}
		for _, m := range refRe.FindAllStringSubmatch(b.Text, -1) {
			n, err := strconv.Atoi(m[2])
			if err != nil || n < 1 {
				continue
			}
			target := ""
			if strings.HasPrefix(strings.ToLower(m[1]), "t") {
				if n <= len(tables) {
					target = tables[n-1]
				}
			} else if n <= len(figures) {
				target = figures[n-1]
			}
			add(b.ID, target, "reference")
		}
	})

	// Caption blocks -> the physically nearest figure/table OF THE MATCHING KIND
	// on the same page and column. A caption sits directly above or below its
	// figure/table, so vertical proximity within the same horizontal band is the
	// reliable signal (reading-order distance is not — many small blocks can sit
	// between a figure and its caption). Kind-matching means an unrecoverable
	// vector figure never mislinks its "Figure N" caption to a nearby table.
	captionTargets := map[string]string{}
	type placed struct {
		b    *Block
		page int
	}
	var seq []placed
	d.walk(func(b *Block, page int) { seq = append(seq, placed{b, page}) })
	for _, cp := range seq {
		b := cp.b
		if b.Type != Caption {
			continue
		}
		kind := captionKind(b.Text)
		best, bestGap := "", captionMaxGap
		for _, op := range seq {
			o := op.b
			if o.ID == b.ID || op.page != cp.page {
				continue
			}
			match := (o.Type == Table && (kind == "table" || kind == "")) ||
				(o.Type == Image && (kind == "figure" || kind == ""))
			if !match {
				continue
			}
			if g := columnarGap(b.BBox, o.BBox); g < bestGap {
				best, bestGap = o.ID, g
			}
		}
		if best != "" {
			captionTargets[b.ID] = best
		}
	}
	for from, to := range captionTargets {
		add(from, to, "caption")
	}
	return edges
}

// captionMaxGap bounds the vertical space (points) between a caption and the
// figure/table it binds to.
const captionMaxGap = 170.0

// columnarGap returns the vertical gap between two boxes when they overlap
// horizontally (same column); otherwise a large value so cross-column pairs
// never bind. Overlapping boxes report 0.
func columnarGap(a, b *BBox) float64 {
	if a == nil || b == nil {
		return 1e9
	}
	if a.X > b.X+b.W || b.X > a.X+a.W {
		return 1e9 // different columns
	}
	switch {
	case a.Y >= b.Y+b.H:
		return a.Y - (b.Y + b.H)
	case b.Y >= a.Y+a.H:
		return b.Y - (a.Y + a.H)
	default:
		return 0
	}
}

// captionKind classifies a caption by its leading label word.
func captionKind(text string) string {
	t := strings.ToLower(strings.TrimSpace(text))
	switch {
	case strings.HasPrefix(t, "table") || strings.HasPrefix(t, "tbl"):
		return "table"
	case strings.HasPrefix(t, "figure") || strings.HasPrefix(t, "fig") ||
		strings.HasPrefix(t, "chart") || strings.HasPrefix(t, "diagram") ||
		strings.HasPrefix(t, "exhibit") || strings.HasPrefix(t, "scheme") ||
		strings.HasPrefix(t, "plate"):
		return "figure"
	}
	return ""
}
