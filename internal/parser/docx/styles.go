package docx

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/cognita/cognita/internal/ir"
)

// runProps is a tri-state set of character properties: nil means "not
// specified here, inherit", so direct formatting can be merged over
// style-inherited formatting without losing explicit "off" toggles
// (e.g. w:b w:val="0" inside a bold style).
type runProps struct {
	bold          *bool
	italic        *bool
	underline     *bool
	strikethrough *bool
}

// mergedOver returns p applied on top of base: every property p specifies
// wins, everything else falls through to base.
func (p runProps) mergedOver(base runProps) runProps {
	out := base
	if p.bold != nil {
		out.bold = p.bold
	}
	if p.italic != nil {
		out.italic = p.italic
	}
	if p.underline != nil {
		out.underline = p.underline
	}
	if p.strikethrough != nil {
		out.strikethrough = p.strikethrough
	}
	return out
}

// irStyle converts the resolved properties to an ir.Style, or nil when no
// property is effectively on (plain text carries no style object).
func (p runProps) irStyle() *ir.Style {
	st := ir.Style{
		Bold:          p.bold != nil && *p.bold,
		Italic:        p.italic != nil && *p.italic,
		Underline:     p.underline != nil && *p.underline,
		Strikethrough: p.strikethrough != nil && *p.strikethrough,
	}
	if st == (ir.Style{}) {
		return nil
	}
	return &st
}

// parseRunProps reads a w:rPr element into runProps.
func parseRunProps(rPr *xmlNode) runProps {
	var p runProps
	if rPr == nil {
		return p
	}
	for _, c := range rPr.children {
		switch c.name.Local {
		case "b":
			p.bold = boolPtr(onOff(c.attr("val")))
		case "i":
			p.italic = boolPtr(onOff(c.attr("val")))
		case "u":
			// w:u carries an underline style, not an on/off value.
			p.underline = boolPtr(c.attr("val") != "none")
		case "strike", "dstrike":
			p.strikethrough = boolPtr(onOff(c.attr("val")))
		}
	}
	return p
}

func boolPtr(b bool) *bool { return &b }

// styleDef is one w:style from word/styles.xml.
type styleDef struct {
	id      string
	typ     string // "paragraph", "character", ...
	basedOn string
	props   runProps // the style's own w:rPr
	outline *int     // pPr/w:outlineLvl, if present
	num     *numRef  // pPr/w:numPr, if present
}

// styleSheet indexes the styles of a document and resolves inheritance
// along w:basedOn chains (with cycle protection).
type styleSheet struct {
	byID map[string]*styleDef
}

// parseStyles parses word/styles.xml. A nil/empty part yields an empty,
// usable sheet.
func parseStyles(data []byte) (*styleSheet, error) {
	ss := &styleSheet{byID: map[string]*styleDef{}}
	if len(data) == 0 {
		return ss, nil
	}
	root, err := parseXMLTree(data)
	if err != nil {
		return nil, fmt.Errorf("docx: parse word/styles.xml: %w", err)
	}
	for _, st := range root.childrenNamed("style") {
		id := st.attr("styleId")
		if id == "" {
			continue
		}
		def := &styleDef{id: id, typ: st.attr("type")}
		if b := st.child("basedOn"); b != nil {
			def.basedOn = b.attr("val")
		}
		def.props = parseRunProps(st.child("rPr"))
		if pPr := st.child("pPr"); pPr != nil {
			if o := pPr.child("outlineLvl"); o != nil {
				if v, err := strconv.Atoi(o.attr("val")); err == nil {
					def.outline = &v
				}
			}
			def.num = parseNumRef(pPr.child("numPr"))
		}
		ss.byID[id] = def
	}
	return ss, nil
}

// chain returns the style and its ancestors, derived-first, following
// basedOn links. Cycles and unknown references terminate the walk.
func (s *styleSheet) chain(id string) []*styleDef {
	var out []*styleDef
	seen := map[string]bool{}
	for id != "" && !seen[id] {
		seen[id] = true
		def := s.byID[id]
		if def == nil {
			break
		}
		out = append(out, def)
		id = def.basedOn
	}
	return out
}

// runPropsFor resolves the effective character properties of a style by
// applying each style in the basedOn chain base-first.
func (s *styleSheet) runPropsFor(id string) runProps {
	ch := s.chain(id)
	var p runProps
	for i := len(ch) - 1; i >= 0; i-- {
		p = ch[i].props.mergedOver(p)
	}
	return p
}

// outlineFor returns the nearest w:outlineLvl along the basedOn chain.
func (s *styleSheet) outlineFor(id string) *int {
	for _, d := range s.chain(id) {
		if d.outline != nil {
			return d.outline
		}
	}
	return nil
}

// numRefFor returns the nearest w:numPr along the basedOn chain.
func (s *styleSheet) numRefFor(id string) *numRef {
	for _, d := range s.chain(id) {
		if d.num != nil {
			return d.num
		}
	}
	return nil
}

var (
	headingStyleRe = regexp.MustCompile(`(?i)^heading([1-9])$`)
	titleStyleRe   = regexp.MustCompile(`(?i)^title$`)
)

// headingLevel reports the heading level (1-9) implied by a paragraph
// style ID, walking the basedOn chain so custom styles derived from
// Heading1..Heading9 or Title are still detected. The given ID is matched
// even when it has no definition in styles.xml. Returns 0 for non-heading
// styles.
func (s *styleSheet) headingLevel(id string) int {
	seen := map[string]bool{}
	for id != "" && !seen[id] {
		seen[id] = true
		if m := headingStyleRe.FindStringSubmatch(id); m != nil {
			n, err := strconv.Atoi(m[1])
			if err == nil {
				return n
			}
		}
		if titleStyleRe.MatchString(id) {
			return 1
		}
		def := s.byID[id]
		if def == nil {
			break
		}
		id = def.basedOn
	}
	return 0
}
