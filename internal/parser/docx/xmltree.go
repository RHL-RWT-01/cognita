package docx

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
)

// xmlNode is a lightweight in-memory XML element. WordprocessingML makes
// heavy use of ordered mixed content (a run's w:t, w:tab and w:br children
// must be processed in document order), which is awkward to express with
// struct unmarshalling; a generic tree keeps ordering exact and lets every
// part reuse one parser.
type xmlNode struct {
	name     xml.Name
	attrs    []xml.Attr
	children []*xmlNode
	// text is the concatenated character data that appears directly inside
	// this element (not inside descendants). Character data is preserved
	// verbatim, which also honours xml:space="preserve".
	text string
}

// parseXMLTree decodes an XML document into an xmlNode tree and returns
// the root element.
func parseXMLTree(data []byte) (*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var root *xmlNode
	var stack []*xmlNode
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xmlNode{name: t.Name, attrs: append([]xml.Attr(nil), t.Attr...)}
			if len(stack) == 0 {
				if root != nil {
					return nil, fmt.Errorf("decode xml: multiple root elements")
				}
				root = n
			} else {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, fmt.Errorf("decode xml: unbalanced end element %q", t.Name.Local)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("decode xml: no root element")
	}
	if len(stack) != 0 {
		return nil, fmt.Errorf("decode xml: unclosed element %q", stack[len(stack)-1].name.Local)
	}
	return root, nil
}

// attr returns the value of the first attribute whose local name matches,
// regardless of namespace prefix (WordprocessingML attribute local names
// are unambiguous in the elements this parser reads).
func (n *xmlNode) attr(local string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// child returns the first direct child element with the given local name.
func (n *xmlNode) child(local string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name.Local == local {
			return c
		}
	}
	return nil
}

// childrenNamed returns all direct children with the given local name,
// in document order.
func (n *xmlNode) childrenNamed(local string) []*xmlNode {
	if n == nil {
		return nil
	}
	var out []*xmlNode
	for _, c := range n.children {
		if c.name.Local == local {
			out = append(out, c)
		}
	}
	return out
}

// find returns the first descendant (depth-first, document order) with
// the given local name.
func (n *xmlNode) find(local string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name.Local == local {
			return c
		}
		if d := c.find(local); d != nil {
			return d
		}
	}
	return nil
}

// onOff interprets an OOXML on/off attribute value (ST_OnOff). An element
// present without a w:val attribute means "on".
func onOff(val string) bool {
	switch val {
	case "0", "false", "off":
		return false
	default:
		return true
	}
}
