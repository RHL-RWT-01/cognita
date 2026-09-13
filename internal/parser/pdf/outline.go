package pdf

import "github.com/cognita/cognita/internal/primitive"

// Outline (bookmarks) and link-annotation extraction. A PDF's /Outlines tree is
// the author's own table of contents; /Link annotations are its hyperlinks
// (external URIs and internal page jumps). Both point at destinations that
// reference page objects, so we first index every page by its object ref, then
// resolve destinations against that index.

const (
	maxOutlineDepth = 32
	maxOutlineItems = 5000
	maxLinks        = 5000
)

// pageRefIndex maps each page's object reference to its 1-based page number.
func pageRefIndex(pages []*page) map[Ref]int {
	idx := make(map[Ref]int, len(pages))
	for i, p := range pages {
		if p.ref != (Ref{}) {
			idx[p.ref] = i + 1
		}
	}
	return idx
}

// namedDests collects named destinations from both the legacy catalog /Dests
// dictionary and the /Names /Dests name tree, keyed by destination name.
func (d *document) namedDests(catalog Dict) map[string]Object {
	out := map[string]Object{}
	if dests, ok := catalog.dict(d, "Dests"); ok {
		for k, v := range dests {
			out[string(k)] = v
		}
	}
	if names, ok := catalog.dict(d, "Names"); ok {
		if tree, ok := names.dict(d, "Dests"); ok {
			d.collectNameTree(tree, out, 0)
		}
	}
	return out
}

func (d *document) collectNameTree(node Dict, out map[string]Object, depth int) {
	if depth > 64 || len(out) > 100_000 {
		return
	}
	if arr, ok := node.array(d, "Names"); ok {
		for i := 0; i+1 < len(arr); i += 2 {
			if key, ok := d.resolve(arr[i]).(String); ok {
				out[string(key)] = arr[i+1]
			}
		}
	}
	if kids, ok := node.array(d, "Kids"); ok {
		for _, kid := range kids {
			if kd, ok := d.resolve(kid).(Dict); ok {
				d.collectNameTree(kd, out, depth+1)
			}
		}
	}
}

// resolveDest turns a destination object (explicit array, dict with /D, or a
// named reference) into a 1-based page number, or 0 when it does not resolve.
func (d *document) resolveDest(dest Object, refIndex map[Ref]int, named map[string]Object, depth int) int {
	if depth > 8 || dest == nil {
		return 0
	}
	switch v := dest.(type) {
	case Ref:
		// A destination may be an indirect reference to any of these forms.
		return d.resolveDest(d.resolve(v), refIndex, named, depth+1)
	case Name:
		return d.resolveDest(named[string(v)], refIndex, named, depth+1)
	case String:
		return d.resolveDest(named[string(v)], refIndex, named, depth+1)
	case Dict:
		if dd, ok := v["D"]; ok {
			return d.resolveDest(dd, refIndex, named, depth+1)
		}
	case Array:
		if len(v) == 0 {
			return 0
		}
		switch first := v[0].(type) {
		case Ref:
			return refIndex[first]
		case int64:
			if int(first) >= 0 { // explicit 0-based page index (rare, remote-style)
				return int(first) + 1
			}
		}
	}
	return 0
}

// destOfItem returns the destination object of an outline item or link annot:
// /Dest directly, or the /D of a /GoTo action in /A.
func (d *document) destOfItem(item Dict) Object {
	if dest, ok := item["Dest"]; ok {
		return dest
	}
	if a, ok := item.dict(d, "A"); ok {
		if s, _ := a.name(d, "S"); s == "GoTo" {
			return a["D"]
		}
	}
	return nil
}

// bookmarks walks the /Outlines tree into a primitive bookmark forest.
func (d *document) bookmarks(catalog Dict, refIndex map[Ref]int, named map[string]Object) []primitive.Bookmark {
	outlines, ok := catalog.dict(d, "Outlines")
	if !ok {
		return nil
	}
	count := 0
	visited := map[Ref]bool{}
	return d.outlineSiblings(outlines["First"], refIndex, named, visited, &count, 0)
}

func (d *document) outlineSiblings(first Object, refIndex map[Ref]int, named map[string]Object, visited map[Ref]bool, count *int, depth int) []primitive.Bookmark {
	if depth > maxOutlineDepth {
		return nil
	}
	var out []primitive.Bookmark
	cur := first
	for cur != nil && *count < maxOutlineItems {
		ref, isRef := cur.(Ref)
		if isRef {
			if visited[ref] {
				break // cycle guard
			}
			visited[ref] = true
		}
		item, ok := d.resolve(cur).(Dict)
		if !ok {
			break
		}
		*count++
		bm := primitive.Bookmark{}
		if title, ok := item.str(d, "Title"); ok {
			bm.Title = pdfTextString(title)
		}
		bm.Page = d.resolveDest(d.destOfItem(item), refIndex, named, 0)
		bm.Children = d.outlineSiblings(item["First"], refIndex, named, visited, count, depth+1)
		if bm.Title != "" || bm.Page != 0 || len(bm.Children) > 0 {
			out = append(out, bm)
		}
		cur = item["Next"]
	}
	return out
}

// pageLinks extracts /Link annotations for one page as primitive links, with
// rects converted to the top-left-origin point space.
func (d *document) pageLinks(p *page, refIndex map[Ref]int, named map[string]Object) []primitive.Link {
	arr, ok := p.dict.array(d, "Annots")
	if !ok {
		return nil
	}
	var out []primitive.Link
	for _, a := range arr {
		if len(out) >= maxLinks {
			break
		}
		ad, ok := d.resolve(a).(Dict)
		if !ok {
			continue
		}
		if sub, _ := ad.name(d, "Subtype"); sub != "Link" {
			continue
		}
		rect, ok := ad.array(d, "Rect")
		if !ok || len(rect) != 4 {
			continue
		}
		x0, _ := toFloat(d.resolve(rect[0]))
		y0, _ := toFloat(d.resolve(rect[1]))
		x1, _ := toFloat(d.resolve(rect[2]))
		y1, _ := toFloat(d.resolve(rect[3]))
		if x0 > x1 {
			x0, x1 = x1, x0
		}
		if y0 > y1 {
			y0, y1 = y1, y0
		}
		mb := p.mediaBox
		link := primitive.Link{
			X: x0 - mb[0],
			Y: mb[3] - y1, // flip to top-left origin
			W: x1 - x0,
			H: y1 - y0,
		}

		// External URI action, or an internal GoTo destination.
		if act, ok := ad.dict(d, "A"); ok {
			if s, _ := act.name(d, "S"); s == "URI" {
				if uri, ok := act.str(d, "URI"); ok {
					link.URI = string(uri)
				}
			}
		}
		if link.URI == "" {
			link.Page = d.resolveDest(d.destOfItem(ad), refIndex, named, 0)
		}
		if link.URI == "" && link.Page == 0 {
			continue // a link that points nowhere we can resolve
		}
		out = append(out, link)
	}
	return out
}
