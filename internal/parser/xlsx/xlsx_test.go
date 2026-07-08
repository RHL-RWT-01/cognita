package xlsx

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func buildXLSX(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const wbXML = `<?xml version="1.0"?>
<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="Revenue" sheetId="1" r:id="rId1"/>
    <sheet name="Costs" sheetId="2" r:id="rId2"/>
  </sheets>
</workbook>`

const wbRels = `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://.../worksheet" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Type="http://.../worksheet" Target="worksheets/sheet2.xml"/>
</Relationships>`

const sharedXML = `<?xml version="1.0"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="3" uniqueCount="3">
  <si><t>Quarter</t></si>
  <si><t>Amount</t></si>
  <si><r><t>Q</t></r><r><t>1</t></r></si>
</sst>`

const stylesXML = `<?xml version="1.0"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <numFmts><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/></numFmts>
  <cellXfs count="3">
    <xf numFmtId="0"/>
    <xf numFmtId="14"/>
    <xf numFmtId="164"/>
  </cellXfs>
</styleSheet>`

// sheet1: header row (shared strings), a data row with a number and a
// builtin-date-styled serial, and an inline string.
const sheet1XML = `<?xml version="1.0"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1">
      <c r="A1" t="s"><v>0</v></c>
      <c r="B1" t="s"><v>1</v></c>
    </row>
    <row r="2">
      <c r="A2" t="s"><v>2</v></c>
      <c r="B2"><v>42000</v></c>
    </row>
    <row r="3">
      <c r="A3" t="inlineStr"><is><t>Date</t></is></c>
      <c r="B3" s="1"><v>44927</v></c>
    </row>
  </sheetData>
</worksheet>`

// sheet2 exercises merged cells and a boolean.
const sheet2XML = `<?xml version="1.0"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1"><c r="A1" t="inlineStr"><is><t>Merged</t></is></c></row>
    <row r="2">
      <c r="A2" t="b"><v>1</v></c>
      <c r="B2" t="b"><v>0</v></c>
    </row>
  </sheetData>
  <mergeCells count="1"><mergeCell ref="A1:B1"/></mergeCells>
</worksheet>`

func parse(t *testing.T, data []byte) *ir.Document {
	t.Helper()
	res, err := New().Parse(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	return res.Document
}

func TestWorkbookToPages(t *testing.T) {
	doc := parse(t, buildXLSX(t, map[string]string{
		"[Content_Types].xml":        `<Types/>`,
		"xl/workbook.xml":            wbXML,
		"xl/_rels/workbook.xml.rels": wbRels,
		"xl/sharedStrings.xml":       sharedXML,
		"xl/styles.xml":              stylesXML,
		"xl/worksheets/sheet1.xml":   sheet1XML,
		"xl/worksheets/sheet2.xml":   sheet2XML,
		"docProps/core.xml":          `<cp:coreProperties xmlns:cp="x" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Finances</dc:title></cp:coreProperties>`,
	}))

	if doc.SourceFormat != ir.FormatXLSX {
		t.Fatalf("format = %s", doc.SourceFormat)
	}
	if doc.Metadata.Title != "Finances" || doc.Metadata.PageCount != 2 {
		t.Errorf("metadata: %+v", doc.Metadata)
	}
	if len(doc.Pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(doc.Pages))
	}

	// Page 1: heading "Revenue" then a 3x2 table.
	p1 := doc.Pages[0]
	if p1.Blocks[0].Type != ir.Heading || p1.Blocks[0].Text != "Revenue" {
		t.Errorf("sheet name heading: %+v", p1.Blocks[0])
	}
	tbl := p1.Blocks[1]
	if tbl.Type != ir.Table || len(tbl.TableData.Rows) != 3 {
		t.Fatalf("table rows: %+v", tbl.TableData)
	}
	if got := tbl.TableData.Rows[0].Cells[0].CellText(); got != "Quarter" {
		t.Errorf("A1 = %q, want Quarter", got)
	}
	if got := tbl.TableData.Rows[1].Cells[1].CellText(); got != "42000" {
		t.Errorf("B2 = %q, want 42000", got)
	}
	// Rich shared string Q + 1.
	if got := tbl.TableData.Rows[1].Cells[0].CellText(); got != "Q1" {
		t.Errorf("A2 rich text = %q, want Q1", got)
	}
	// Serial 44927 with a builtin date style -> 2023-01-01.
	if got := tbl.TableData.Rows[2].Cells[1].CellText(); got != "2023-01-01" {
		t.Errorf("date cell = %q, want 2023-01-01", got)
	}
}

func TestMergedCellsAndBooleans(t *testing.T) {
	doc := parse(t, buildXLSX(t, map[string]string{
		"xl/workbook.xml":            wbXML,
		"xl/_rels/workbook.xml.rels": wbRels,
		"xl/worksheets/sheet1.xml":   sheet1XML,
		"xl/worksheets/sheet2.xml":   sheet2XML,
		"xl/sharedStrings.xml":       sharedXML,
	}))
	p2 := doc.Pages[1]
	tbl := p2.Blocks[1]
	// Row 1 has one merged cell spanning 2 columns.
	first := tbl.TableData.Rows[0].Cells[0]
	if first.ColSpan != 2 || first.CellText() != "Merged" {
		t.Errorf("merged cell: colspan=%d text=%q", first.ColSpan, first.CellText())
	}
	if len(tbl.TableData.Rows[0].Cells) != 1 {
		t.Errorf("merged row should have 1 visible cell, got %d", len(tbl.TableData.Rows[0].Cells))
	}
	// Row 2 booleans.
	if got := tbl.TableData.Rows[1].Cells[0].CellText(); got != "TRUE" {
		t.Errorf("bool A2 = %q", got)
	}
	if got := tbl.TableData.Rows[1].Cells[1].CellText(); got != "FALSE" {
		t.Errorf("bool B2 = %q", got)
	}
}

func TestParseRef(t *testing.T) {
	cases := map[string][2]int{
		"A1": {0, 0}, "B2": {1, 1}, "Z1": {25, 0}, "AA1": {26, 0}, "AB10": {27, 9},
	}
	for ref, want := range cases {
		col, row, ok := parseRef(ref)
		if !ok || col != want[0] || row != want[1] {
			t.Errorf("%s -> (%d,%d,%v), want (%d,%d)", ref, col, row, ok, want[0], want[1])
		}
	}
	if _, _, ok := parseRef("123"); ok {
		t.Error("bare number should not parse as a ref")
	}
}

func TestEmptyWorkbook(t *testing.T) {
	_, err := New().Parse(context.Background(), buildXLSX(t, map[string]string{
		"xl/workbook.xml": `<workbook><sheets/></workbook>`,
	}))
	if err == nil {
		t.Error("workbook with no sheets should error")
	}
}
