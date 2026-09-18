package pdf

import "testing"

// vectorContent draws: a diagonal stroked line, a filled Bézier curve, a
// stroked rectangle (table-cell border), and a thin filled bar (a rule).
func vectorContent() string {
	return "q 2 w 0.1 0.1 0.1 RG 100 100 m 200 200 l S Q\n" +
		"0.2 0.4 0.6 rg 100 400 m 150 500 200 500 250 400 c f\n" +
		"0.5 0.5 0.5 RG 50 50 120 40 re S\n" +
		"0 0 0 rg 60 300 200 2 re f\n"
}

func TestVectorPathCapture(t *testing.T) {
	pd := parsePrimitives(t, singlePage(vectorContent()))
	page := pd.Pages[0]
	if len(page.Paths) != 2 {
		t.Fatalf("got %d vector paths, want 2 (diagonal + curve; axis-aligned rects excluded)", len(page.Paths))
	}
	var fills, strokes int
	for _, p := range page.Paths {
		if p.Fill && !p.Stroke {
			fills++
		}
		if p.Stroke && !p.Fill {
			strokes++
		}
	}
	if fills != 1 || strokes != 1 {
		t.Errorf("fills=%d strokes=%d, want 1 and 1", fills, strokes)
	}
}

func TestStrokedRectGridLines(t *testing.T) {
	pd := parsePrimitives(t, singlePage(vectorContent()))
	page := pd.Pages[0]
	// The stroked 120x40 rectangle must yield left/right vertical rules and
	// top/bottom horizontal rules for table detection.
	var tallVRule, wideRule bool
	for _, v := range page.VRules {
		if v.H > 30 && v.H < 50 {
			tallVRule = true
		}
	}
	for _, r := range page.Rules {
		if r.W > 100 && r.W < 140 {
			wideRule = true
		}
	}
	if !tallVRule {
		t.Errorf("no vertical grid line from stroked rectangle; vrules=%d", len(page.VRules))
	}
	if !wideRule {
		t.Errorf("no horizontal grid line from stroked rectangle; rules=%d", len(page.Rules))
	}
}

func TestAxisAlignedNotVectorArt(t *testing.T) {
	// A page of only axis-aligned rules must produce no vector paths.
	pd := parsePrimitives(t, singlePage("0 0 0 rg 60 300 200 2 re f\n50 50 120 40 re S\n"))
	if n := len(pd.Pages[0].Paths); n != 0 {
		t.Errorf("axis-aligned graphics produced %d vector paths, want 0", n)
	}
}
