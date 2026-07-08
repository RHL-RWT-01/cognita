package layout

import (
	"sort"
	"strconv"
	"strings"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/primitive"
)

// extractTables finds vertically adjacent lines that share aligned cell
// boundaries (or are sliced by shared vertical rules) and converts each
// run into a Table block, returning the tables and the lines that did not
// participate. Rows may miss cells (empty cells are synthesized) and a
// cell spanning several column starts is emitted with a colspan, so merged
// headers survive. When unsure, lines stay as prose - a missed table is
// recoverable downstream, a false positive is not.
func extractTables(lines []*line, vrules []primitive.VRule) ([]*ir.Block, []*line) {
	var tables []*ir.Block
	var rest []*line
	i := 0
	for i < len(lines) {
		run := tableRun(lines, i, vrules)
		if n := len(run); n >= 2 {
			runLines := lines[i : i+n]
			// Wrapped header lines above the run stagger differently from
			// the data columns and never join it on alignment alone; pull
			// them back out of the prose and stack them into a header row.
			header, picked := absorbWrappedHeader(rest, runLines, run)
			if len(picked) > 0 {
				rest = rest[:len(rest)-len(picked)]
				run = append([]rowCells{*header}, run...)
				runLines = append(append([]*line{}, picked...), runLines...)
			}
			t := buildTable(runLines, run)
			if len(picked) > 0 && t.TableData != nil {
				t.TableData.HeaderRows = 1
			}
			tables = append(tables, t)
			i += n
			continue
		}
		rest = append(rest, lines[i])
		i++
	}
	return mergeAdjacentTables(tables), rest
}

// absorbWrappedHeader walks upward from a table run through the trailing
// prose lines, collecting lines that read as wrapped column headers: close
// above the table, spanning several of its columns, and short. The words
// of all collected lines are stacked per column (top to bottom) into one
// header row.
func absorbWrappedHeader(rest []*line, runLines []*line, run []rowCells) (*rowCells, []*line) {
	cols := clusterColumns(run)
	if len(cols) < 3 {
		return nil, nil
	}
	tableRight := 0.0
	for _, rc := range run {
		for _, c := range rc.cells {
			tableRight = maxf(tableRight, c.end)
		}
	}
	firstLine := runLines[0]
	var picked []*line // bottom-up
	yTop := firstLine.y
	for k := len(rest) - 1; k >= 0 && len(picked) < 4; k-- {
		ln := rest[k]
		if ln.y+ln.h > firstLine.y+firstLine.h {
			break // not above the table
		}
		gap := yTop - (ln.y + ln.h)
		if gap > 2.2*maxf(ln.h, 6) {
			break
		}
		if !headerishLine(ln, cols, tableRight) {
			break
		}
		picked = append(picked, ln)
		yTop = ln.y
	}
	if len(picked) == 0 {
		return nil, nil
	}
	// Stack words per column, top line first. Header words are assigned to
	// the column whose DATA centers closest: headers sit centered over
	// their values, while column start positions skew with right-aligned
	// numbers.
	centers := columnCenters(run, cols, tableRight)
	maxDist := (tableRight - cols[0]) / float64(len(cols))
	texts := make([][]string, len(cols))
	bold := true
	for k := len(picked) - 1; k >= 0; k-- {
		for _, f := range picked[k].frags {
			ci := nearestColumn(centers, f.X+f.Width/2, maxDist)
			if ci >= 0 {
				texts[ci] = append(texts[ci], strings.TrimSpace(f.Text))
			}
			bold = bold && f.Bold
		}
	}
	header := rowCells{}
	for ci := range cols {
		end := tableRight
		if ci+1 < len(cols) {
			end = cols[ci+1]
		}
		header.cells = append(header.cells, cellSpan{
			start: cols[ci],
			end:   end,
			text:  strings.Join(texts[ci], " "),
			bold:  bold,
		})
	}
	return &header, picked
}

// headerishLine reports whether a line above a table reads as part of its
// wrapped column headers rather than as body prose or a caption.
func headerishLine(ln *line, cols []float64, tableRight float64) bool {
	if len(ln.frags) == 0 {
		return false
	}
	words := len(strings.Fields(ln.text))
	if words == 0 || words > 30 {
		return false
	}
	if strings.HasSuffix(strings.TrimSpace(ln.text), ".") {
		return false
	}
	hit := map[int]bool{}
	inside := 0
	for _, f := range ln.frags {
		center := f.X + f.Width/2
		if center < cols[0]-20 || center > tableRight+20 {
			continue
		}
		inside++
		if ci := columnForX(cols, center, tableRight); ci >= 0 {
			hit[ci] = true
		}
	}
	if inside < len(ln.frags)*3/5 {
		return false
	}
	need := 2
	if len(cols)/3 > need {
		need = len(cols) / 3
	}
	return len(hit) >= need
}

