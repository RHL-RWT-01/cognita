package layout

import (
	"regexp"
	"strings"

	"cognita/internal/ir"
)

// captionLabelRe matches a figure/table caption label: a kind word followed by
// a number and a delimiter, e.g. "Table 2:", "Figure 3.", "Fig. 1 –", "Exhibit
// 4-". The delimiter requirement keeps it from firing on prose like
// "Table 2 shows ...".
var captionLabelRe = regexp.MustCompile(`(?i)^(figure|fig\.?|table|tbl\.?|chart|diagram|exhibit|scheme|plate)\s*\.?\s*\d{1,3}\s*[:.\-–—]`)

// detectCaptions retypes a paragraph as a caption when it opens with a strict
// figure/table label ("Table 2:", "Figure 1."). The label form — kind + number
// + delimiter at the very start of a block — is a strong, low-false-positive
// signal, so it is enough on its own; it is only gated on the page actually
// containing a figure or table, so pages without any never manufacture
// captions. It only changes block types; the edge builder then links each
// caption to its figure/table (kind-aware), and the canonical layer projects
// the has_caption/caption_of relationships.
func detectCaptions(blocks []*ir.Block) {
	hasFigOrTable := false
	for _, b := range blocks {
		if b.Type == ir.Table || b.Type == ir.Image {
			hasFigOrTable = true
			break
		}
	}
	if !hasFigOrTable {
		return
	}
	for _, b := range blocks {
		if b.Type != ir.Paragraph {
			continue
		}
		if captionLabelRe.MatchString(strings.TrimSpace(b.Text)) {
			b.Type = ir.Caption
			b.Confidence = 0.75
		}
	}
}
