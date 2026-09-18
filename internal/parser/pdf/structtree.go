package pdf

import (
	"strconv"

	"cognita/internal/primitive"
)

// Tagged-PDF logical structure (/StructTreeRoot).
//
// A tagged PDF declares its logical structure as a tree of structure elements
// (StructElem), each with a role (/S: P, H1, Table, Figure, ...) and children
// that are either nested elements or marked-content references pointing at
// on-page content by (page, MCID). structTree walks that tree into a
// format-agnostic primitive.StructNode forest the layout engine can read as
// ground truth. Producer-specific roles are mapped through the root /RoleMap
// to the standard tag set. The walk is cycle-safe and bounded.

const (
	maxStructDepth = 50
	maxStructNodes = 500000
)

// structTree builds the document's logical structure tree from the catalog's
// /StructTreeRoot, or returns nil when the document is untagged.
func (d *document) structTree(catalog Dict, refIndex map[Ref]int) *primitive.StructNode {
	root, ok := catalog.dict(d, "StructTreeRoot")
	if !ok {
		return nil
	}
	w := &structWalk{doc: d, refIndex: refIndex, visited: map[Ref]bool{}}
	if rm, ok := root.dict(d, "RoleMap"); ok {
		w.roleMap = make(map[string]string, len(rm))
		for k, v := range rm {
			if n, ok := d.resolve(v).(Name); ok {
				w.roleMap[string(k)] = string(n)
			}
		}
	}
	node := &primitive.StructNode{Role: "Document"}
	w.walkK(node, root["K"], 0, 0)
	if len(node.Children) == 0 && len(node.MCIDs) == 0 {
		return nil
	}
	return node
}

type structWalk struct {
	doc      *document
	refIndex map[Ref]int
	roleMap  map[string]string
	visited  map[Ref]bool
	count    int
}

// walkK processes a /K value belonging to node: it may be a bare MCID (int), a
// marked-content or object reference (dict), a nested structure element (dict
// or ref), or an array of any of these. inheritPage is the page in force from
// the nearest ancestor /Pg.
func (w *structWalk) walkK(node *primitive.StructNode, k Object, inheritPage, depth int) {
	if depth > maxStructDepth || w.count > maxStructNodes {
		return
	}
	switch v := k.(type) {
	case nil:
		return
	case int64:
		w.attachMCID(node, int(v), inheritPage)
	case Array:
		for _, e := range v {
			w.walkK(node, e, inheritPage, depth)
		}
	case Ref:
		if w.visited[v] {
			return
		}
		w.visited[v] = true
		if kd, ok := w.doc.resolve(v).(Dict); ok {
			w.dictKid(node, kd, inheritPage, depth)
		}
	case Dict:
		w.dictKid(node, v, inheritPage, depth)
	}
}

// dictKid handles a /K entry that resolved to a dictionary: a marked-content
// reference (/MCR), an object reference (/OBJR, skipped — no placeable text),
// or a nested structure element.
func (w *structWalk) dictKid(parent *primitive.StructNode, kd Dict, inheritPage, depth int) {
	if kd == nil {
		return
	}
	switch t, _ := kd.name(w.doc, "Type"); t {
	case "MCR":
		if mc, ok := kd.int(w.doc, "MCID"); ok {
			w.attachMCID(parent, int(mc), w.pageOf(kd, inheritPage))
		}
		return
	case "OBJR":
		return
	}
	// A structure element.
	w.count++
	node := &primitive.StructNode{}
	s, _ := kd.name(w.doc, "S")
	node.Role = w.normRole(string(s))
	w.readAttrs(node, kd)
	w.walkK(node, kd["K"], w.pageOf(kd, inheritPage), depth+1)
	parent.Children = append(parent.Children, node)
}

// attachMCID records a marked-content id on node, keeping all of a node's own
// MCIDs on a single page; an MCID on a different page (a cross-page /MCR) is
// held on a synthetic transparent child so its page survives.
func (w *structWalk) attachMCID(node *primitive.StructNode, mcid, page int) {
	if node.Page == 0 || node.Page == page {
		node.Page = page
		node.MCIDs = append(node.MCIDs, mcid)
		return
	}
	node.Children = append(node.Children, &primitive.StructNode{Page: page, MCIDs: []int{mcid}})
}

// pageOf resolves a dictionary's /Pg to a 1-based page number, falling back to
// the inherited page. /Pg is always an indirect reference to a page object, so
// it is read raw (unresolved) to key the page index.
func (w *structWalk) pageOf(d Dict, inherit int) int {
	if r, ok := d["Pg"].(Ref); ok {
		if n := w.refIndex[r]; n != 0 {
			return n
		}
	}
	return inherit
}

// normRole maps a producer role name to the standard tag set through the
// document /RoleMap, following at most a few hops to avoid a mapping cycle.
func (w *structWalk) normRole(s string) string {
	for i := 0; i < 8 && s != ""; i++ {
		m, ok := w.roleMap[s]
		if !ok || m == s {
			break
		}
		s = m
	}
	return s
}

// readAttrs lifts the structure attributes that survive to the IR: /Alt and
// /ActualText (direct keys) and /ColSpan, /RowSpan from the /A attribute
// object(s).
func (w *structWalk) readAttrs(node *primitive.StructNode, d Dict) {
	set := func(k, v string) {
		if v == "" {
			return
		}
		if node.Attrs == nil {
			node.Attrs = map[string]string{}
		}
		node.Attrs[k] = v
	}
	if s, ok := d.str(w.doc, "Alt"); ok {
		set("Alt", pdfTextString(s))
	}
	if s, ok := d.str(w.doc, "ActualText"); ok {
		set("ActualText", pdfTextString(s))
	}
	w.readLayoutAttrs(node, d["A"], set)
}

// readLayoutAttrs pulls table span attributes from an /A value, which may be a
// single attribute dictionary, an indirect reference, or an array of
// attribute dictionaries (optionally interleaved with revision numbers).
func (w *structWalk) readLayoutAttrs(node *primitive.StructNode, a Object, set func(k, v string)) {
	switch v := a.(type) {
	case Ref:
		w.readLayoutAttrs(node, w.doc.resolve(v), set)
	case Array:
		for _, e := range v {
			w.readLayoutAttrs(node, e, set)
		}
	case Dict:
		if n, ok := v.int(w.doc, "ColSpan"); ok && n > 1 {
			set("ColSpan", strconv.Itoa(int(n)))
		}
		if n, ok := v.int(w.doc, "RowSpan"); ok && n > 1 {
			set("RowSpan", strconv.Itoa(int(n)))
		}
	}
}
