package ir

import (
	"sort"
	"strings"
)

// Context packing is the IR compiler's "linker for LLMs": given a token budget,
// it deterministically selects the highest-value blocks of a document and emits
// them in reading order with citations attached — no embeddings, no model. The
// result is a coherent, grounded context window an AI application can feed to a
// model and cite back to the exact source region via each block's ref.

// ContextOptions tunes context packing.
type ContextOptions struct {
	// MaxTokens is the packing budget (approximate; ~4 chars/token). Default
	// 4000; capped at 1,000,000.
	MaxTokens int
	// Focus, when set, restricts eligible content to blocks matching the
	// selector (their heading breadcrumbs are still included for coherence).
	Focus *Selector
}

// ContextBlock is one selected block with its citation address.
type ContextBlock struct {
	Ref         string    `json:"ref"` // block ID — a citation resolvable via /locate
	Type        BlockType `json:"type"`
	Page        int       `json:"page"`
	HeadingPath []string  `json:"heading_path,omitempty"`
	Tokens      int       `json:"tokens"`
	Text        string    `json:"text"`
}

// ContextResult is a packed context window.
type ContextResult struct {
	MaxTokens  int            `json:"max_tokens"`
	UsedTokens int            `json:"used_tokens"`
	Truncated  bool           `json:"truncated"` // some eligible content did not fit
	BlockCount int            `json:"block_count"`
	Candidates int            `json:"candidates"` // eligible blocks considered
	Text       string         `json:"text"`       // assembled, model-ready
	Blocks     []ContextBlock `json:"blocks"`
}

// estimateTokens approximates token count as ~4 characters per token — the
// same heuristic the chunker uses, so budgets are consistent across the API.
func estimateTokens(s string) int {
	if s == "" {
		return 0
	}
	return (len(s) + 3) / 4
}

// contentPriority ranks block types for packing (lower = admitted first).
// Headings are handled separately (admitted as breadcrumbs), so they are not
// ranked here; furniture is never eligible.
func contentPriority(t BlockType) int {
	switch t {
	case Table, Code:
		return 0
	case Paragraph, Quote, ListItem, List:
		return 1
	case Caption:
		return 2
	default:
		return 3
	}
}

func isFurniture(t BlockType) bool {
	return t == Header || t == Footer || t == PageNumber
}

// packCandidate is an eligible block plus the context gathered while walking.
type packCandidate struct {
	block       *Block
	page        int
	order       int      // global reading-order index
	headingPath []string // heading breadcrumb text
	headingRefs []*Block // the heading blocks forming that breadcrumb
	tokens      int
}

