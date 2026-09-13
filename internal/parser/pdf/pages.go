package pdf

import (
	"fmt"
)

// page is one resolved page: its dictionary plus the attributes that may be
// inherited from ancestor /Pages nodes.
type page struct {
	dict      Dict
	resources Dict
	mediaBox  [4]float64
	rotate    int
	// ref is the page's indirect object reference, used to resolve outline and
	// link destinations that point at this page.
	ref Ref
}

// width and height in default user space, after /Rotate is applied.
func (p *page) size() (w, h float64) {
	w = p.mediaBox[2] - p.mediaBox[0]
	h = p.mediaBox[3] - p.mediaBox[1]
	if p.rotate == 90 || p.rotate == 270 {
		w, h = h, w
	}
	return w, h
}

// pages walks the page tree from the catalog, resolving inherited
// /Resources, /MediaBox and /Rotate. The walk is cycle-safe.
func (d *document) pages() ([]*page, error) {
	root, ok := d.resolve(d.trailer["Root"]).(Dict)
	if !ok {
		return nil, fmt.Errorf("pdf: missing document catalog")
	}
	tree, ok := root.dict(d, "Pages")
	if !ok {
		return nil, fmt.Errorf("pdf: catalog has no /Pages tree")
	}
	inherited := page{
		mediaBox: [4]float64{0, 0, 612, 792}, // Letter default for damaged files
	}
	var out []*page
	if err := d.walkPages(root["Pages"], tree, inherited, &out, 0); err != nil {
		return nil, err
	}
	return out, nil
}

const maxPageTreeDepth = 64
const maxPages = 100_000

func (d *document) walkPages(nodeRef Object, node Dict, inh page, out *[]*page, depth int) error {
	if depth > maxPageTreeDepth {
		return fmt.Errorf("pdf: page tree too deep (cycle?)")
	}
	if len(*out) > maxPages {
		return fmt.Errorf("pdf: page tree too large")
	}
	// Apply inheritable attributes present on this node.
	if res, ok := node.dict(d, "Resources"); ok {
		inh.resources = res
	}
	if mb, ok := node.array(d, "MediaBox"); ok && len(mb) == 4 {
		for i := 0; i < 4; i++ {
			if v, ok := toFloat(d.resolve(mb[i])); ok {
				inh.mediaBox[i] = v
			}
		}
		// Normalize so [0],[1] is the lower-left corner.
		if inh.mediaBox[0] > inh.mediaBox[2] {
			inh.mediaBox[0], inh.mediaBox[2] = inh.mediaBox[2], inh.mediaBox[0]
		}
		if inh.mediaBox[1] > inh.mediaBox[3] {
			inh.mediaBox[1], inh.mediaBox[3] = inh.mediaBox[3], inh.mediaBox[1]
		}
	}
	if r, ok := node.int(d, "Rotate"); ok {
		inh.rotate = ((int(r) % 360) + 360) % 360
	}

	nodeRefVal, _ := nodeRef.(Ref)
	typ, _ := node.name(d, "Type")
	if typ == "Page" {
		p := inh
		p.dict = node
		p.ref = nodeRefVal
		*out = append(*out, &p)
		return nil
	}
	kids, ok := node.array(d, "Kids")
	if !ok {
		// A malformed node with /Contents is probably a page.
		if node["Contents"] != nil {
			p := inh
			p.dict = node
			p.ref = nodeRefVal
			*out = append(*out, &p)
			return nil
		}
		return nil
	}
	for _, kid := range kids {
		kd, ok := d.resolve(kid).(Dict)
		if !ok {
			continue
		}
		if err := d.walkPages(kid, kd, inh, out, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// contents concatenates a page's content streams (decoded), joined with a
// newline as the spec requires treating them as one stream.
func (d *document) contents(p *page) ([]byte, error) {
	arr, ok := p.dict.array(d, "Contents")
	if !ok {
		return nil, nil
	}
	var out []byte
	for _, c := range arr {
		stm, ok := d.resolve(c).(*Stream)
		if !ok {
			continue
		}
		data, err := d.decodeStream(stm)
		if err != nil {
			return nil, err
		}
		if len(out) > 0 {
			out = append(out, '\n')
		}
		out = append(out, data...)
	}
	return out, nil
}
