package canonical

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"cognita/internal/ir"
)

// Assemble projects an analyzed ir.Document into the canonical Document. The
// input is expected to have been through ir.Analyze (so headings, outline and
// edges are populated). The projection is deterministic: element ids reuse the
// stable IR block ids, sections derive "sec-<headingBlockID>", and traversal
// follows the IR's reading order.
func Assemble(doc *ir.Document) *Document {
	a := &assembler{
		doc:         doc,
		out:         &Document{SchemaVersion: SchemaVersion, Metadata: doc.Metadata},
		blockAsset:  map[string]string{},
		elemSet:     map[string]bool{},
		regions:     map[string]*Element{},
		pageRegions: map[int][]string{},
	}
	a.out.Document = DocInfo{
		ID:         doc.ID,
		Title:      doc.Metadata.Title,
		SourceType: string(doc.SourceFormat),
		PageCount:  len(doc.Pages),
	}
	a.buildAssets()
	a.walk()
	a.relationships()
	a.hashElements()
	return a.out
}

type assembler struct {
	doc        *ir.Document
	out        *Document
	blockAsset map[string]string // IR block id -> asset id
	elemSet    map[string]bool   // element ids that exist (for edge guarding)
	reading    []*Element        // content elements in reading order (for prev/next)
	byID       map[string]*Element
	regions     map[string]*Element // region id -> region element
	regionOrder []string            // region ids in creation order
	pageRegions map[int][]string    // page number -> region ids on it
}

// buildAssets projects every page image into a deduplicated asset, keyed by the
// image's already-deterministic id, and records which block places it.
func (a *assembler) buildAssets() {
	for _, p := range a.doc.Pages {
		for _, img := range p.Images {
			as := &Asset{
				ID: img.ID, Type: "image", Page: p.Number,
				MIME: img.MIME, Width: img.Width, Height: img.Height,
				BBox: img.BBox, Data: img.Data,
			}
			a.out.Assets = append(a.out.Assets, as)
			if img.BlockID != "" {
				a.blockAsset[img.BlockID] = img.ID
			}
		}
	}
}

// walk traverses pages in order, building the section hierarchy from headings
// and emitting one flat element per top-level block, wiring parent/section,
// per-page reading order, and the prev/next chain.
func (a *assembler) walk() {
	a.byID = map[string]*Element{}
	var stack []*Element // open sections, shallow -> deep

	closeTo := func(level int) {
		for len(stack) > 0 && stack[len(stack)-1].Level >= level {
			stack = stack[:len(stack)-1]
		}
	}
	add := func(e *Element) {
		a.out.Elements = append(a.out.Elements, e)
		a.byID[e.ID] = e
		a.elemSet[e.ID] = true
	}
	attach := func(e *Element) {
		if n := len(stack); n > 0 {
			sec := stack[n-1]
			e.ParentID = sec.ID
			e.SectionID = sec.ID
			sec.Children = append(sec.Children, e.ID)
		}
	}

	for _, p := range a.doc.Pages {
		page := &Page{ID: pageID(p.Number), Number: p.Number, Width: p.Width, Height: p.Height, Unit: p.Unit}
		for _, b := range p.Blocks {
			if b.Type == ir.Heading {
				closeTo(headingLevel(b))
				sec := &Element{
					ID: "sec-" + b.ID, Type: "section", Title: strings.TrimSpace(b.Text),
					Level: headingLevel(b), Page: p.Number,
				}
				if n := len(stack); n > 0 {
					parent := stack[n-1]
					sec.ParentID = parent.ID
					parent.Children = append(parent.Children, sec.ID)
				}
				add(sec)
				stack = append(stack, sec)

				// The heading itself is a grounded content element inside the section.
				h := a.elemFromBlock(b, p.Number)
				h.ParentID = sec.ID
				h.SectionID = sec.ID
				sec.Children = append(sec.Children, h.ID)
				add(h)
				a.regionOf(p.Number, b, h)
				page.Elements = append(page.Elements, h.ID)
				a.reading = append(a.reading, h)
				continue
			}

			e := a.elemFromBlock(b, p.Number)
			add(e)
			a.regionOf(p.Number, b, e)
			page.Elements = append(page.Elements, e.ID)
			if isFurniture(b.Type) {
				continue // furniture is physical only: no section, no reading flow
			}
			attach(e)
			a.reading = append(a.reading, e)
		}
		a.out.Pages = append(a.out.Pages, page)
	}

	// Emit the physical column/region elements and list them on their pages.
	for _, id := range a.regionOrder {
		a.out.Elements = append(a.out.Elements, a.regions[id])
		a.elemSet[id] = true
	}
	for _, p := range a.out.Pages {
		p.Regions = a.pageRegions[p.Number]
	}

	// prev/next over the reading flow.
	for i, e := range a.reading {
		if i > 0 {
			e.PrevID = a.reading[i-1].ID
		}
		if i+1 < len(a.reading) {
			e.NextID = a.reading[i+1].ID
		}
	}
}

