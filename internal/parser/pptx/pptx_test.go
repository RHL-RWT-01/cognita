package pptx

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func buildPPTX(t *testing.T, parts map[string]string) []byte {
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

const presXML = `<?xml version="1.0"?>
<p:presentation xmlns:p="p" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <p:sldIdLst>
    <p:sldId id="256" r:id="rId1"/>
    <p:sldId id="257" r:id="rId2"/>
  </p:sldIdLst>
</p:presentation>`

const presRels = `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://.../slide" Target="slides/slide1.xml"/>
  <Relationship Id="rId2" Type="http://.../slide" Target="slides/slide2.xml"/>
</Relationships>`

// slide1: a title placeholder and a body with a nested bullet list.
const slide1XML = `<?xml version="1.0"?>
<p:sld xmlns:p="p" xmlns:a="a">
  <p:cSld><p:spTree>
    <p:sp>
      <p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
      <p:txBody><a:p><a:r><a:t>Roadmap</a:t></a:r></a:p></p:txBody>
    </p:sp>
    <p:sp>
      <p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr>
      <p:txBody>
        <a:p><a:r><a:t>Phase one</a:t></a:r></a:p>
        <a:p><a:pPr lvl="1"/><a:r><a:t>sub item</a:t></a:r></a:p>
        <a:p><a:r><a:t>Phase two</a:t></a:r></a:p>
      </p:txBody>
    </p:sp>
  </p:spTree></p:cSld>
</p:sld>`

// slide2: a table.
const slide2XML = `<?xml version="1.0"?>
<p:sld xmlns:p="p" xmlns:a="a">
  <p:cSld><p:spTree>
    <p:graphicFrame><a:graphic><a:graphicData><a:tbl>
      <a:tr><a:tc><a:txBody><a:p><a:r><a:t>H1</a:t></a:r></a:p></a:txBody></a:tc>
             <a:tc><a:txBody><a:p><a:r><a:t>H2</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
      <a:tr><a:tc><a:txBody><a:p><a:r><a:t>a</a:t></a:r></a:p></a:txBody></a:tc>
             <a:tc><a:txBody><a:p><a:r><a:t>b</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
    </a:tbl></a:graphicData></a:graphic></p:graphicFrame>
  </p:spTree></p:cSld>
</p:sld>`

func parseDoc(t *testing.T, data []byte) *ir.Document {
	t.Helper()
	res, err := New().Parse(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	return res.Document
}

func TestSlidesToPages(t *testing.T) {
	doc := parseDoc(t, buildPPTX(t, map[string]string{
		"ppt/presentation.xml":            presXML,
		"ppt/_rels/presentation.xml.rels": presRels,
		"ppt/slides/slide1.xml":           slide1XML,
		"ppt/slides/slide2.xml":           slide2XML,
		"docProps/core.xml":               `<cp:coreProperties xmlns:cp="x" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Deck</dc:title></cp:coreProperties>`,
	}))

	if doc.SourceFormat != ir.FormatPPTX || doc.Metadata.PageCount != 2 {
		t.Fatalf("doc: format=%s pages=%d", doc.SourceFormat, doc.Metadata.PageCount)
	}
	if doc.Metadata.Title != "Deck" {
		t.Errorf("title = %q", doc.Metadata.Title)
	}

	// Slide 1: heading + nested list.
	p1 := doc.Pages[0]
	if p1.Blocks[0].Type != ir.Heading || p1.Blocks[0].Text != "Roadmap" {
		t.Fatalf("title block: %+v", p1.Blocks[0])
	}
	list := p1.Blocks[1]
	if list.Type != ir.List {
		t.Fatalf("body should be a list, got %s", list.Type)
	}
	if len(list.Children) != 3 {
		// two top-level items + nested list attaches under the first
		var top, nested int
		for _, c := range list.Children {
			if c.Type == ir.ListItem {
				top++
			}
		}
		for _, c := range list.Children {
			for _, cc := range c.Children {
				if cc.Type == ir.List {
					nested++
				}
			}
		}
		if top != 2 || nested != 1 {
			t.Errorf("list shape: top=%d nested=%d children=%d", top, nested, len(list.Children))
		}
	}

	// Slide 2: table 2x2.
	p2 := doc.Pages[1]
	tbl := p2.Blocks[0]
	if tbl.Type != ir.Table || len(tbl.TableData.Rows) != 2 {
		t.Fatalf("table: %+v", tbl)
	}
	if tbl.TableData.Rows[0].Cells[0].CellText() != "H1" {
		t.Errorf("cell H1 = %q", tbl.TableData.Rows[0].Cells[0].CellText())
	}
}

func TestSlideImage(t *testing.T) {
	slideRels := `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId5" Type="http://.../image" Target="../media/image1.png"/>
</Relationships>`
	slideImg := `<?xml version="1.0"?>
<p:sld xmlns:p="p" xmlns:a="a" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <p:cSld><p:spTree>
    <p:pic>
      <p:nvPicPr><p:cNvPr descr="a chart"/></p:nvPicPr>
      <p:blipFill><a:blip r:embed="rId5"/></p:blipFill>
    </p:pic>
  </p:spTree></p:cSld>
</p:sld>`
	oneSlideRels := `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://.../slide" Target="slides/slide1.xml"/>
</Relationships>`
	onePres := `<?xml version="1.0"?>
<p:presentation xmlns:p="p" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst>
</p:presentation>`

	doc := parseDoc(t, buildPPTX(t, map[string]string{
		"ppt/presentation.xml":             onePres,
		"ppt/_rels/presentation.xml.rels":  oneSlideRels,
		"ppt/slides/slide1.xml":            slideImg,
		"ppt/slides/_rels/slide1.xml.rels": slideRels,
		"ppt/media/image1.png":             "\x89PNG\r\n\x1a\nFAKE",
	}))
	img := doc.Pages[0].Blocks[0]
	if img.Type != ir.Image || img.ImageData.Name != "image1.png" || img.ImageData.MIME != "image/png" {
		t.Fatalf("image block: %+v", img)
	}
	if img.ImageData.AltText != "a chart" {
		t.Errorf("alt text = %q", img.ImageData.AltText)
	}
	if len(img.ImageData.Data) == 0 {
		t.Error("image bytes not embedded")
	}
}

func TestEmptyPresentation(t *testing.T) {
	_, err := New().Parse(context.Background(), buildPPTX(t, map[string]string{
		"ppt/presentation.xml": `<p:presentation xmlns:p="p"><p:sldIdLst/></p:presentation>`,
	}))
	if err == nil {
		t.Error("presentation with no slides should error")
	}
}
