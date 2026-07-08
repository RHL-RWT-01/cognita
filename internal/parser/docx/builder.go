package docx

import "github.com/cognita/cognita/internal/ir"

// listEntry is one not-yet-grouped list paragraph: consecutive entries are
// collected and turned into a (possibly nested) List block tree when a
// non-list block, a page break or the end of the body flushes them.
type listEntry struct {
	level   int  // 0-based nesting level (w:ilvl)
	ordered bool // numbered vs bullet
	item    *ir.Block
}

// builder accumulates blocks into pages, handling explicit page breaks and
// the grouping of consecutive list paragraphs. Inside table cells page
// splitting is disabled (splitPages false): a break cannot escape a cell.
type builder struct {
	splitPages   bool
	pages        []*ir.Page
	breakPending bool
	pending      []listEntry
}

func newBuilder(splitPages bool) *builder {
	return &builder{splitPages: splitPages, pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{}}}}
}

func (b *builder) cur() *ir.Page { return b.pages[len(b.pages)-1] }

// add appends a non-list block, flushing any pending list first.
func (b *builder) add(blk *ir.Block) {
	if blk == nil {
		return
	}
	b.flushList()
	b.emit(blk)
}

// addListItem queues a list paragraph for grouping.
func (b *builder) addListItem(e listEntry) {
	b.pending = append(b.pending, e)
}

// pageBreak records an explicit page break. The break is applied lazily so
// a break with no following content never creates an empty trailing page,
// and a break before the first block never creates an empty leading page.
func (b *builder) pageBreak() {
	if !b.splitPages {
		return
	}
	b.flushList()
	b.breakPending = true
}

// emit places a block on the current page, starting a new page first when
// a break is pending.
func (b *builder) emit(blk *ir.Block) {
	if b.breakPending {
		b.breakPending = false
		if len(b.cur().Blocks) > 0 {
			b.pages = append(b.pages, &ir.Page{Number: len(b.pages) + 1, Blocks: []*ir.Block{}})
		}
	}
	p := b.cur()
	p.Blocks = append(p.Blocks, blk)
}

// flushList groups the pending list entries into List blocks and emits
// them.
func (b *builder) flushList() {
	if len(b.pending) == 0 {
		return
	}
	entries := b.pending
	b.pending = nil
	for _, blk := range groupListEntries(entries, 0) {
		b.emit(blk)
	}
}

// finish flushes remaining state and returns the pages (always at least
// one, even for an empty body).
func (b *builder) finish() []*ir.Page {
	b.flushList()
	return b.pages
}

// groupListEntries turns a flat run of list entries into List blocks.
// Items at the current depth become ListItem children of a List block;
// deeper runs become nested List blocks attached to the preceding
// ListItem. A change of orderedness at the current depth starts a new
// sibling List.
func groupListEntries(entries []listEntry, depth int) []*ir.Block {
	var lists []*ir.Block
	var cur *ir.Block
	i := 0
	for i < len(entries) {
		e := entries[i]
		if e.level <= depth {
			if cur == nil || cur.Metadata["ordered"] != e.ordered {
				cur = &ir.Block{
					Type:     ir.List,
					Level:    depth,
					Metadata: map[string]any{"ordered": e.ordered},
				}
				lists = append(lists, cur)
			}
			e.item.Level = depth
			cur.Children = append(cur.Children, e.item)
			i++
			continue
		}
		// A run of deeper entries: group recursively and hang the result
		// off the last item at this depth.
		j := i
		for j < len(entries) && entries[j].level > depth {
			j++
		}
		nested := groupListEntries(entries[i:j], depth+1)
		if cur != nil && len(cur.Children) > 0 {
			last := cur.Children[len(cur.Children)-1]
			last.Children = append(last.Children, nested...)
		} else {
			// Malformed nesting (list starts deeper than its context):
			// promote the nested lists to this level.
			lists = append(lists, nested...)
		}
		i = j
	}
	return lists
}
