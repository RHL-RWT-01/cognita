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

	// Caption blocks -> the nearest figure/table in reading order.
	captionTargets := map[string]string{}
	var seq []*Block
	d.walk(func(b *Block, _ int) { seq = append(seq, b) })
	for i, b := range seq {
		if b.Type != Caption {
			continue
		}
		// Prefer an immediately adjacent figure/table (next, then previous).
		if i+1 < len(seq) && (seq[i+1].Type == Image || seq[i+1].Type == Table) {
			captionTargets[b.ID] = seq[i+1].ID
		} else if i > 0 && (seq[i-1].Type == Image || seq[i-1].Type == Table) {
			captionTargets[b.ID] = seq[i-1].ID
		}
	}
	for from, to := range captionTargets {
		add(from, to, "caption")
	}
	return edges
}
