package canonical

import (
	"encoding/json"
	"testing"

	"cognita/internal/ir"
)

func bbox(x, y, w, h float64) *ir.BBox { return &ir.BBox{X: x, Y: y, W: w, H: h} }

func cell(text string) *ir.TableCell {
	return &ir.TableCell{Blocks: []*ir.Block{{Type: ir.Paragraph, Text: text, BBox: bbox(0, 0, 10, 10)}}}
}

// sampleDoc builds a one-page document: a section heading, a paragraph, a 2x2
// table with a header row, a figure (image) and its caption.
func sampleDoc() *ir.Document {
	doc := &ir.Document{
		ID:           "docabc",
		SourceFormat: "pdf",
		Metadata:     ir.Metadata{Title: "Report"},
		Pages: []*ir.Page{{
			Number: 1, Width: 612, Height: 792, Unit: "pt",
			Blocks: []*ir.Block{
				{Type: ir.Heading, Level: 1, Text: "Energy", BBox: bbox(72, 60, 200, 20)},
				{Type: ir.Paragraph, Text: "Body paragraph.", BBox: bbox(72, 90, 400, 16)},
				{Type: ir.Table, BBox: bbox(72, 120, 400, 60), TableData: &ir.TableData{
					HeaderRows: 1,
					Rows: []*ir.TableRow{
						{Cells: []*ir.TableCell{cell("Metric"), cell("CY21")}},
						{Cells: []*ir.TableCell{cell("Fuel"), cell("21")}},
					},
				}},
				{Type: ir.Image, BBox: bbox(72, 200, 200, 120), ImageData: &ir.ImageData{
					Name: "chart", MIME: "image/png", Data: []byte{1, 2, 3}, AltText: "Energy chart",
				}},
				{Type: ir.Caption, Text: "Figure 1. Energy breakdown", BBox: bbox(72, 325, 200, 14)},
			},
		}},
	}
	doc.AssignIDs()
	doc.CollectImages()
	doc.Analyze()
	return doc
}

func findByType(d *Document, typ string) *Element {
	for _, e := range d.Elements {
		if e.Type == typ {
			return e
		}
	}
	return nil
}

func TestAssembleSchemaAndDoc(t *testing.T) {
	c := Assemble(sampleDoc())
	if c.SchemaVersion != "1.0" {
		t.Errorf("schema_version = %q", c.SchemaVersion)
	}
	if c.Document.ID != "docabc" || c.Document.SourceType != "pdf" || c.Document.PageCount != 1 {
		t.Errorf("doc info = %+v", c.Document)
	}
	if len(c.Pages) != 1 || c.Pages[0].ID != "page-001" || c.Pages[0].Number != 1 {
		t.Fatalf("pages = %+v", c.Pages)
	}
}

func TestAssembleSectionHierarchy(t *testing.T) {
	c := Assemble(sampleDoc())
	sec := findByType(c, "section")
	if sec == nil {
		t.Fatal("no section element")
	}
	if sec.Title != "Energy" {
		t.Errorf("section title = %q, want Energy", sec.Title)
	}
	// The heading, paragraph, table, figure and caption all live under the section.
	if len(sec.Children) < 5 {
		t.Errorf("section has %d children, want >=5: %v", len(sec.Children), sec.Children)
	}
	// A paragraph must be grounded to that section (no heading_path string abuse).
	para := findByType(c, "paragraph")
	if para == nil || para.SectionID != sec.ID {
		t.Errorf("paragraph section_id = %v, want %s", para, sec.ID)
	}
	if para.Source == nil || len(para.Source.BlockIDs) == 0 {
		t.Error("paragraph missing source block ids (provenance)")
	}
}

func TestAssembleTableStructured(t *testing.T) {
	c := Assemble(sampleDoc())
	tbl := findByType(c, "table")
	if tbl == nil || tbl.Table == nil {
		t.Fatal("no table element")
	}
	if len(tbl.Table.Columns) != 2 {
		t.Fatalf("columns = %d, want 2", len(tbl.Table.Columns))
	}
	if tbl.Table.Columns[0].Name != "Metric" || tbl.Table.Columns[1].Name != "CY21" {
		t.Errorf("column names = %v", tbl.Table.Columns)
	}
	if len(tbl.Table.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(tbl.Table.Rows))
	}
	dataCell := tbl.Table.Rows[1].Cells[0]
	if dataCell.Text != "Fuel" || dataCell.Row != 1 || dataCell.Column != 0 {
		t.Errorf("cell = %+v", dataCell)
	}
	if dataCell.Source == nil {
		t.Error("cell missing source (cell-level grounding)")
	}
}