// regionOf tags an element with the physical column it came from and grows that
// region element, creating it (and registering it on the page) on first use.
func (a *assembler) regionOf(page int, b *ir.Block, elem *Element) {
	idx, ok := b.Metadata["region"].(int)
	if !ok {
		return
	}
	id := "reg-" + pageID(page) + "-" + strconv.Itoa(idx)
	r := a.regions[id]
	if r == nil {
		r = &Element{ID: id, Type: "region", Page: page}
		a.regions[id] = r
		a.regionOrder = append(a.regionOrder, id)
		a.pageRegions[page] = append(a.pageRegions[page], id)
	}
	elem.RegionID = id
	r.Children = append(r.Children, elem.ID)
	r.BBox = unionBBox(r.BBox, elem.BBox)
}

// elemFromBlock projects one IR block into a content element.
func (a *assembler) elemFromBlock(b *ir.Block, page int) *Element {
	e := &Element{
		ID:     b.ID,
		Type:   elemType(b.Type),
		Page:   page,
		BBox:   b.BBox,
		Source: &Source{BlockIDs: []string{b.ID}},
		Text:   b.Text,
	}
	switch b.Type {
	case ir.Heading:
		e.Level = headingLevel(b)
		e.Text = strings.TrimSpace(b.Text)
	case ir.Table:
		e.Text = ""
		e.Table = a.table(b)
	case ir.List:
		e.Text = ""
		e.List = a.list(b)
		if ord, _ := b.Metadata["ordered"].(bool); ord {
			e.List.Ordered = true
		}
	case ir.Image:
		if id, ok := a.blockAsset[b.ID]; ok {
			e.AssetID = id
		} else if b.ImageRef != "" {
			e.AssetID = b.ImageRef
		}
		if b.ImageData != nil && b.ImageData.AltText != "" {
			e.Caption = b.ImageData.AltText
		}
	case ir.Footnote:
		if m, ok := b.Metadata["marker"].(string); ok {
			e.Marker = m
		}
	}
	return e
}

// table projects an IR table into a structured table with grounded cells.
func (a *assembler) table(b *ir.Block) *Table {
	t := &Table{}
	if b.TableData == nil {
		return t
	}
	t.HeaderRows = b.TableData.HeaderRows
	maxCols := 0
	for ri, row := range b.TableData.Rows {
		r := Row{ID: b.ID + "-r" + strconv.Itoa(ri)}
		col := 0
		for _, c := range row.Cells {
			cell := Cell{
				ID:      b.ID + "-r" + strconv.Itoa(ri) + "c" + strconv.Itoa(col),
				Text:    cellText(c),
				Row:     ri,
				Column:  col,
				RowSpan: spanOf(c.RowSpan),
				ColSpan: spanOf(c.ColSpan),
				BBox:    cellBBox(c),
				Source:  cellSource(c),
			}
			r.Cells = append(r.Cells, cell)
			step := c.ColSpan
			if step < 1 {
				step = 1
			}
			col += step
		}
		if col > maxCols {
			maxCols = col
		}
		t.Rows = append(t.Rows, r)
	}
	// Columns: ids for every column, names from the first header row when present.
	for i := 0; i < maxCols; i++ {
		t.Columns = append(t.Columns, Column{ID: "col-" + strconv.Itoa(i)})
	}
	if t.HeaderRows > 0 && len(b.TableData.Rows) > 0 {
		col := 0
		for _, c := range b.TableData.Rows[0].Cells {
			if col < len(t.Columns) {
				t.Columns[col].Name = cellText(c)
			}
			step := c.ColSpan
			if step < 1 {
				step = 1
			}
			col += step
		}
	}
	return t
}

// list projects an IR list block (List -> ListItem children, nested Lists) into
// a structured list.
func (a *assembler) list(b *ir.Block) *List {
	l := &List{}
	for _, item := range b.Children {
		if item.Type != ir.ListItem {
			continue
		}
		l.Items = append(l.Items, a.listItem(item))
	}
	return l
}

func (a *assembler) listItem(b *ir.Block) ListItem {
	it := ListItem{Text: b.Text, Source: &Source{BlockIDs: []string{b.ID}}}
	for _, c := range b.Children {
		if c.Type == ir.List {
			for _, sub := range c.Children {
				if sub.Type == ir.ListItem {
					it.Children = append(it.Children, a.listItem(sub))
				}
			}
		}
	}
	return it
}

