package render

import (
	"bytes"
	"context"
	"image/png"
	"reflect"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/ocr"
)

func inkFraction(data []byte, t *testing.T) float64 {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("output is not valid PNG: %v", err)
	}
	b := img.Bounds()
	ink, total := 0, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			total++
			if r < 0xC000 || g < 0xC000 || bl < 0xC000 {
				ink++
			}
		}
	}
	return float64(ink) / float64(total)
}

func TestPreviewPassthrough(t *testing.T) {
	original := []byte{1, 2, 3, 4}
	p := &ir.Page{Number: 1, Preview: &ir.ImageData{MIME: "image/jpeg", Data: original}}
	data, mime, err := Page(p, Options{}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/jpeg" || !bytes.Equal(data, original) {
		t.Errorf("original raster must pass through verbatim; mime=%s", mime)
	}
}

func TestGeometricRender(t *testing.T) {
	p := &ir.Page{
		Number: 1, Width: 612, Height: 792, Unit: "pt",
		Blocks: []*ir.Block{
			{Type: ir.Heading, Level: 1, Text: "Title Here",
				BBox: &ir.BBox{X: 72, Y: 72, W: 400, H: 30}, Style: &ir.Style{FontSize: 24}},
			{Type: ir.Paragraph, Text: strings.Repeat("body words ", 20),
				BBox: &ir.BBox{X: 72, Y: 130, W: 468, H: 100}, Style: &ir.Style{FontSize: 11}},
			{Type: ir.Table, BBox: &ir.BBox{X: 72, Y: 300, W: 300, H: 60},
				TableData: &ir.TableData{Rows: []*ir.TableRow{
					{Cells: []*ir.TableCell{cell("a"), cell("b")}},
					{Cells: []*ir.TableCell{cell("c"), cell("d")}},
				}}},
		},
	}
	res := Page(p, Options{})
	data, mime, err := res.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/png" {
		t.Fatalf("mime %s", mime)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 1224 || img.Bounds().Dy() != 1584 {
		t.Errorf("canvas %v, want 1224x1584 (612x792 @2x)", img.Bounds())
	}
	if f := inkFraction(data, t); f < 0.005 || f > 0.5 {
		t.Errorf("ink fraction %v looks wrong (empty or solid page)", f)
	}
}

func TestFlowRenderDOCXStyle(t *testing.T) {
	p := &ir.Page{ // no dimensions, no bboxes — like DOCX output
		Number: 1,
		Blocks: []*ir.Block{
			{Type: ir.Heading, Level: 1, Text: "Quarterly Report"},
			{Type: ir.Paragraph, Text: strings.Repeat("Revenue grew strongly this quarter. ", 8)},
			{Type: ir.List, Metadata: map[string]any{"ordered": false}, Children: []*ir.Block{
				{Type: ir.ListItem, Text: "first item"},
				{Type: ir.ListItem, Text: "second item"},
			}},
			{Type: ir.Table, TableData: &ir.TableData{Rows: []*ir.TableRow{
				{Cells: []*ir.TableCell{cell("Metric"), cell("Value")}},
				{Cells: []*ir.TableCell{cell("Revenue"), cell("42")}},
			}}},
		},
	}
	data, mime, err := Page(p, Options{}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/png" {
		t.Fatalf("mime %s", mime)
	}
	img, _ := png.Decode(bytes.NewReader(data))
	if img.Bounds().Dx() != int(flowPageW*2) {
		t.Errorf("flow width %d", img.Bounds().Dx())
	}
	if f := inkFraction(data, t); f < 0.003 {
		t.Errorf("flow page looks empty (ink %v)", f)
	}
}

// TestRenderedPageIsMachineReadable closes the loop: a page drawn by the
// renderer must be readable by the built-in OCR engine, proving that real
// content (not noise) lands on the canvas.
func TestRenderedPageIsMachineReadable(t *testing.T) {
	p := &ir.Page{
		Number: 1, Width: 400, Height: 200, Unit: "pt",
		Blocks: []*ir.Block{{
			Type: ir.Paragraph, Text: "RENDER LOOP OK",
			BBox:  &ir.BBox{X: 20, Y: 40, W: 360, H: 60},
			Style: &ir.Style{FontSize: 20},
		}},
	}
	res := Page(p, Options{Scale: 2})
	got, err := ocr.NewBuiltin().Recognize(context.Background(), res.Image)
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	for _, w := range got.Words {
		words = append(words, w.Text)
	}
	if joined := strings.Join(words, " "); joined != "RENDER LOOP OK" {
		t.Errorf("OCR read back %q", joined)
	}
}

func TestDeterminism(t *testing.T) {
	p := &ir.Page{Number: 1, Blocks: []*ir.Block{
		{Type: ir.Heading, Level: 2, Text: "Same"},
		{Type: ir.Paragraph, Text: "Every render must be identical."},
	}}
	a, _, _ := Page(p, Options{}).Encode()
	b, _, _ := Page(p, Options{}).Encode()
	if !reflect.DeepEqual(a, b) {
		t.Error("non-deterministic rendering")
	}
}

func TestEmptyPage(t *testing.T) {
	data, mime, err := Page(&ir.Page{Number: 1}, Options{}).Encode()
	if err != nil || mime != "image/png" || len(data) == 0 {
		t.Fatalf("empty page: %v %s %d bytes", err, mime, len(data))
	}
}

func cell(s string) *ir.TableCell {
	return &ir.TableCell{Blocks: []*ir.Block{{Type: ir.Paragraph, Text: s}}}
}