func TestAssembleFigureAsset(t *testing.T) {
	c := Assemble(sampleDoc())
	fig := findByType(c, "figure")
	if fig == nil {
		t.Fatal("no figure element")
	}
	if fig.AssetID == "" {
		t.Error("figure has no asset_id")
	}
	if len(c.Assets) != 1 || c.Assets[0].ID != fig.AssetID {
		t.Errorf("assets = %+v, figure.asset_id = %s", c.Assets, fig.AssetID)
	}
	if c.Assets[0].MIME != "image/png" || len(c.Assets[0].Data) == 0 {
		t.Errorf("asset payload wrong: %+v", c.Assets[0])
	}
}

func TestAssembleReadingOrderAndRelationships(t *testing.T) {
	c := Assemble(sampleDoc())
	// prev/next chain over content elements.
	para := findByType(c, "paragraph")
	if para.PrevID == "" || para.NextID == "" {
		t.Errorf("paragraph prev/next = %q/%q", para.PrevID, para.NextID)
	}
	// section contains relationships must exist.
	contains := 0
	for _, r := range c.Relationships {
		if r.Type == "contains" {
			contains++
		}
	}
	if contains < 5 {
		t.Errorf("contains relationships = %d, want >=5", contains)
	}
}

func TestAssembleDeterministic(t *testing.T) {
	a, _ := json.Marshal(Assemble(sampleDoc()))
	b, _ := json.Marshal(Assemble(sampleDoc()))
	if string(a) != string(b) {
		t.Error("assembly is not deterministic across runs")
	}
}

func TestAssembleRegions(t *testing.T) {
	doc := &ir.Document{
		ID: "d", SourceFormat: "pdf",
		Pages: []*ir.Page{{Number: 1, Width: 612, Height: 792, Blocks: []*ir.Block{
			{Type: ir.Paragraph, Text: "Left column text.", BBox: bbox(50, 100, 200, 40), Metadata: map[string]any{"region": 0}},
			{Type: ir.Paragraph, Text: "Right column text.", BBox: bbox(320, 100, 200, 40), Metadata: map[string]any{"region": 1}},
		}}},
	}
	doc.AssignIDs()
	doc.Analyze()
	c := Assemble(doc)

	var regions []*Element
	for _, e := range c.Elements {
		if e.Type == "region" {
			regions = append(regions, e)
		}
	}
	if len(regions) != 2 {
		t.Fatalf("got %d region elements, want 2", len(regions))
	}
	if len(c.Pages[0].Regions) != 2 {
		t.Errorf("page.regions = %v, want 2", c.Pages[0].Regions)
	}
	// Every paragraph carries a region_id pointing at a real region element.
	for _, e := range c.Elements {
		if e.Type == "paragraph" && e.RegionID == "" {
			t.Errorf("paragraph %s has no region_id", e.ID)
		}
	}
}

func TestAssembleFootnote(t *testing.T) {
	doc := &ir.Document{
		ID: "d", SourceFormat: "pdf",
		Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
			{Type: ir.Footnote, Text: "1 A footnote.", BBox: bbox(72, 740, 400, 10), Metadata: map[string]any{"marker": "1"}},
		}}},
	}
	doc.AssignIDs()
	doc.Analyze()
	c := Assemble(doc)
	fn := findByType(c, "footnote")
	if fn == nil {
		t.Fatal("no footnote element")
	}
	if fn.Marker != "1" {
		t.Errorf("footnote marker = %q, want 1", fn.Marker)
	}
}

func TestAssembleFollowsAndPartOf(t *testing.T) {
	c := Assemble(sampleDoc())
	var follows, partOf int
	for _, r := range c.Relationships {
		switch r.Type {
		case "follows":
			follows++
		case "part_of":
			partOf++
		}
	}
	if follows == 0 {
		t.Error("no follows relationships")
	}
	if partOf == 0 {
		t.Error("no part_of relationships")
	}
}
