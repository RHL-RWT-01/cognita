// Package html implements Cognita's HTML parser.
//
// It uses a hand-written tolerant tokenizer and DOM builder (no third-party
// dependencies) that recovers document structure from real-world markup:
// headings, paragraphs, lists, tables, blockquotes, preformatted text,
// links, inline styling and images (including data: URIs). The DOM is
// converted directly into the IR, so no layout analysis is required.
package html

import (
	"context"
	"fmt"
	"strings"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
)

// Parser converts HTML bytes into the IR. It is stateless and safe for
// concurrent use.
type Parser struct{}

// New returns an HTML parser.
func New() parser.Parser { return &Parser{} }

// Format returns ir.FormatHTML.
func (*Parser) Format() ir.Format { return ir.FormatHTML }

// Parse tokenizes and structures an HTML document into a single-page IR.
func (*Parser) Parse(ctx context.Context, data []byte) (*parser.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("html: %w", err)
	}
	root := buildDOM(string(data))

	w := &walker{}
	w.walkBlocks(root.children)
	blocks := w.blocks
	if len(blocks) == 0 {
		blocks = []*ir.Block{{Type: ir.Paragraph}}
	}

	doc := &ir.Document{
		SourceFormat: ir.FormatHTML,
		Metadata:     ir.Metadata{Title: findTitle(root), PageCount: 1},
		Pages:        []*ir.Page{{Number: 1, Blocks: blocks}},
	}
	doc.AssignIDs()
	return &parser.Result{Document: doc}, nil
}

// node is a DOM node: an element (tag != "") or a text node (tag == "").
type node struct {
	tag      string
	attrs    map[string]string
	text     string
	children []*node
}

func (n *node) attr(k string) string {
	if n.attrs == nil {
		return ""
	}
	return n.attrs[k]
}

// voidElements never have children or end tags.
var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"param": true, "source": true, "track": true, "wbr": true,
}

// rawTextElements hold literal text until their matching end tag.
var rawTextElements = map[string]bool{"script": true, "style": true}

// blockLevel elements break inline flow.
var blockLevel = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"div": true, "dl": true, "dt": true, "dd": true, "fieldset": true,
	"figure": true, "figcaption": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true,
	"ol": true, "p": true, "pre": true, "section": true, "table": true,
	"tbody": true, "thead": true, "tfoot": true, "tr": true, "td": true,
	"th": true, "ul": true,
}

// buildDOM tokenizes the input and assembles a tolerant DOM tree.
func buildDOM(src string) *node {
	root := &node{tag: "#root", attrs: map[string]string{}}
	stack := []*node{root}
	top := func() *node { return stack[len(stack)-1] }

	tz := &tokenizer{src: src}
	for {
		tok, ok := tz.next()
		if !ok {
			break
		}
		switch tok.kind {
		case tokText:
			if tok.text != "" {
				top().children = append(top().children, &node{text: tok.text})
			}
		case tokStart:
			implicitClose(&stack, tok.name)
			el := &node{tag: tok.name, attrs: tok.attrs}
			top().children = append(top().children, el)
			if !voidElements[tok.name] && !tok.selfClose {
				stack = append(stack, el)
			}
		case tokEnd:
			for i := len(stack) - 1; i >= 1; i-- {
				if stack[i].tag == tok.name {
					stack = stack[:i]
					break
				}
			}
		}
	}
	return root
}

// implicitClose applies the minimal auto-closing rules that keep malformed
// markup from nesting incorrectly (unclosed <p>, <li>, table cells).
func implicitClose(stack *[]*node, start string) {
	cur := (*stack)[len(*stack)-1].tag
	pop := func() { *stack = (*stack)[:len(*stack)-1] }
	switch start {
	case "li":
		if cur == "li" {
			pop()
		}
	case "tr":
		if cur == "td" || cur == "th" {
			pop()
		}
		if (*stack)[len(*stack)-1].tag == "tr" {
			pop()
		}
	case "td", "th":
		if cur == "td" || cur == "th" {
			pop()
		}
	case "p", "div", "ul", "ol", "table", "blockquote", "pre",
		"h1", "h2", "h3", "h4", "h5", "h6", "section", "article":
		if cur == "p" {
			pop()
		}
	}
}

// findTitle returns the document <title>, if present.
func findTitle(root *node) string {
	var find func(n *node) string
	find = func(n *node) string {
		for _, c := range n.children {
			if c.tag == "title" {
				return strings.TrimSpace(textContent(c))
			}
			if r := find(c); r != "" {
				return r
			}
		}
		return ""
	}
	return find(root)
}
