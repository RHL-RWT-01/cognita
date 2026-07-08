package xlsx

import (
	"strconv"
	"strings"
	"time"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser/ooxml"
)

// workbook carries the shared resources needed to resolve cell values.
type workbook struct {
	shared []string
	styles *styleTable
	// budget is the remaining cell allocation before truncation kicks in.
	budget int
}

// sheetPage converts one worksheet part into a page containing a heading
// (the sheet name) and the sheet's cells as a table.
func (wb *workbook) sheetPage(number int, name string, part []byte) (*ir.Page, error) {
	root, err := ooxml.Parse(part)
	if err != nil {
		return nil, err
	}

	merges := parseMerges(root)
	cells, maxCol := wb.readCells(root)

	page := &ir.Page{Number: number}
	if name != "" {
		page.Blocks = append(page.Blocks, &ir.Block{
			Type:  ir.Heading,
			Level: 1,
			Text:  name,
			Spans: []ir.Span{{Text: name}},
		})
	}
	if len(cells) == 0 {
		return page, nil
	}

	table := buildTable(cells, maxCol, merges)
	if table != nil {
		page.Blocks = append(page.Blocks, table)
	}
	return page, nil
}

// readCells resolves every populated cell of a sheet and returns them
// grouped by row, plus the widest column index seen.
func (wb *workbook) readCells(sheet *ooxml.Node) (map[int]map[int]string, int) {
	data := sheet.Child("sheetData")
	if data == nil {
		return nil, 0
	}
	rows := map[int]map[int]string{}
	maxCol := 0
	for _, row := range data.Elements("row") {
		for _, c := range row.Elements("c") {
			if wb.budget <= 0 {
				return rows, maxCol
			}
			col, r, ok := parseRef(c.Attr("r"))
			if !ok {
				continue
			}
			text := wb.cellText(c)
			if text == "" {
				continue
			}
			if col > maxCol {
				maxCol = col
			}
			if maxCol >= maxCols {
				maxCol = maxCols - 1
			}
			if col >= maxCols {
				continue
			}
			if rows[r] == nil {
				rows[r] = map[int]string{}
			}
			rows[r][col] = text
			wb.budget--
		}
	}
	return rows, maxCol
}

// cellText resolves the display text of a single <c> element per its type.
func (wb *workbook) cellText(c *ooxml.Node) string {
	typ := c.Attr("t")
	switch typ {
	case "s": // shared string: <v> is an index
		if v := c.Child("v"); v != nil {
			if idx, err := strconv.Atoi(strings.TrimSpace(v.CharData)); err == nil && idx >= 0 && idx < len(wb.shared) {
				return wb.shared[idx]
			}
		}
		return ""
	case "inlineStr":
		if is := c.Child("is"); is != nil {
			return richText(is)
		}
		return ""
	case "str": // formula string result
		if v := c.Child("v"); v != nil {
			return strings.TrimSpace(v.CharData)
		}
		return ""
	case "b": // boolean
		if v := c.Child("v"); v != nil && strings.TrimSpace(v.CharData) == "1" {
			return "TRUE"
		}
		return "FALSE"
	case "e": // error
		if v := c.Child("v"); v != nil {
			return strings.TrimSpace(v.CharData)
		}
		return ""
	default: // number (or date via style)
		v := c.Child("v")
		if v == nil {
			return ""
		}
		raw := strings.TrimSpace(v.CharData)
		if raw == "" {
			return ""
		}
		if wb.styles.isDate(c.Attr("s")) {
			if s, ok := serialToDate(raw); ok {
				return s
			}
		}
		return raw
	}
}

// richText concatenates the text runs of an inline string / shared string
// item (<is> or <si>), which may be plain <t> or a sequence of <r><t>.
func richText(n *ooxml.Node) string {
	if t := n.Child("t"); t != nil && len(n.Elements("r")) == 0 {
		return t.CharData
	}
	var sb strings.Builder
	for _, r := range n.Elements("r") {
		if t := r.Child("t"); t != nil {
			sb.WriteString(t.CharData)
		}
	}
	if sb.Len() == 0 {
		return n.InnerText()
	}
	return sb.String()
}

