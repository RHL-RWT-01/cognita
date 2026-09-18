package pdf

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"cognita/internal/ir"
	"cognita/internal/parser"
	"cognita/internal/primitive"
	"cognita/internal/progress"
)

// Parser implements parser.Parser for PDF files.
type Parser struct{}

// New returns the PDF parser.
func New() parser.Parser { return &Parser{} }

// Format returns "pdf".
func (*Parser) Format() ir.Format { return ir.FormatPDF }

// Parse converts a PDF file into positioned primitives. It never panics on
// malformed input: a last-resort recover converts programming errors on
// hostile bytes into ordinary parse errors.
func (*Parser) Parse(ctx context.Context, data []byte) (res *parser.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, fmt.Errorf("pdf: malformed document: %v", r)
		}
	}()

	doc, err := newDocument(data)
	if err != nil {
		return nil, err
	}
	pages, err := doc.pages()
	if err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("pdf: document has no pages")
	}

	out := &primitive.Document{Metadata: doc.info()}
	fontProgs := map[string]primitive.FontProgram{}
	// Index pages by object ref and gather named destinations so outline and
	// link destinations can be resolved to page numbers.
	refIndex := pageRefIndex(pages)
	var named map[string]Object
	if catalog, ok := doc.resolve(doc.trailer["Root"]).(Dict); ok {
		named = doc.namedDests(catalog)
		out.Bookmarks = doc.bookmarks(catalog, refIndex, named)
		out.StructTree = doc.structTree(catalog, refIndex)
	}
	for i, p := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		progress.Report(ctx, progress.Event{Stage: "parse", Message: "page", Page: i + 1, Pages: len(pages)})
		w, h := p.size()
		page := &primitive.Page{Number: i + 1, Width: w, Height: h}
		in, err := doc.run(p)
		if err != nil {
			return nil, fmt.Errorf("pdf: page %d: %w", i+1, err)
		}
		page.Fragments = in.frags
		page.Images = in.images
		page.Rules = in.rules
		page.VRules = in.vrules
		page.Highlights = in.highlights
		page.Paths = in.paths
		page.Links = doc.pageLinks(p, refIndex, named)
		doc.annotDecorations(p, in, page)
		collectFontPrograms(in, fontProgs)
		out.Pages = append(out.Pages, page)
	}
	out.Fonts = sortedFontPrograms(fontProgs)
	return &parser.Result{Primitives: out}, nil
}

// collectFontPrograms gathers embedded font programs loaded while running a
// page, deduped by ref across the document.
func collectFontPrograms(in *interpreter, dst map[string]primitive.FontProgram) {
	for _, f := range in.fonts {
		if f == nil || len(f.program) == 0 || f.ref == "" {
			continue
		}
		if _, ok := dst[f.ref]; ok {
			continue
		}
		dst[f.ref] = primitive.FontProgram{Ref: f.ref, Format: f.programFormat, Data: f.program}
	}
}