// relationships derives explicit typed edges: section containment plus the IR's
// resolved caption and reference edges.
func (a *assembler) relationships() {
	for _, e := range a.out.Elements {
		if e.Type != "section" {
			continue
		}
		for _, child := range e.Children {
			// Semantic containment, plus its inverse for convenient traversal.
			a.out.Relationships = append(a.out.Relationships,
				Relationship{Source: e.ID, Target: child, Type: "contains"},
				Relationship{Source: child, Target: e.ID, Type: "part_of"})
		}
	}
	// Reading-order adjacency as explicit edges (mirrors prev/next on elements).
	for i := 1; i < len(a.reading); i++ {
		a.out.Relationships = append(a.out.Relationships,
			Relationship{Source: a.reading[i].ID, Target: a.reading[i-1].ID, Type: "follows"})
	}
	for _, ed := range a.doc.Edges {
		if !a.elemSet[ed.From] || !a.elemSet[ed.To] {
			continue
		}
		switch ed.Type {
		case "caption":
			// IR caption edge: From = caption block, To = figure/table block.
			a.out.Relationships = append(a.out.Relationships,
				Relationship{Source: ed.To, Target: ed.From, Type: "has_caption"},
				Relationship{Source: ed.From, Target: ed.To, Type: "caption_of"})
			if fig := a.byID[ed.To]; fig != nil && fig.Caption == "" {
				if cap := a.byID[ed.From]; cap != nil {
					fig.Caption = cap.Text
				}
			}
		case "reference":
			a.out.Relationships = append(a.out.Relationships,
				Relationship{Source: ed.From, Target: ed.To, Type: "references"})
		}
	}
}

// hashElements assigns a deterministic content hash to every element.
func (a *assembler) hashElements() {
	for _, e := range a.out.Elements {
		var sb strings.Builder
		sb.WriteString(e.Type)
		sb.WriteByte('\n')
		sb.WriteString(e.Text)
		if e.Table != nil {
			for _, r := range e.Table.Rows {
				for _, c := range r.Cells {
					sb.WriteString(c.Text)
					sb.WriteByte('\t')
				}
				sb.WriteByte('\n')
			}
		}
		if e.List != nil {
			writeListHash(&sb, e.List.Items)
		}
		sum := sha256.Sum256([]byte(sb.String()))
		e.ContentHash = hex.EncodeToString(sum[:8])
	}
}

func writeListHash(sb *strings.Builder, items []ListItem) {
	for _, it := range items {
		sb.WriteString(it.Text)
		sb.WriteByte('\n')
		writeListHash(sb, it.Children)
	}
}

// --- helpers ---------------------------------------------------------------

func pageID(n int) string {
	s := strconv.Itoa(n)
	for len(s) < 3 {
		s = "0" + s
	}
	return "page-" + s
}

func headingLevel(b *ir.Block) int {
	if b.Level < 1 {
		return 1
	}
	return b.Level
}

func spanOf(n int) int {
	if n > 1 {
		return n
	}
	return 0
}

func isFurniture(t ir.BlockType) bool {
	return t == ir.Header || t == ir.Footer || t == ir.PageNumber
}

func elemType(t ir.BlockType) string {
	switch t {
	case ir.Heading:
		return "heading"
	case ir.Paragraph:
		return "paragraph"
	case ir.Table:
		return "table"
	case ir.Image:
		return "figure"
	case ir.List:
		return "list"
	case ir.ListItem:
		return "list_item"
	case ir.Quote:
		return "quote"
	case ir.Code:
		return "code"
	case ir.Header:
		return "header"
	case ir.Footer:
		return "footer"
	case ir.Caption:
		return "caption"
	case ir.PageNumber:
		return "page_number"
	case ir.Footnote:
		return "footnote"
	default:
		return "unknown"
	}
}

func cellText(c *ir.TableCell) string {
	var parts []string
	for _, b := range c.Blocks {
		if t := strings.TrimSpace(b.PlainText()); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

func cellBBox(c *ir.TableCell) *ir.BBox {
	var bb *ir.BBox
	for _, b := range c.Blocks {
		bb = unionBBox(bb, b.BBox)
	}
	return bb
}

func cellSource(c *ir.TableCell) *Source {
	var ids []string
	for _, b := range c.Blocks {
		if b.ID != "" {
			ids = append(ids, b.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return &Source{BlockIDs: ids}
}

func unionBBox(a, b *ir.BBox) *ir.BBox {
	if b == nil {
		return a
	}
	if a == nil {
		cp := *b
		return &cp
	}
	right := max64(a.X+a.W, b.X+b.W)
	bottom := max64(a.Y+a.H, b.Y+b.H)
	x := min64(a.X, b.X)
	y := min64(a.Y, b.Y)
	return &ir.BBox{X: x, Y: y, W: right - x, H: bottom - y}
}

func min64(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func max64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
