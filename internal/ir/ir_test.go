package ir

import "testing"

func TestAssignIDs(t *testing.T) {
	doc := &Document{
		Pages: []*Page{
			{
				Number: 1,
				Blocks: []*Block{
					{Type: Heading, Text: "Title"},
					{Type: List, Children: []*Block{
						{Type: ListItem, Text: "one"},
						{Type: ListItem, Text: "two"},
					}},
				},
			},
			{
				Number: 2,
				Blocks: []*Block{{Type: Paragraph, Text: "body", Confidence: 0.5}},
			},
		},
	}
	doc.AssignIDs()

	h := doc.Pages[0].Blocks[0]
	if h.ID != "p1-b0" || h.Page != 1 || h.ReadingOrder != 0 {
		t.Errorf("heading got id=%s page=%d order=%d", h.ID, h.Page, h.ReadingOrder)
	}
	if h.Confidence != 1.0 {
		t.Errorf("zero confidence should default to 1.0, got %v", h.Confidence)
	}
	list := doc.Pages[0].Blocks[1]
	if list.ID != "p1-b1" {
		t.Errorf("list id = %s", list.ID)
	}
	if got := list.Children[1].ID; got != "p1-b3" {
		t.Errorf("second item id = %s, want p1-b3", got)
	}
	p2 := doc.Pages[1].Blocks[0]
	if p2.ID != "p2-b0" {
		t.Errorf("page-2 block id = %s", p2.ID)
	}
	if p2.Confidence != 0.5 {
		t.Errorf("existing confidence must be preserved, got %v", p2.Confidence)
	}
}

func TestCollectImages(t *testing.T) {
	doc := &Document{Pages: []*Page{{
		Number: 1,
		Blocks: []*Block{
			{Type: Paragraph, Text: "before"},
			{Type: Image, BBox: &BBox{X: 10, Y: 20, W: 100, H: 50},
				ImageData: &ImageData{Name: "fig1", MIME: "image/png", Width: 200, Height: 100, Data: []byte{1, 2}}},
			{Type: List, Children: []*Block{
				{Type: Image, ImageData: &ImageData{Name: "nested", Data: []byte{3}}},
			}},
		},
	}}}
	doc.AssignIDs()
	doc.CollectImages()

	p := doc.Pages[0]
	if len(p.Images) != 2 {
		t.Fatalf("want 2 collected images, got %+v", p.Images)
	}
	first := p.Images[0]
	if first.ID != "p1-img0" || first.Name != "fig1" || first.MIME != "image/png" {
		t.Errorf("first entry: %+v", first)
	}
	if len(first.Data) != 2 || first.BBox == nil || first.BBox.W != 100 {
		t.Errorf("payload/bbox lost: %+v", first)
	}
	imgBlock := p.Blocks[1]
	if imgBlock.ImageRef != "p1-img0" || first.BlockID != imgBlock.ID {
		t.Errorf("cross-references wrong: ref=%s blockID=%s", imgBlock.ImageRef, first.BlockID)
	}
	if imgBlock.ImageData.Data != nil {
		t.Error("block still carries the payload")
	}
	if imgBlock.ImageData.Name != "fig1" || imgBlock.ImageData.Width != 200 {
		t.Errorf("block metadata lost: %+v", imgBlock.ImageData)
	}
	if p.Images[1].ID != "p1-img1" || len(p.Images[1].Data) != 1 {
		t.Errorf("nested image: %+v", p.Images[1])
	}
	if got := p.ImageByRef("p1-img1"); got == nil || got.Name != "nested" {
		t.Errorf("ImageByRef: %+v", got)
	}

	// Idempotent: collecting again must not duplicate entries.
	doc.CollectImages()
	if len(p.Images) != 2 {
		t.Errorf("re-collection duplicated entries: %d", len(p.Images))
	}
}

func TestStripImageData(t *testing.T) {
	doc := &Document{Pages: []*Page{{
		Number:  1,
		Preview: &ImageData{MIME: "image/png", Width: 10, Height: 20, Data: []byte{9, 9}},
		Blocks: []*Block{
			{Type: Image, ImageData: &ImageData{Name: "a", MIME: "image/jpeg", Data: []byte{1, 2, 3}}},
			{Type: List, Children: []*Block{
				{Type: Image, ImageData: &ImageData{Data: []byte{4}}},
			}},
			{Type: Table, TableData: &TableData{Rows: []*TableRow{{Cells: []*TableCell{
				{Blocks: []*Block{{Type: Image, ImageData: &ImageData{Data: []byte{5}}}}},
			}}}}},
		},
	}}}

	stripped := doc.StripImageData()

	// Every payload gone from the copy; metadata retained.
	p := stripped.Pages[0]
	if p.Preview.Data != nil || p.Preview.Width != 10 || p.Preview.MIME != "image/png" {
		t.Errorf("preview: %+v", p.Preview)
	}
	if p.Blocks[0].ImageData.Data != nil || p.Blocks[0].ImageData.Name != "a" {
		t.Errorf("image block: %+v", p.Blocks[0].ImageData)
	}
	if p.Blocks[1].Children[0].ImageData.Data != nil {
		t.Error("nested child image not stripped")
	}
	if p.Blocks[2].TableData.Rows[0].Cells[0].Blocks[0].ImageData.Data != nil {
		t.Error("table cell image not stripped")
	}

	// The original document must be untouched.
	orig := doc.Pages[0]
	if len(orig.Preview.Data) != 2 || len(orig.Blocks[0].ImageData.Data) != 3 ||
		len(orig.Blocks[1].Children[0].ImageData.Data) != 1 ||
		len(orig.Blocks[2].TableData.Rows[0].Cells[0].Blocks[0].ImageData.Data) != 1 {
		t.Error("StripImageData mutated the original document")
	}
}

func TestPlainText(t *testing.T) {
	b := &Block{
		Type: Table,
		TableData: &TableData{Rows: []*TableRow{
			{Cells: []*TableCell{
				{Blocks: []*Block{{Type: Paragraph, Text: "a"}}},
				{Blocks: []*Block{{Type: Paragraph, Text: "b"}}},
			}},
		}},
	}
	if got := b.PlainText(); got != "a\tb\n" {
		t.Errorf("table plain text = %q", got)
	}

	list := &Block{Type: List, Children: []*Block{
		{Type: ListItem, Text: "one"},
		{Type: ListItem, Text: "two"},
	}}
	if got := list.PlainText(); got != "one\ntwo" {
		t.Errorf("list plain text = %q", got)
	}
}