// columnCenters averages the x-centers of each column's data cells.
func columnCenters(run []rowCells, cols []float64, tableRight float64) []float64 {
	sums := make([]float64, len(cols))
	counts := make([]int, len(cols))
	for _, rc := range run {
		for _, c := range rc.cells {
			ci := columnIndex(cols, c.start)
			if ci >= 0 && ci < len(cols) {
				sums[ci] += (c.start + c.end) / 2
				counts[ci]++
			}
		}
	}
	centers := make([]float64, len(cols))
	for i := range cols {
		if counts[i] > 0 {
			centers[i] = sums[i] / float64(counts[i])
			continue
		}
		end := tableRight
		if i+1 < len(cols) {
			end = cols[i+1]
		}
		centers[i] = (cols[i] + end) / 2
	}
	return centers
}

// nearestColumn returns the index of the closest column center within
// maxDist, or -1.
func nearestColumn(centers []float64, x, maxDist float64) int {
	best, bestD := -1, maxDist
	for i, c := range centers {
		d := absf(x - c)
		if d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

// columnForX maps an x position to the column whose band contains it, or
// -1 when it falls outside the table.
func columnForX(cols []float64, x, tableRight float64) int {
	if x < cols[0]-20 {
		return -1
	}
	for i := len(cols) - 1; i >= 0; i-- {
		if x >= cols[i]-6 {
			end := tableRight + 20
			if i+1 < len(cols) {
				end = cols[i+1]
			}
			if x < end {
				return i
			}
			return -1
		}
	}
	return -1
}

// mergeAdjacentTables joins consecutive table blocks that are vertically
// close and column-compatible: section-label rows and style changes often
// break one visual table into several runs.
func mergeAdjacentTables(tables []*ir.Block) []*ir.Block {
	if len(tables) < 2 {
		return tables
	}
	sort.SliceStable(tables, func(i, j int) bool {
		return tables[i].BBox != nil && tables[j].BBox != nil && tables[i].BBox.Y < tables[j].BBox.Y
	})
	out := []*ir.Block{tables[0]}
	for _, t := range tables[1:] {
		prev := out[len(out)-1]
		if prev.BBox != nil && t.BBox != nil && prev.TableData != nil && t.TableData != nil {
			rowH := prev.BBox.H / float64(max(1, len(prev.TableData.Rows)))
			gap := t.BBox.Y - (prev.BBox.Y + prev.BBox.H)
			if gap < 3*rowH && tableColumnsCompatible(prev, t) {
				prev.TableData.Rows = append(prev.TableData.Rows, t.TableData.Rows...)
				right := maxf(prev.BBox.X+prev.BBox.W, t.BBox.X+t.BBox.W)
				bottom := t.BBox.Y + t.BBox.H
				prev.BBox.X = minf(prev.BBox.X, t.BBox.X)
				prev.BBox.W = right - prev.BBox.X
				prev.BBox.H = bottom - prev.BBox.Y
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

// tableColumnsCompatible reports whether two tables plausibly continue one
// another: horizontal extents overlap by most of the narrower table and
// column counts are close.
func tableColumnsCompatible(a, b *ir.Block) bool {
	lo := maxf(a.BBox.X, b.BBox.X)
	hi := minf(a.BBox.X+a.BBox.W, b.BBox.X+b.BBox.W)
	narrow := minf(a.BBox.W, b.BBox.W)
	if narrow <= 0 || hi-lo < 0.7*narrow {
		return false
	}
	ca, cb := maxRowCells(a), maxRowCells(b)
	diff := ca - cb
	if diff < 0 {
		diff = -diff
	}
	return diff <= 2
}

func maxRowCells(t *ir.Block) int {
	n := 0
	for _, r := range t.TableData.Rows {
		if len(r.Cells) > n {
			n = len(r.Cells)
		}
	}
	return n
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// cellSpan is one cell of a row: its x-extent, joined text and dominant
// weight.
type cellSpan struct {
	start, end float64
	text       string
	bold       bool
}

// rowCells is one line split into table cells at wide gaps.
type rowCells struct {
	cells []cellSpan
}

// tableRun returns per-row cell splits for the longest table-shaped run of
// consecutive, vertically adjacent lines starting at index i.
func tableRun(lines []*line, i int, vrules []primitive.VRule) []rowCells {
	var rows []rowCells
	spanRows := 0
	for j := i; j < len(lines); j++ {
		if len(rows) > 0 {
			prev := lines[j-1]
			if lines[j].y-(prev.y+prev.h) > 2*maxf(prev.h, lines[j].h) {
				break
			}
		}
		rc, ok := splitCells(lines[j], vrules)
		if ok && (len(rows) == 0 || columnAffinity(rows, rc) >= 0.5) {
			rows = append(rows, rc)
			continue
		}
		// A short unsplittable line inside a run is a section-label row
		// (spanning all columns) as long as the table resumes right after.
		if len(rows) >= 1 && spanRows < 4 && j+1 < len(lines) && len(strings.Fields(lines[j].text)) <= 12 {
			if next, ok2 := splitCells(lines[j+1], vrules); ok2 && columnAffinity(rows, next) >= 0.5 {
				ln := lines[j]
				rows = append(rows, rowCells{cells: []cellSpan{{
					start: ln.x, end: ln.x + ln.w, text: ln.text, bold: ln.bold,
				}}})
				spanRows++
				continue
			}
		}
		break
	}
	// Trim trailing spanning rows: a label row only belongs to the table
	// when table rows follow it.
	for len(rows) > 0 && len(rows[len(rows)-1].cells) == 1 {
		rows = rows[:len(rows)-1]
	}
	multi := 0
	for _, r := range rows {
		if len(r.cells) >= 2 {
			multi++
		}
	}
	if len(rows) < 2 || multi < 2 {
		return nil
	}
	if isLineNumberedProse(rows) {
		return nil
	}
	// Two-line runs are too easy to fake with staggered prose words (OCR
	// output especially): require exact column agreement. Three or more
	// aligned rows are strong evidence on their own.
	if len(rows) == 2 {
		a, b := rows[0].cells, rows[1].cells
		if len(a) != len(b) {
			return nil
		}
		for k := range a {
			if absf(a[k].start-b[k].start) > 8 {
				return nil
			}
		}
	}
	return rows
}

// isLineNumberedProse reports whether a two-column run is really a
// line-numbered manuscript (sequential integers in the margin next to
// prose), which must never be table-ified.
func isLineNumberedProse(rows []rowCells) bool {
	nums := 0
	prev := 0
	sequential := 0
	for _, r := range rows {
		if len(r.cells) != 2 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(r.cells[0].text))
		if err != nil {
			continue
		}
		nums++
		if prev != 0 && (n == prev+1 || n == prev+2) {
			sequential++
		}
		prev = n
	}
	return nums >= 3 && float64(sequential) >= 0.7*float64(nums-1)
}

// columnAffinity is the fraction of a candidate row's cell starts that
// align (within tolerance) with any cell start seen in the rows so far.
func columnAffinity(rows []rowCells, rc rowCells) float64 {
	if len(rc.cells) == 0 {
		return 0
	}
	matched := 0
	for _, c := range rc.cells {
		for _, row := range rows {
			found := false
			for _, e := range row.cells {
				if absf(e.start-c.start) <= 14 {
					found = true
					break
				}
			}
			if found {
				matched++
				break
			}
		}
	}
	return float64(matched) / float64(len(rc.cells))
}

// splitCells splits a line into cells. Vertical rules crossing the line
// take precedence (bordered tables have no whitespace gaps); otherwise
// cells split at wide horizontal gaps, with a tighter threshold between
// numeric runs (aligned value columns) and a forced break after leader
// dots. Lines with fewer than two resulting cells are not rows.
func splitCells(ln *line, vrules []primitive.VRule) (rowCells, bool) {
	if len(ln.frags) == 0 {
		return rowCells{}, false
	}
	if xs := vruleXsForLine(ln, vrules); len(xs) >= 2 {
		if rc, ok := splitAtBoundaries(ln, xs); ok {
			return rc, true
		}
	}
	if len(ln.frags) < 2 {
		return rowCells{}, false
	}
	var rc rowCells
	f0 := ln.frags[0]
	cur := cellSpan{start: f0.X, end: f0.X + f0.Width, text: f0.Text, bold: f0.Bold}
	for _, f := range ln.frags[1:] {
		gapThreshold := 1.5 * maxf(f.FontSize, 8)
		if endsNumeric(cur.text) && startsNumeric(f.Text) {
			// Aligned value columns sit closer together than prose gaps.
			gapThreshold = 0.9 * maxf(f.FontSize, 8)
		}
		gap := f.X - cur.end
		leaderBreak := leaderDotsRe.MatchString(cur.text) && !strings.HasPrefix(strings.TrimSpace(f.Text), ".")
		if gap > gapThreshold || (leaderBreak && gap > 0.2*maxf(f.FontSize, 8)) {
			rc.cells = append(rc.cells, cur)
			cur = cellSpan{start: f.X, end: f.X + f.Width, text: f.Text, bold: f.Bold}
			continue
		}
		if gap > 0.2*maxf(f.FontSize, 8) && !strings.HasSuffix(cur.text, " ") && !strings.HasPrefix(f.Text, " ") {
			cur.text += " "
		}
		cur.text += f.Text
		cur.bold = cur.bold && f.Bold
		cur.end = maxf(cur.end, f.X+f.Width)
	}
	rc.cells = append(rc.cells, cur)
	if len(rc.cells) < 2 {
		return rowCells{}, false
	}
	return rc, true
}

// vruleXsForLine returns the deduplicated x positions of vertical rules
// crossing the line's vertical band, sorted ascending.
func vruleXsForLine(ln *line, vrules []primitive.VRule) []float64 {
	var xs []float64
	for _, v := range vrules {
		if v.Y <= ln.y+ln.h && v.Y+v.H >= ln.y {
			xs = append(xs, v.X+v.W/2)
		}
	}
	sort.Float64s(xs)
	out := xs[:0]
	for _, x := range xs {
		if len(out) == 0 || x-out[len(out)-1] > 3 {
			out = append(out, x)
		}
	}
	return out
}

// splitAtBoundaries assigns the line's fragments to the intervals between
// consecutive rule positions. Interior empty cells are preserved - a blank
// bordered cell is still a cell.
func splitAtBoundaries(ln *line, xs []float64) (rowCells, bool) {
	// Build interval edges: content before the first rule and after the
	// last rule forms edge cells only if fragments live there.
	edges := make([]float64, 0, len(xs)+2)
	if ln.x < xs[0]-1 {
		edges = append(edges, ln.x-1)
	}
	edges = append(edges, xs...)
	if ln.x+ln.w > xs[len(xs)-1]+1 {
		edges = append(edges, ln.x+ln.w+1)
	}
	if len(edges) < 2 {
		return rowCells{}, false
	}
	var rc rowCells
	for k := 0; k+1 < len(edges); k++ {
		lo, hi := edges[k], edges[k+1]
		cell := cellSpan{start: lo, end: hi, bold: true}
		found := false
		for _, f := range ln.frags {
			mid := f.X + f.Width/2
			if mid < lo || mid >= hi {
				continue
			}
			if found && !strings.HasSuffix(cell.text, " ") && !strings.HasPrefix(f.Text, " ") &&
				f.X-(cell.start+1) > 0.2*maxf(f.FontSize, 8) {
				cell.text += " "
			}
			cell.text += f.Text
			cell.bold = cell.bold && f.Bold
			found = true
		}
		if !found {
			cell.bold = false
		}
		rc.cells = append(rc.cells, cell)
	}
	nonEmpty := 0
	for _, c := range rc.cells {
		if strings.TrimSpace(c.text) != "" {
			nonEmpty++
		}
	}
	if len(rc.cells) < 2 || nonEmpty == 0 {
		return rowCells{}, false
	}
	return rc, true
}

func endsNumeric(s string) bool {
	t := strings.TrimRight(s, " ")
	if t == "" {
		return false
	}
	c := t[len(t)-1]
	return c >= '0' && c <= '9' || c == '%' || c == ')'
}

func startsNumeric(s string) bool {
	t := strings.TrimLeft(s, " ")
	if t == "" {
		return false
	}
	c := t[0]
	return c >= '0' && c <= '9' || c == '$' || c == '(' || c == '-'
}

// buildTable converts a run of rows into an IR table: cell starts are
// clustered into column boundaries, each row's cells are placed at their
// column (missing columns become empty cells, wide cells get colspans) and
// a bold-only first row is marked as the header row.
func buildTable(lines []*line, rows []rowCells) *ir.Block {
	cols := clusterColumns(rows)

	td := &ir.TableData{}
	for _, rc := range rows {
		row := &ir.TableRow{}
		nextCol := 0
		for _, cell := range rc.cells {
			col := columnIndex(cols, cell.start)
			if col < nextCol {
				col = nextCol
			}
			// Fill skipped columns with empty cells.
			for nextCol < col && nextCol < len(cols) {
				row.Cells = append(row.Cells, &ir.TableCell{Blocks: []*ir.Block{{
					Type: ir.Paragraph, Confidence: 0.6,
				}}})
				nextCol++
			}
			span := columnSpan(cols, col, cell.end)
			text := strings.TrimSpace(leaderDotsRe.ReplaceAllString(trimSpaces(cell.text), ""))
			cellBlock := &ir.Block{
				Type:       ir.Paragraph,
				Text:       text,
				Confidence: 0.6,
			}
			if cell.bold && text != "" {
				// Preserve emphasis inside cells: bold header/label cells
				// carry meaning (defined terms, key values).
				style := &ir.Style{Bold: true}
				cellBlock.Style = style
				cellBlock.Spans = []ir.Span{{Text: text, Style: style}}
			}
			c := &ir.TableCell{Blocks: []*ir.Block{cellBlock}}
			if span > 1 {
				c.ColSpan = span
			}
			row.Cells = append(row.Cells, c)
			nextCol = col + span
		}
		td.Rows = append(td.Rows, row)
	}

	// Header row: a leading row set in bold while the body is not.
	if len(rows) >= 2 && rowAllBold(rows[0]) && !rowAllBold(rows[1]) {
		td.HeaderRows = 1
	}

	var bb *ir.BBox
	for _, ln := range lines {
		lb := ln.bbox()
		if bb == nil {
			bb = lb
			continue
		}
		right := maxf(bb.X+bb.W, lb.X+lb.W)
		bottom := maxf(bb.Y+bb.H, lb.Y+lb.H)
		bb.X = minf(bb.X, lb.X)
		bb.Y = minf(bb.Y, lb.Y)
		bb.W = right - bb.X
		bb.H = bottom - bb.Y
	}
	return &ir.Block{Type: ir.Table, TableData: td, BBox: bb, Confidence: 0.6}
}

func rowAllBold(rc rowCells) bool {
	for _, c := range rc.cells {
		if !c.bold {
			return false
		}
	}
	return len(rc.cells) > 0
}

// clusterColumns groups the cell start positions of all rows into column
// boundaries (ascending). Starts within tolerance of a cluster center join
// it; centers track the cluster minimum so ragged right-aligned numbers do
// not drift the boundary.
func clusterColumns(rows []rowCells) []float64 {
	var starts []float64
	for _, rc := range rows {
		for _, c := range rc.cells {
			starts = append(starts, c.start)
		}
	}
	if len(starts) == 0 {
		return nil
	}
	sortFloat64s(starts)
	var cols []float64
	for _, s := range starts {
		if len(cols) == 0 || s-cols[len(cols)-1] > 14 {
			cols = append(cols, s)
		}
	}
	return cols
}

// columnIndex returns the column whose boundary is closest to x.
func columnIndex(cols []float64, x float64) int {
	best, bestDist := 0, absf(x-colAt(cols, 0))
	for i := 1; i < len(cols); i++ {
		if d := absf(x - cols[i]); d < bestDist {
			best, bestDist = i, d
		}
	}
	return best
}

// columnSpan counts how many columns a cell covers: the columns whose
// boundaries fall left of the cell's right edge (minus a small margin).
func columnSpan(cols []float64, col int, end float64) int {
	span := 1
	for i := col + 1; i < len(cols); i++ {
		if cols[i] < end-7 {
			span++
			continue
		}
		break
	}
	return span
}

func colAt(cols []float64, i int) float64 {
	if i < len(cols) {
		return cols[i]
	}
	return 0
}

func sortFloat64s(v []float64) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

// mergeByY inserts extra blocks into an already-ordered block list by their
// bounding-box Y position.
func mergeByY(blocks []*ir.Block, extra []*ir.Block) []*ir.Block {
	for _, e := range extra {
		pos := len(blocks)
		if e.BBox != nil {
			for i, b := range blocks {
				if b.BBox != nil && b.BBox.Y > e.BBox.Y {
					pos = i
					break
				}
			}
		}
		blocks = append(blocks[:pos], append([]*ir.Block{e}, blocks[pos:]...)...)
	}
	return blocks
}

func trimSpaces(s string) string {
	out := make([]rune, 0, len(s))
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' {
			space = true
			continue
		}
		if space && len(out) > 0 {
			out = append(out, ' ')
		}
		space = false
		out = append(out, r)
	}
	return string(out)
}
