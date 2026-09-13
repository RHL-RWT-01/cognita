package ir

import "testing"

func TestAnalyzeStatsOutlineDiagnostics(t *testing.T) {
	doc := &Document{
		Metadata: Metadata{Custom: map[string]any{"ocr_engine": "tesseract"}},
		Pages: []*Page{{Number: 1, Blocks: []*Block{
			{ID: "p1-b0", Type: Heading, Level: 1, Text: "Intro", Confidence: 1},
			{ID: "p1-b1", Type: Paragraph, Text: "Hello world foo bar baz", Confidence: 1},
			{ID: "p1-b2", Type: Heading, Level: 2, Text: "Details", Confidence: 1},
			{ID: "p1-b3", Type: Paragraph, Text: "Uncertain text", Confidence: 0.4},
			{ID: "p1-b4", Type: Table, Confidence: 0.9, TableData: &TableData{}},
		}}},
	}
	doc.Analyze()

	st := doc.Metadata.Stats
	if st == nil {
		t.Fatal("stats not computed")
	}
	if st.HeadingCount != 2 || st.TableCount != 1 {
		t.Fatalf("counts wrong: %+v", st)
	}
	if !st.HasOCR {
		t.Error("HasOCR should be true when ocr_engine is set")
	}
	if st.WordCount < 6 {
		t.Errorf("word count too low: %d", st.WordCount)
	}
	if st.TokenEstimate == 0 {
		t.Error("token estimate should be > 0")
	}

	// Outline: Intro (root) -> Details (child).
	if len(doc.Outline) != 1 || doc.Outline[0].Title != "Intro" {
		t.Fatalf("outline root wrong: %+v", doc.Outline)
	}
	if len(doc.Outline[0].Children) != 1 || doc.Outline[0].Children[0].Title != "Details" {
		t.Fatalf("outline nesting wrong: %+v", doc.Outline[0])
	}

	// Diagnostic: low confidence on p1-b3.
	var low bool
	for _, d := range doc.Diagnostics {
		if d.Code == "low_confidence" && d.BlockID == "p1-b3" {
			low = true
		}
	}
	if !low {
		t.Errorf("expected low_confidence diagnostic, got %+v", doc.Diagnostics)
	}
}

func TestAnalyzeScannedNoText(t *testing.T) {
	doc := &Document{Pages: []*Page{{
		Number:  1,
		Preview: &ImageData{MIME: "image/png"},
		Blocks:  []*Block{},
	}}}
	doc.Analyze()
	var scanned, none bool
	for _, d := range doc.Diagnostics {
		if d.Code == "scanned_no_text" {
			scanned = true
		}
		if d.Code == "no_text" {
			none = true
		}
	}
	if !scanned || !none {
		t.Fatalf("expected scanned_no_text and no_text, got %+v", doc.Diagnostics)
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Hello, World! 2": "hello-world-2",
		"  Spaced  Out  ": "spaced-out",
		"Section 1.2.3":   "section-1-2-3",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}
