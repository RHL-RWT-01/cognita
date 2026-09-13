package layout

import (
	"testing"

	"github.com/cognita/cognita/internal/primitive"
)

func TestLayoutCarriesFontsAndRuns(t *testing.T) {
	pd := &primitive.Document{
		Fonts: []primitive.FontProgram{{Ref: "ABC+Font", Format: "truetype", Data: []byte("fontbytes")}},
		Pages: []*primitive.Page{{
			Number: 1, Width: 612, Height: 792,
			Fragments: []primitive.Fragment{
				{Text: "Title", X: 72, Y: 80, Baseline: 100, Width: 100, Height: 20, FontName: "Font", FontRef: "ABC+Font", FontSize: 18, Color: "#000000"},
				{Text: "body text", X: 72, Y: 120, Baseline: 138, Width: 200, Height: 14, FontName: "Font", FontRef: "ABC+Font", FontSize: 11},
			},
		}},
	}

	doc, err := New().Analyze(pd)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(doc.Fonts) != 1 || doc.Fonts[0].Ref != "ABC+Font" || len(doc.Fonts[0].Data) == 0 {
		t.Fatalf("fonts not carried: %+v", doc.Fonts)
	}
	runs := doc.Pages[0].TextRuns
	if len(runs) != 2 {
		t.Fatalf("expected 2 text runs, got %d", len(runs))
	}
	if runs[0].Text != "Title" || runs[0].Baseline != 100 || runs[0].FontRef != "ABC+Font" || runs[0].FontSize != 18 {
		t.Errorf("run[0] not preserved: %+v", runs[0])
	}
}

func TestLayoutSkipsRunsWithoutEmbeddedFonts(t *testing.T) {
	pd := &primitive.Document{
		Pages: []*primitive.Page{{
			Number: 1, Width: 612, Height: 792,
			Fragments: []primitive.Fragment{
				{Text: "hello", X: 72, Y: 80, Baseline: 100, Width: 50, Height: 12, FontName: "Helvetica", FontSize: 12},
			},
		}},
	}
	doc, err := New().Analyze(pd)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(doc.Fonts) != 0 {
		t.Errorf("expected no fonts, got %d", len(doc.Fonts))
	}
	if len(doc.Pages[0].TextRuns) != 0 {
		t.Errorf("no embedded fonts -> no text runs, got %d", len(doc.Pages[0].TextRuns))
	}
}