// PackContext selects the highest-value blocks that fit the token budget and
// returns them in reading order with citations. Selection is greedy by block
// type priority then reading order (fully deterministic); each admitted block
// pulls in its heading breadcrumb so the window stays structurally coherent.
func (d *Document) PackContext(opts ContextOptions) ContextResult {
	budget := opts.MaxTokens
	if budget <= 0 {
		budget = 4000
	}
	if budget > 1_000_000 {
		budget = 1_000_000
	}

	// Build the focus predicate once (reuses the Selector matcher).
	var (
		typeSet             map[BlockType]bool
		pageFrom, pageTo    int
		contains, headFocus string
		focus               Selector
		hasFocus            bool
	)
	if opts.Focus != nil {
		hasFocus = true
		focus = *opts.Focus
		typeSet = map[BlockType]bool{}
		for _, t := range focus.Type {
			typeSet[t] = true
		}
		if len(focus.Page) == 1 {
			pageFrom, pageTo = focus.Page[0], focus.Page[0]
		} else if len(focus.Page) >= 2 {
			pageFrom, pageTo = focus.Page[0], focus.Page[1]
		}
		contains = strings.ToLower(focus.Contains)
		headFocus = strings.ToLower(focus.HeadingPath)
	}

	// Walk in reading order, tracking the active heading stack (both text and
	// the heading blocks themselves), and collect eligible candidates.
	var candidates []packCandidate
	var headTexts []string
	var headBlocks []*Block
	order := 0

	setHeading := func(level int, text string, b *Block) {
		if level < 1 {
			level = 1
		}
		if level > len(headTexts)+1 {
			level = len(headTexts) + 1
		}
		headTexts = append(headTexts[:level-1], text)
		headBlocks = append(headBlocks[:level-1], b)
	}

	var visit func(b *Block, page int)
	visit = func(b *Block, page int) {
		idx := order
		order++
		if b.Type == Heading {
			setHeading(b.Level, b.Text, b)
		}
		if b.Type != Heading && !isFurniture(b.Type) && strings.TrimSpace(b.Text) != "" {
			eligible := true
			if hasFocus {
				eligible = d.matches(b, page, typeSet, pageFrom, pageTo, contains, headFocus, headTexts, focus)
			}
			if eligible {
				candidates = append(candidates, packCandidate{
					block:       b,
					page:        page,
					order:       idx,
					headingPath: append([]string(nil), headTexts...),
					headingRefs: append([]*Block(nil), headBlocks...),
					tokens:      estimateTokens(b.Text),
				})
			}
		}
		for _, c := range b.Children {
			visit(c, page)
		}
	}
	for _, p := range d.Pages {
		for _, b := range p.Blocks {
			visit(b, p.Number)
		}
	}

	// Greedy admission: content-priority tier, then reading order.
	sortCandidates(candidates)

	admitted := map[string]*admittedBlock{}
	used := 0
	truncated := false

	admitHeadings := func(refs []*Block, page int) int {
		added := 0
		for _, h := range refs {
			if h == nil || admitted[h.ID] != nil {
				continue
			}
			cost := estimateTokens(h.Text)
			if used+added+cost > budget {
				return -1 // breadcrumb alone would blow the budget
			}
			added += cost
		}
		return added
	}

	for _, c := range candidates {
		if used >= budget {
			truncated = true
			break
		}
		headCost := admitHeadings(c.headingRefs, c.page)
		if headCost < 0 {
			truncated = true
			continue
		}
		if used+headCost+c.tokens > budget {
			truncated = true
			continue
		}
		// Commit the breadcrumb headings, then the block.
		for _, h := range c.headingRefs {
			if h != nil && admitted[h.ID] == nil {
				admitted[h.ID] = &admittedBlock{block: h, page: c.page, order: headingOrder(h, c)}
			}
		}
		admitted[c.block.ID] = &admittedBlock{block: c.block, page: c.page, order: c.order, headingPath: c.headingPath}
		used += headCost + c.tokens
	}

	// Last resort: nothing fit but content exists — include the top-priority
	// block truncated to the budget so the window is never empty.
	if len(admitted) == 0 && len(candidates) > 0 {
		c := candidates[0]
		maxChars := budget * 4
		text := c.block.Text
		if len(text) > maxChars {
			text = text[:maxChars]
		}
		return ContextResult{
			MaxTokens: budget, UsedTokens: estimateTokens(text), Truncated: true,
			BlockCount: 1, Candidates: len(candidates), Text: text,
			Blocks: []ContextBlock{{
				Ref: c.block.ID, Type: c.block.Type, Page: c.page,
				HeadingPath: c.headingPath, Tokens: estimateTokens(text), Text: text,
			}},
		}
	}

	return assembleContext(admitted, budget, used, truncated, len(candidates))
}

// admittedBlock is a block chosen for the context window.
type admittedBlock struct {
	block       *Block
	page        int
	order       int
	headingPath []string
}

// headingOrder returns a reading-order index for an admitted breadcrumb
// heading. Heading blocks precede the content that cites them, so their own
// order index (captured on the candidate's ancestor walk) is not directly
// available here; using the citing block's order minus a small epsilon by
// heading depth keeps them ahead of the content in the final sort.
func headingOrder(h *Block, c packCandidate) int {
	for i, hb := range c.headingRefs {
		if hb == h {
			// Space breadcrumb headings just before the content block.
			return c.order - (len(c.headingRefs) - i)
		}
	}
	return c.order
}

// assembleContext emits admitted blocks in reading order and builds the
// model-ready text.
func assembleContext(admitted map[string]*admittedBlock, budget, used int, truncated bool, candidates int) ContextResult {
	list := make([]*admittedBlock, 0, len(admitted))
	for _, a := range admitted {
		list = append(list, a)
	}
	// Reading order (order index); ties broken by block ID for determinism.
	sortAdmitted(list)

	res := ContextResult{
		MaxTokens: budget, UsedTokens: used, Truncated: truncated,
		BlockCount: len(list), Candidates: candidates,
		Blocks: make([]ContextBlock, 0, len(list)),
	}
	var sb strings.Builder
	for i, a := range list {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		if a.block.Type == Heading {
			lvl := a.block.Level
			if lvl < 1 {
				lvl = 1
			}
			if lvl > 6 {
				lvl = 6
			}
			sb.WriteString(strings.Repeat("#", lvl))
			sb.WriteByte(' ')
		}
		sb.WriteString(a.block.Text)
		res.Blocks = append(res.Blocks, ContextBlock{
			Ref: a.block.ID, Type: a.block.Type, Page: a.page,
			HeadingPath: a.headingPath, Tokens: estimateTokens(a.block.Text), Text: a.block.Text,
		})
	}
	res.Text = sb.String()
	return res
}

func sortCandidates(cs []packCandidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		pi, pj := contentPriority(cs[i].block.Type), contentPriority(cs[j].block.Type)
		if pi != pj {
			return pi < pj
		}
		return cs[i].order < cs[j].order
	})
}

func sortAdmitted(as []*admittedBlock) {
	sort.SliceStable(as, func(i, j int) bool {
		if as[i].order != as[j].order {
			return as[i].order < as[j].order
		}
		return as[i].block.ID < as[j].block.ID
	})
}