// sortedFontPrograms returns the collected programs in a deterministic order
// (by ref), so the IR — and the document's content-hash ID — stay stable.
func sortedFontPrograms(m map[string]primitive.FontProgram) []primitive.FontProgram {
	if len(m) == 0 {
		return nil
	}
	out := make([]primitive.FontProgram, 0, len(m))
	for _, fp := range m {
		out = append(out, fp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out
}

// annotDecorations converts text-markup annotations (/Highlight,
// /Underline, /StrikeOut, /Squiggly) into decoration primitives. Editing
// tools write highlights and strikeouts as annotations rather than page
// content, so the content stream alone misses them.
func (d *document) annotDecorations(p *page, in *interpreter, page *primitive.Page) {
	arr, ok := p.dict.array(d, "Annots")
	if !ok {
		return
	}
	for _, a := range arr {
		ad, ok := d.resolve(a).(Dict)
		if !ok {
			continue
		}
		sub, _ := ad.name(d, "Subtype")
		if sub != "Highlight" && sub != "Underline" && sub != "StrikeOut" && sub != "Squiggly" {
			continue
		}
		color := annotColor(d, ad, sub)
		for _, r := range annotRects(d, ad, in) {
			x0, y0, x1, y1 := r[0], r[1], r[2], r[3]
			switch sub {
			case "Highlight":
				page.Highlights = append(page.Highlights, primitive.Highlight{
					X: x0, Y: y0, W: x1 - x0, H: y1 - y0, Color: color,
				})
			case "Underline", "Squiggly":
				page.Rules = append(page.Rules, primitive.Rule{
					X: x0, Y: y1 - 1, W: x1 - x0, H: 1.5, Color: color,
				})
			case "StrikeOut":
				mid := (y0 + y1) / 2
				page.Rules = append(page.Rules, primitive.Rule{
					X: x0, Y: mid - 0.75, W: x1 - x0, H: 1.5, Color: color,
				})
			}
		}
	}
}

// annotRects returns the device-space rectangles of one markup annotation:
// its /QuadPoints quads when present, its /Rect otherwise.
func annotRects(d *document, ad Dict, in *interpreter) [][4]float64 {
	var out [][4]float64
	addQuad := func(pts [][2]float64) {
		minX, minY := math.Inf(1), math.Inf(1)
		maxX, maxY := math.Inf(-1), math.Inf(-1)
		for _, pt := range pts {
			dx, dy := in.deviceXY(pt[0], pt[1])
			minX, maxX = math.Min(minX, dx), math.Max(maxX, dx)
			minY, maxY = math.Min(minY, dy), math.Max(maxY, dy)
		}
		if maxX > minX && maxY > minY {
			out = append(out, [4]float64{minX, minY, maxX, maxY})
		}
	}
	if qp, ok := ad.array(d, "QuadPoints"); ok && len(qp) >= 8 {
		for i := 0; i+7 < len(qp); i += 8 {
			var pts [][2]float64
			valid := true
			for j := 0; j < 4; j++ {
				x, okx := toFloat(d.resolve(qp[i+2*j]))
				y, oky := toFloat(d.resolve(qp[i+2*j+1]))
				if !okx || !oky {
					valid = false
					break
				}
				pts = append(pts, [2]float64{x, y})
			}
			if valid {
				addQuad(pts)
			}
		}
		return out
	}
	if r, ok := ad.array(d, "Rect"); ok && len(r) == 4 {
		vals := make([]float64, 4)
		for i := range vals {
			vals[i], _ = toFloat(d.resolve(r[i]))
		}
		addQuad([][2]float64{{vals[0], vals[1]}, {vals[2], vals[1]}, {vals[0], vals[3]}, {vals[2], vals[3]}})
	}
	return out
}

// annotColor maps an annotation /C color array to "#rrggbb", defaulting to
// highlighter yellow for highlights and black for line markups.
func annotColor(d *document, ad Dict, sub Name) string {
	fallback := "#000000"
	if sub == "Highlight" {
		fallback = "#ffff00"
	}
	arr, ok := ad.array(d, "C")
	if !ok {
		return fallback
	}
	comp := make([]float64, 0, 4)
	for _, v := range arr {
		if f, ok := toFloat(d.resolve(v)); ok {
			comp = append(comp, f)
		}
	}
	switch len(comp) {
	case 1:
		return rgbHex(clamp01(comp[0]), clamp01(comp[0]), clamp01(comp[0]))
	case 3:
		return rgbHex(clamp01(comp[0]), clamp01(comp[1]), clamp01(comp[2]))
	case 4:
		c, m, y, k := clamp01(comp[0]), clamp01(comp[1]), clamp01(comp[2]), clamp01(comp[3])
		return rgbHex((1-c)*(1-k), (1-m)*(1-k), (1-y)*(1-k))
	}
	return fallback
}

// info maps the /Info dictionary to primitive metadata keys.
func (d *document) info() map[string]string {
	md := map[string]string{}
	info, ok := d.resolve(d.trailer["Info"]).(Dict)
	if !ok {
		return md
	}
	set := func(key string, name Name) {
		if s, ok := info.str(d, name); ok {
			if v := pdfTextString(s); v != "" {
				md[key] = v
			}
		}
	}
	set("title", "Title")
	set("author", "Author")
	set("subject", "Subject")
	set("keywords", "Keywords")
	set("creator", "Creator")
	set("producer", "Producer")
	if s, ok := info.str(d, "CreationDate"); ok {
		if t, ok := parsePDFDate(string(s)); ok {
			md["created"] = t.Format(time.RFC3339)
		}
	}
	if s, ok := info.str(d, "ModDate"); ok {
		if t, ok := parsePDFDate(string(s)); ok {
			md["modified"] = t.Format(time.RFC3339)
		}
	}
	return md
}

// parsePDFDate parses the PDF date format D:YYYYMMDDHHmmSS±HH'mm'.
// Every field after the year is optional.
func parsePDFDate(s string) (time.Time, bool) {
	if len(s) >= 2 && s[:2] == "D:" {
		s = s[2:]
	}
	digits := func(off, n, def int) int {
		if off+n > len(s) {
			return def
		}
		v, err := strconv.Atoi(s[off : off+n])
		if err != nil {
			return def
		}
		return v
	}
	if len(s) < 4 {
		return time.Time{}, false
	}
	year := digits(0, 4, 0)
	if year == 0 {
		return time.Time{}, false
	}
	month := digits(4, 2, 1)
	if month < 1 || month > 12 {
		month = 1
	}
	day := digits(6, 2, 1)
	if day < 1 || day > 31 {
		day = 1
	}
	hour := digits(8, 2, 0)
	minute := digits(10, 2, 0)
	sec := digits(12, 2, 0)

	loc := time.UTC
	if len(s) > 14 {
		switch s[14] {
		case '+', '-':
			oh := digits(15, 2, 0)
			om := 0
			if len(s) >= 20 && s[17] == '\'' {
				om = digits(18, 2, 0)
			}
			offset := oh*3600 + om*60
			if s[14] == '-' {
				offset = -offset
			}
			loc = time.FixedZone("", offset)
		}
	}
	return time.Date(year, time.Month(month), day, hour, minute, sec, 0, loc), true
}
