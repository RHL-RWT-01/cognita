package docx

import (
	"fmt"
	"strconv"
)

// numRef is a paragraph's reference into numbering.xml: the w:numPr pair
// of numbering instance ID and 0-based indentation level.
type numRef struct {
	numID string
	ilvl  int
}

// parseNumRef reads a w:numPr element; nil in, nil out. A numPr without a
// numId is meaningless and also yields nil.
func parseNumRef(numPr *xmlNode) *numRef {
	if numPr == nil {
		return nil
	}
	ref := numRef{}
	if id := numPr.child("numId"); id != nil {
		ref.numID = id.attr("val")
	}
	if ref.numID == "" {
		return nil
	}
	if il := numPr.child("ilvl"); il != nil {
		if v, err := strconv.Atoi(il.attr("val")); err == nil && v >= 0 {
			ref.ilvl = v
		}
	}
	return &ref
}

// numbering resolves numId to abstractNumId to per-level number format from
// word/numbering.xml, so list paragraphs can be classified as bullet
// (numFmt "bullet") or numbered (anything else).
type numbering struct {
	numToAbstract map[string]string
	// abstract maps abstractNumId to ilvl to numFmt.
	abstract map[string]map[int]string
	// overrides maps numId to ilvl to numFmt for w:lvlOverride definitions.
	overrides map[string]map[int]string
}

// parseNumbering parses word/numbering.xml. A nil/empty part yields an
// empty, usable table.
func parseNumbering(data []byte) (*numbering, error) {
	n := &numbering{
		numToAbstract: map[string]string{},
		abstract:      map[string]map[int]string{},
		overrides:     map[string]map[int]string{},
	}
	if len(data) == 0 {
		return n, nil
	}
	root, err := parseXMLTree(data)
	if err != nil {
		return nil, fmt.Errorf("docx: parse word/numbering.xml: %w", err)
	}
	for _, abs := range root.childrenNamed("abstractNum") {
		id := abs.attr("abstractNumId")
		if id == "" {
			continue
		}
		levels := map[int]string{}
		for _, lvl := range abs.childrenNamed("lvl") {
			ilvl, fmtName, ok := levelFormat(lvl)
			if ok {
				levels[ilvl] = fmtName
			}
		}
		n.abstract[id] = levels
	}
	for _, num := range root.childrenNamed("num") {
		id := num.attr("numId")
		if id == "" {
			continue
		}
		if a := num.child("abstractNumId"); a != nil {
			n.numToAbstract[id] = a.attr("val")
		}
		for _, ov := range num.childrenNamed("lvlOverride") {
			lvl := ov.child("lvl")
			if lvl == nil {
				continue
			}
			ilvl, fmtName, ok := levelFormat(lvl)
			if !ok {
				// The override level index may sit on lvlOverride itself.
				if v, err := strconv.Atoi(ov.attr("ilvl")); err == nil {
					ilvl, ok = v, fmtName != ""
				}
			}
			if ok {
				if n.overrides[id] == nil {
					n.overrides[id] = map[int]string{}
				}
				n.overrides[id][ilvl] = fmtName
			}
		}
	}
	return n, nil
}

// levelFormat extracts (ilvl, numFmt) from a w:lvl element.
func levelFormat(lvl *xmlNode) (int, string, bool) {
	ilvl, err := strconv.Atoi(lvl.attr("ilvl"))
	if err != nil || ilvl < 0 {
		return 0, "", false
	}
	f := lvl.child("numFmt")
	if f == nil {
		return ilvl, "", false
	}
	return ilvl, f.attr("val"), true
}

// isOrdered reports whether the list level referenced by (numID, ilvl) is
// a numbered list. Unknown references default to false (bullet): a
// paragraph carrying w:numPr is a list even when numbering.xml is absent
// or incomplete, and a bullet is the safer rendering.
func (n *numbering) isOrdered(numID string, ilvl int) bool {
	if f, ok := n.overrides[numID][ilvl]; ok {
		return orderedFormat(f)
	}
	abs, ok := n.numToAbstract[numID]
	if !ok {
		return false
	}
	f, ok := n.abstract[abs][ilvl]
	if !ok {
		return false
	}
	return orderedFormat(f)
}

// orderedFormat classifies a w:numFmt value: "bullet" (and "none") are
// unordered; every other format (decimal, lowerRoman, upperLetter, ...)
// is ordered.
func orderedFormat(f string) bool {
	switch f {
	case "bullet", "none", "":
		return false
	default:
		return true
	}
}
