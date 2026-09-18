package layout

import (
	"testing"

	"cognita/internal/ir"
	"cognita/internal/primitive"
)

func strokePath(pts ...primitive.Point) primitive.Path {
	return primitive.Path{Subpaths: [][]primitive.Point{pts}, Stroke: true, Width: 1, StrokeColor: "#101010"}
}

func analyzePaths(t *testing.T, paths []primitive.Path) *ir.Document {
	t.Helper()
	pd := &primitive.Document{
		Pages: []*primitive.Page{{Number: 1, Width: 612, Height: 792, Paths: paths}},
	}
	doc, err := New().Analyze(pd)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func vectorFigures(doc *ir.Document) []*ir.Block {
	var out []*ir.Block
	for _, p := range doc.Pages {
		for _, b := range p.Blocks {
			if b.Type == ir.Image && b.Metadata != nil && b.Metadata["graphic"] == "vector" {
				out = append(out, b)
			}
		}
	}
	return out
}

func TestVectorFigureRendered(t *testing.T) {
	doc := analyzePaths(t, []primitive.Path{
		strokePath(primitive.Point{X: 100, Y: 100}, primitive.Point{X: 200, Y: 160}),
	})
	figs := vectorFigures(doc)
	if len(figs) != 1 {
		t.Fatalf("got %d vector figures, want 1", len(figs))
	}
	f := figs[0]
	if f.ImageData == nil || len(f.ImageData.Data) == 0 {
		t.Fatal("figure has no rasterized PNG data")
	}
	if f.ImageData.MIME != "image/png" || f.ImageData.Width <= 0 {
		t.Errorf("figure image meta = %+v", f.ImageData)
	}
	if f.BBox == nil || f.BBox.W < 8 {
		t.Errorf("figure bbox = %+v", f.BBox)
	}
}

func TestVectorClusteringSeparatesFarPaths(t *testing.T) {
	// Two graphics far apart must become two figures; strokes within one merge.
	doc := analyzePaths(t, []primitive.Path{
		strokePath(primitive.Point{X: 40, Y: 40}, primitive.Point{X: 90, Y: 80}),
		strokePath(primitive.Point{X: 60, Y: 45}, primitive.Point{X: 45, Y: 85}),
		strokePath(primitive.Point{X: 400, Y: 500}, primitive.Point{X: 470, Y: 560}),
	})
	if n := len(vectorFigures(doc)); n != 2 {
		t.Errorf("got %d figures, want 2 (near paths merge, far one separate)", n)
	}
}

func TestVectorTinyPathIgnored(t *testing.T) {
	doc := analyzePaths(t, []primitive.Path{
		strokePath(primitive.Point{X: 100, Y: 100}, primitive.Point{X: 103, Y: 102}),
	})
	if n := len(vectorFigures(doc)); n != 0 {
		t.Errorf("tiny path produced %d figures, want 0", n)
	}
}