// mergeRange is a merged cell region in 0-based grid coordinates.
type mergeRange struct {
	r0, c0, r1, c1 int
}

func parseMerges(sheet *ooxml.Node) []mergeRange {
	mc := sheet.Child("mergeCells")
	if mc == nil {
		return nil
	}
	var out []mergeRange
	for _, m := range mc.Elements("mergeCell") {
		ref := m.Attr("ref")
		lo, hi, ok := strings.Cut(ref, ":")
		if !ok {
			continue
		}
		c0, r0, ok1 := parseRef(lo)
		c1, r1, ok2 := parseRef(hi)
		if !ok1 || !ok2 {
			continue
		}
		out = append(out, mergeRange{r0: r0, c0: c0, r1: r1, c1: c1})
	}
	return out
}

// buildTable assembles the resolved cells into a Table block. Populated
// rows are emitted in order; gaps between populated rows are not filled, so
// sparse sheets stay bounded. Merged regions set ColSpan/RowSpan on their
// origin cell and drop the covered cells.
func buildTable(cells map[int]map[int]string, maxCol int, merges []mergeRange) *ir.Block {
	if len(cells) == 0 {
		return nil
	}
	covered := coveredCells(merges)
	span := originSpans(merges)

	td := &ir.TableData{}
	for _, r := range sortedKeys(cells) {
		rowCells := cells[r]
		tr := &ir.TableRow{}
		for col := 0; col <= maxCol; col++ {
			if _, hidden := covered[[2]int{r, col}]; hidden {
				continue
			}
			text := rowCells[col]
			cell := &ir.TableCell{Blocks: []*ir.Block{{
				Type:  ir.Paragraph,
				Text:  text,
				Spans: []ir.Span{{Text: text}},
			}}}
			if s, ok := span[[2]int{r, col}]; ok {
				cell.ColSpan = s.cols
				cell.RowSpan = s.rows
			}
			tr.Cells = append(tr.Cells, cell)
		}
		td.Rows = append(td.Rows, tr)
	}
	if len(td.Rows) == 0 {
		return nil
	}
	return &ir.Block{Type: ir.Table, TableData: td}
}

type spanSize struct{ rows, cols int }

func coveredCells(merges []mergeRange) map[[2]int]struct{} {
	out := map[[2]int]struct{}{}
	for _, m := range merges {
		for r := m.r0; r <= m.r1; r++ {
			for c := m.c0; c <= m.c1; c++ {
				if r == m.r0 && c == m.c0 {
					continue
				}
				out[[2]int{r, c}] = struct{}{}
			}
		}
	}
	return out
}

func originSpans(merges []mergeRange) map[[2]int]spanSize {
	out := map[[2]int]spanSize{}
	for _, m := range merges {
		out[[2]int{m.r0, m.c0}] = spanSize{rows: m.r1 - m.r0 + 1, cols: m.c1 - m.c0 + 1}
	}
	return out
}

// parseRef converts a cell reference like "AB12" into 0-based column and
// row indices.
func parseRef(ref string) (col, row int, ok bool) {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A'+1)
		i++
	}
	if i == 0 || i == len(ref) {
		return 0, 0, false
	}
	n, err := strconv.Atoi(ref[i:])
	if err != nil || n < 1 {
		return 0, 0, false
	}
	return col - 1, n - 1, true
}

// serialToDate converts an Excel serial date to an ISO-8601 string. The
// 1900 date system with the historical Feb-29-1900 leap bug is handled by
// anchoring at 1899-12-30.
func serialToDate(raw string) (string, bool) {
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || f <= 0 {
		return "", false
	}
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	days := int(f)
	frac := f - float64(days)
	t := epoch.AddDate(0, 0, days).Add(time.Duration(frac * float64(24*time.Hour)))
	if frac == 0 {
		return t.Format("2006-01-02"), true
	}
	return t.Format("2006-01-02 15:04:05"), true
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}
