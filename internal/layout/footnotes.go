package layout

import (
	"regexp"
	"strings"

	"cognita/internal/ir"
)

// footnoteRe matches a line that opens with a footnote marker: 1–3 digits or a
// footnote symbol, followed by a separator or immediately by a letter (e.g.
// "1 Information...", "12. See...", "* Corresponding author", "†Equal").
var footnoteRe = regexp.MustCompile(`^(\d{1,3}|[†‡§*¶])[\s.).]*\p{L}`)

// footnoteMarkerRe captures just the leading marker.
var footnoteMarkerRe = regexp.MustCompile(`^(\d{1,3}|[†‡§*¶])`)

// detectFootnotes conservatively retypes bottom-of-page, smaller-than-body
// paragraphs that open with a footnote marker as footnotes. All three signals
// must hold, so ordinary body paragraphs are never reclassified; when the
// evidence is weak the block stays a paragraph.
func detectFootnotes(blocks []*ir.Block, pageHeight, bodySize float64) {
	if pageHeight <= 0 {
		return
	}
	for _, b := range blocks {
		if b.Type != ir.Paragraph || b.BBox == nil {
			continue
		}
		if b.BBox.Y < pageHeight*0.78 { // must sit in the bottom band
			continue
		}
		if bodySize > 0 && b.Style != nil && b.Style.FontSize >= bodySize*0.95 {
			continue // footnotes are set smaller than body text
		}
		text := strings.TrimSpace(b.Text)
		if !footnoteRe.MatchString(text) {
			continue
		}
		b.Type = ir.Footnote
		b.Confidence = 0.6
		if m := footnoteMarkerRe.FindStringSubmatch(text); m != nil {
			if b.Metadata == nil {
				b.Metadata = map[string]any{}
			}
			b.Metadata["marker"] = m[1]
		}
	}
}
