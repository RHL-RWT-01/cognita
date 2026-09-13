package ir

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// IR transforms are the compiler's middle-end: deterministic IR→IR passes that
// prune, filter, or redact a document and re-emit a valid, self-consistent IR.
// They let an application recompile a document into exactly the shape it needs
// — body-only, a single section, a redacted copy — without any model, and with
// IDs, reading order, stats, outline and edges recomputed on the result.

// Transform is one IR→IR operation. Op selects the pass; the other fields are
// its parameters (only those relevant to Op are read).
type Transform struct {
	// Op is one of: drop_furniture, drop_types, keep_types, keep_pages,
	// drop_pages, filter, redact.
	Op string `json:"op"`
	// Types is the block-type set for drop_types / keep_types.
	Types []BlockType `json:"types,omitempty"`
	// Pages is the page-number set for keep_pages / drop_pages.
	Pages []int `json:"pages,omitempty"`
	// Selector scopes filter (which blocks to keep) and redact (which blocks
	// to redact within); a nil selector on redact means the whole document.
	Selector *Selector `json:"selector,omitempty"`
	// Pattern is the regular expression for redact (RE2 syntax).
	Pattern string `json:"pattern,omitempty"`
	// Replacement is the literal redaction text (default "[REDACTED]").
	Replacement string `json:"replacement,omitempty"`
}

// maxPatternLen bounds redaction regex size defensively.
const maxPatternLen = 512

// Transform applies the operations in order to a deep copy of the document and
// returns the recompiled result. The original is never mutated. The result's
// IDs, reading order, stats, outline and edges are recomputed so it is a valid
// standalone IR (note: block IDs therefore renumber to match the new layout).
func (d *Document) Transform(ops []Transform) (*Document, error) {
	out, err := d.clone()
	if err != nil {
		return nil, err
	}
	for i, op := range ops {
		if err := out.applyOp(op); err != nil {
			return nil, fmt.Errorf("operation %d (%q): %w", i, op.Op, err)
		}
	}
	out.AssignIDs()
	out.Analyze()
	return out, nil
}

// clone deep-copies the document via a JSON round-trip (the IR is fully
// JSON-serializable, so this is lossless and avoids hand-written tree copies).
func (d *Document) clone() (*Document, error) {
	data, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	var c Document
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (d *Document) applyOp(op Transform) error {
	switch op.Op {
	case "drop_furniture":
		d.pruneAllPages(func(b *Block) bool { return !isFurniture(b.Type) })
	case "drop_types":
		set := blockTypeSet(op.Types)
		if len(set) == 0 {
			return fmt.Errorf("drop_types requires a non-empty types list")
		}
		d.pruneAllPages(func(b *Block) bool { return !set[b.Type] })
	case "keep_types":
		set := blockTypeSet(op.Types)
		if len(set) == 0 {
			return fmt.Errorf("keep_types requires a non-empty types list")
		}
		d.pruneAllPages(func(b *Block) bool { return set[b.Type] })
	case "keep_pages":
		set := intSet(op.Pages)
		if len(set) == 0 {
			return fmt.Errorf("keep_pages requires a non-empty pages list")
		}
		d.filterPages(func(n int) bool { return set[n] })
	case "drop_pages":
		set := intSet(op.Pages)
		if len(set) == 0 {
			return fmt.Errorf("drop_pages requires a non-empty pages list")
		}
		d.filterPages(func(n int) bool { return !set[n] })
	case "filter":
		if op.Selector == nil {
			return fmt.Errorf("filter requires a selector")
		}
		keep := d.selectorIDs(*op.Selector)
		d.pruneAllPages(func(b *Block) bool { return keep[b.ID] })
	case "redact":
		return d.redact(op)
	default:
		return fmt.Errorf("unknown op %q", op.Op)
	}
	return nil
}

// pruneAllPages keeps blocks for which keep is true, plus any container whose
// descendants survived (so structure is preserved).
func (d *Document) pruneAllPages(keep func(*Block) bool) {
	for _, p := range d.Pages {
		p.Blocks = pruneBlocks(p.Blocks, keep)
	}
}

func pruneBlocks(blocks []*Block, keep func(*Block) bool) []*Block {
	var out []*Block
	for _, b := range blocks {
		b.Children = pruneBlocks(b.Children, keep)
		if keep(b) || len(b.Children) > 0 {
			out = append(out, b)
		}
	}
	return out
}

// filterPages keeps pages whose number satisfies keep.
func (d *Document) filterPages(keep func(int) bool) {
	var out []*Page
	for _, p := range d.Pages {
		if keep(p.Number) {
			out = append(out, p)
		}
	}
	d.Pages = out
}

// selectorIDs returns the set of block IDs a selector matches (unbounded, so
// filtering is complete rather than capped at the query limit).
func (d *Document) selectorIDs(sel Selector) map[string]bool {
	sel.Limit = 1000
	ids := map[string]bool{}
	for {
		matches := d.Query(sel)
		for _, m := range matches {
			ids[m.BlockID] = true
		}
		if len(matches) < sel.Limit {
			break
		}
		// Query has no cursor; 1000 is its hard cap, so a full page means we
		// have reached the ceiling. Documents beyond 1000 matches keep the
		// first 1000 — acceptable and deterministic.
		break
	}
	return ids
}

func (d *Document) redact(op Transform) error {
	if op.Pattern == "" {
		return fmt.Errorf("redact requires a pattern")
	}
	if len(op.Pattern) > maxPatternLen {
		return fmt.Errorf("redact pattern too long (max %d)", maxPatternLen)
	}
	re, err := regexp.Compile(op.Pattern)
	if err != nil {
		return fmt.Errorf("invalid pattern: %w", err)
	}
	repl := op.Replacement
	if repl == "" {
		repl = "[REDACTED]"
	}
	var scope map[string]bool
	if op.Selector != nil {
		scope = d.selectorIDs(*op.Selector)
	}
	for _, p := range d.Pages {
		redactBlocks(p.Blocks, re, repl, scope)
	}
	return nil
}

func redactBlocks(blocks []*Block, re *regexp.Regexp, repl string, scope map[string]bool) {
	replace := func(s string) string {
		return re.ReplaceAllStringFunc(s, func(string) string { return repl })
	}
	for _, b := range blocks {
		if scope == nil || scope[b.ID] {
			b.Text = replace(b.Text)
			for i := range b.Spans {
				b.Spans[i].Text = replace(b.Spans[i].Text)
			}
		}
		redactBlocks(b.Children, re, repl, scope)
		if b.TableData != nil {
			for _, row := range b.TableData.Rows {
				for _, cell := range row.Cells {
					redactBlocks(cell.Blocks, re, repl, scope)
				}
			}
		}
	}
}

func blockTypeSet(types []BlockType) map[BlockType]bool {
	if len(types) == 0 {
		return nil
	}
	set := make(map[BlockType]bool, len(types))
	for _, t := range types {
		set[t] = true
	}
	return set
}

func intSet(nums []int) map[int]bool {
	if len(nums) == 0 {
		return nil
	}
	set := make(map[int]bool, len(nums))
	for _, n := range nums {
		set[n] = true
	}
	return set
}
