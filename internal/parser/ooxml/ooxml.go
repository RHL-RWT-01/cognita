// Package ooxml provides the shared readers for Office Open XML containers
// (DOCX, XLSX, PPTX): the ZIP part reader, a generic ordered XML tree, and
// relationship and core-properties parsing. It depends only on the standard
// library.
package ooxml

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Container holds every part of an OOXML package keyed by its normalized
// archive path (no leading slash).
type Container map[string][]byte

// Read opens the ZIP package and loads every part into memory.
func Read(data []byte) (Container, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("ooxml: open container: %w", err)
	}
	parts := make(Container, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("ooxml: open part %q: %w", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("ooxml: read part %q: %w", f.Name, err)
		}
		parts[strings.TrimPrefix(f.Name, "/")] = b
	}
	return parts, nil
}

// Node is an element in a lightweight, order-preserving XML tree. OOXML
// relies on ordered mixed content that is awkward to model with struct
// unmarshalling, so every parser shares this representation.
type Node struct {
	Name     xml.Name
	Attrs    []xml.Attr
	Children []*Node
	// CharData is the character data directly inside this element, verbatim
	// (so xml:space="preserve" is honored).
	CharData string
}

// Parse decodes an XML document into a Node tree and returns the root.
func Parse(data []byte) (*Node, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	var root *Node
	var stack []*Node
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("ooxml: decode xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &Node{Name: t.Name, Attrs: append([]xml.Attr(nil), t.Attr...)}
			if len(stack) == 0 {
				if root != nil {
					return nil, fmt.Errorf("ooxml: multiple root elements")
				}
				root = n
			} else {
				p := stack[len(stack)-1]
				p.Children = append(p.Children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, fmt.Errorf("ooxml: unbalanced end element %q", t.Name.Local)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].CharData += string(t)
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("ooxml: no root element")
	}
	if len(stack) != 0 {
		return nil, fmt.Errorf("ooxml: unclosed element %q", stack[len(stack)-1].Name.Local)
	}
	return root, nil
}

// Local returns the element's local (namespace-stripped) name.
func (n *Node) Local() string {
	if n == nil {
		return ""
	}
	return n.Name.Local
}

// Attr returns the value of the first attribute with the given local name,
// ignoring namespace prefix.
func (n *Node) Attr(local string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// relNS is the OOXML relationships namespace that qualifies r:id, r:embed
// and similar attributes.
const relNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"

// RelAttr returns a relationship-namespace attribute (r:id, r:embed, ...).
// It resolves the namespaced attribute in preference to any same-named
// local attribute, which matters where both coexist on one element (a
// slide's id="256" alongside r:id="rId1").
func (n *Node) RelAttr(local string) string {
	if n == nil {
		return ""
	}
	var plain string
	plainCount := 0
	for _, a := range n.Attrs {
		if a.Name.Local != local {
			continue
		}
		if a.Name.Space == relNS {
			return a.Value
		}
		plain = a.Value
		plainCount++
	}
	if plainCount == 1 {
		return plain
	}
	return ""
}

// Child returns the first direct child element with the given local name.
func (n *Node) Child(local string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name.Local == local {
			return c
		}
	}
	return nil
}

// Elements returns all direct children with the given local name, in order.
func (n *Node) Elements(local string) []*Node {
	if n == nil {
		return nil
	}
	var out []*Node
	for _, c := range n.Children {
		if c.Name.Local == local {
			out = append(out, c)
		}
	}
	return out
}

// Find returns the first descendant (depth-first, document order) with the
// given local name.
func (n *Node) Find(local string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name.Local == local {
			return c
		}
		if d := c.Find(local); d != nil {
			return d
		}
	}
	return nil
}

// FindAll returns every descendant with the given local name, in document
// order, without descending into matches.
func (n *Node) FindAll(local string) []*Node {
	var out []*Node
	n.findAll(local, &out)
	return out
}

func (n *Node) findAll(local string, out *[]*Node) {
	if n == nil {
		return
	}
	for _, c := range n.Children {
		if c.Name.Local == local {
			*out = append(*out, c)
			continue
		}
		c.findAll(local, out)
	}
}

// InnerText returns the concatenated character data of this element and all
// its descendants, in document order.
func (n *Node) InnerText() string {
	if n == nil {
		return ""
	}
	var sb strings.Builder
	n.innerText(&sb)
	return sb.String()
}

func (n *Node) innerText(sb *strings.Builder) {
	sb.WriteString(n.CharData)
	for _, c := range n.Children {
		c.innerText(sb)
	}
}

// OnOff interprets an OOXML ST_OnOff value; an element present with no
// value attribute means "on".
func OnOff(val string) bool {
	switch val {
	case "0", "false", "off":
		return false
	default:
		return true
	}
}
