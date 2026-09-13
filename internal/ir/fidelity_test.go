package ir

import "testing"

func TestFidelityHighForCleanDoc(t *testing.T) {
	d := &Document{
		Pages: []*Page{{
			Number: 1, Width: 600, Height: 800,
			Blocks: []*Block{
				{Type: Heading, Level: 1, Text: "Title", Confidence: 1, BBox: &BBox{X: 10, Y: 10, W: 580, H: 40}},
				{Type: Paragraph, Text: "Body text here.", Confidence: 1, BBox: &BBox{X: 10, Y: 60, W: 580, H: 400}},
			},
		}},
	}
	d.AssignIDs()
	d.Analyze()
	rep := d.Fidelity()
	if rep.Grade != "high" {
		t.Errorf("grade = %q (score %.2f), want high", rep.Grade, rep.Score)
	}
	if rep.Summary.AvgConfidence != 1 {
		t.Errorf("avg confidence = %v, want 1", rep.Summary.AvgConfidence)
	}
	if len(rep.Pages) != 1 || rep.Pages[0].Reconstruction != "bitmap_fallback" {
		t.Errorf("born-digital without fonts should be bitmap_fallback, got %+v", rep.Pages)
	}
}

func TestFidelityEmbeddedFontsReconstruction(t *testing.T) {
	d := &Document{
		Fonts: []*FontProgram{{Ref: "F1", Format: "truetype", Data: []byte("x")}},
		Pages: []*Page{{
			Number: 1, Width: 600, Height: 800,
			Blocks:   []*Block{{Type: Paragraph, Text: "hi", Confidence: 1, BBox: &BBox{X: 0, Y: 0, W: 600, H: 800}}},
			TextRuns: []*TextRun{{X: 10, Baseline: 20, FontSize: 12, FontRef: "F1", Text: "hi"}},
		}},
	}
	d.AssignIDs()
	rep := d.Fidelity()
	if rep.Pages[0].Reconstruction != "embedded_fonts" {
		t.Errorf("reconstruction = %q, want embedded_fonts", rep.Pages[0].Reconstruction)
	}
	if rep.Summary.Reconstructable != 1 {
		t.Errorf("reconstructable = %v, want 1", rep.Summary.Reconstructable)
	}
	if rep.Summary.UnresolvedFonts != 0 {
		t.Errorf("unresolved fonts = %d, want 0", rep.Summary.UnresolvedFonts)
	}
}

func TestFidelityUnresolvedFontRun(t *testing.T) {
	d := &Document{
		// No Fonts, but a run references one.
		Pages: []*Page{{
			Number: 1, Width: 600, Height: 800,
			Blocks:   []*Block{{Type: Paragraph, Text: "hi", Confidence: 1}},
			TextRuns: []*TextRun{{X: 10, Baseline: 20, FontSize: 12, FontRef: "MISSING", Text: "hi"}},
		}},
	}
	d.AssignIDs()
	rep := d.Fidelity()
	if rep.Summary.UnresolvedFonts != 1 {
		t.Errorf("unresolved fonts = %d, want 1", rep.Summary.UnresolvedFonts)
	}
	if rep.Pages[0].Reconstruction != "bitmap_fallback" {
		t.Errorf("reconstruction = %q, want bitmap_fallback", rep.Pages[0].Reconstruction)
	}
}

func TestFidelityScannedNoTextIssue(t *testing.T) {
	d := &Document{
		Pages: []*Page{{
			Number:  1,
			Preview: &ImageData{MIME: "image/png", Data: []byte{1, 2, 3}},
			// No blocks/text: OCR yielded nothing.
		}},
	}
	rep := d.Fidelity()
	var found bool
	for _, is := range rep.Issues {
		if is.Code == "scanned_no_text" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a scanned_no_text issue; issues=%+v", rep.Issues)
	}
	if rep.Pages[0].Reconstruction != "original_raster" {
		t.Errorf("scanned page should report original_raster, got %q", rep.Pages[0].Reconstruction)
	}
}

func TestFidelityBrokenEdgeLowersScore(t *testing.T) {
	d := &Document{
		Pages: []*Page{{
			Number: 1, Width: 600, Height: 800,
			Blocks: []*Block{{Type: Paragraph, Text: "x", Confidence: 1, BBox: &BBox{X: 0, Y: 0, W: 600, H: 800}}},
		}},
		Edges: []Edge{{From: "p1-b0", To: "p9-b9", Type: "reference"}},
	}
	d.AssignIDs()
	rep := d.Fidelity()
	if rep.Summary.BrokenEdges != 1 {
		t.Errorf("broken edges = %d, want 1", rep.Summary.BrokenEdges)
	}
	var found bool
	for _, is := range rep.Issues {
		if is.Code == "broken_edge" {
			found = true
		}
	}
	if !found {
		t.Error("expected a broken_edge issue")
	}
}

func TestFidelityLowConfidence(t *testing.T) {
	d := &Document{
		Pages: []*Page{{
			Number: 1, Width: 600, Height: 800,
			Blocks: []*Block{
				{Type: Paragraph, Text: "blurry", Confidence: 0.2, BBox: &BBox{X: 0, Y: 0, W: 600, H: 800}},
			},
		}},
	}
	d.AssignIDs()
	rep := d.Fidelity()
	if rep.Summary.LowConfidence != 1 {
		t.Errorf("low confidence blocks = %d, want 1", rep.Summary.LowConfidence)
	}
	if rep.Grade == "high" {
		t.Errorf("a 0.2-confidence doc should not grade high (score %.2f)", rep.Score)
	}
}
