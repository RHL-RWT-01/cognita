package ir

// Fidelity verification is the compiler's "did the reconstruction succeed?"
// pass. It scores, deterministically and from the IR alone, how faithfully the
// document was reverse-engineered: how confident the extraction is, how much of
// each page is accounted for, whether every page can be reconstructed (from its
// original raster or its embedded fonts), and whether the graph is internally
// consistent (edges and outline refs resolve). The result is a 0..1 score plus
// the concrete issues that hold it back — a quality gate for AI pipelines.

// FidelityReport is the whole-document reconstruction quality report.
type FidelityReport struct {
	Score   float64         `json:"score"` // 0..1, higher is better
	Grade   string          `json:"grade"` // "high" | "medium" | "low"
	Summary FidelitySummary `json:"summary"`
	Pages   []PageFidelity  `json:"pages"`
	Issues  []FidelityIssue `json:"issues,omitempty"`
}

// FidelitySummary aggregates the document-level signals.
type FidelitySummary struct {
	PageCount        int     `json:"page_count"`
	BlockCount       int     `json:"block_count"`
	AvgConfidence    float64 `json:"avg_confidence"`
	GeometryCoverage float64 `json:"geometry_coverage"` // fraction of blocks carrying a bbox
	Reconstructable  float64 `json:"reconstructable"`   // fraction of pages fully reconstructable
	LowConfidence    int     `json:"low_confidence_blocks"`
	BrokenEdges      int     `json:"broken_edges"`
	BrokenOutline    int     `json:"broken_outline_refs"`
	UnresolvedFonts  int     `json:"unresolved_font_runs"`
}

// PageFidelity is the per-page breakdown.
type PageFidelity struct {
	Page           int     `json:"page"`
	Score          float64 `json:"score"`
	Blocks         int     `json:"blocks"`
	AvgConfidence  float64 `json:"avg_confidence"`
	AreaCoverage   float64 `json:"area_coverage"`  // bbox area / page area (geometry pages)
	Reconstruction string  `json:"reconstruction"` // original_raster|embedded_fonts|bitmap_fallback|empty
}

// FidelityIssue is one concrete finding that lowers fidelity.
type FidelityIssue struct {
	Code    string `json:"code"`
	Page    int    `json:"page,omitempty"`
	BlockID string `json:"block_id,omitempty"`
	Detail  string `json:"detail"`
}

const maxFidelityIssues = 200

// Fidelity computes the reconstruction fidelity report for the document.
func (d *Document) Fidelity() FidelityReport {
	idSet := d.blockIDSet()
	fontSet := map[string]bool{}
	for _, f := range d.Fonts {
		if f != nil {
			fontSet[f.Ref] = true
		}
	}

	var rep FidelityReport
	var issues []FidelityIssue
	addIssue := func(is FidelityIssue) {
		if len(issues) < maxFidelityIssues {
			issues = append(issues, is)
		}
	}

	var (
		totalBlocks  int
		confSum      float64
		confN        int
		withBBox     int
		reconSum     float64
		pageScoreSum float64
		lowConf      int
		unresolved   int
	)

	for _, p := range d.Pages {
		pf := PageFidelity{Page: p.Number}
		var (
			pConfSum  float64
			pConfN    int
			pArea     float64
			pWithBBox int
			pBlocks   int
			hasText   bool
		)
		walkPageBlocks(p, func(b *Block) {
			pBlocks++
			totalBlocks++
			pConfSum += b.Confidence
			pConfN++
			confSum += b.Confidence
			confN++
			if b.Confidence > 0 && b.Confidence < 0.5 {
				lowConf++
				addIssue(FidelityIssue{Code: "low_confidence", Page: p.Number, BlockID: b.ID,
					Detail: "block confidence below 0.5"})
			}
			if b.BBox != nil {
				withBBox++
				pWithBBox++
				pArea += b.BBox.W * b.BBox.H
			}
			if b.Text != "" {
				hasText = true
			}
		})

		pf.Blocks = pBlocks
		if pConfN > 0 {
			pf.AvgConfidence = round2(pConfSum / float64(pConfN))
		}
		coverage := 1.0
		geometryPage := p.Width > 0 && p.Height > 0 && pWithBBox*2 >= pBlocks && pBlocks > 0
		if geometryPage {
			coverage = pArea / (p.Width * p.Height)
			if coverage > 1 {
				coverage = 1
			}
		}
		pf.AreaCoverage = round2(coverage)

		// Reconstruction capability.
		var recon float64
		switch {
		case p.Preview != nil && len(p.Preview.Data) > 0:
			pf.Reconstruction = "original_raster"
			recon = 1
		case len(p.TextRuns) > 0:
			resolved, total := 0, 0
			for _, run := range p.TextRuns {
				total++
				if run != nil && fontSet[run.FontRef] {
					resolved++
				} else {
					unresolved++
				}
			}
			if resolved > 0 {
				pf.Reconstruction = "embedded_fonts"
				recon = float64(resolved) / float64(total)
			} else {
				pf.Reconstruction = "bitmap_fallback"
				recon = 0.75
			}
		case hasText:
			pf.Reconstruction = "bitmap_fallback"
			recon = 0.75
		default:
			pf.Reconstruction = "empty"
			recon = 0
			if p.Preview == nil {
				addIssue(FidelityIssue{Code: "empty_page", Page: p.Number,
					Detail: "page has no extractable text and no raster"})
			}
		}
		if p.Preview != nil && len(p.Preview.Data) > 0 && !hasText {
			addIssue(FidelityIssue{Code: "scanned_no_text", Page: p.Number,
				Detail: "scanned page yielded no text (OCR gap)"})
		}
		reconSum += recon

		// Per-page score: confidence dominates, then reconstruction, then a
		// small coverage term.
		conf := 1.0
		if pConfN > 0 {
			conf = pConfSum / float64(pConfN)
		}
		pf.Score = round2(0.5*conf + 0.4*recon + 0.1*coverage)
		pageScoreSum += 0.5*conf + 0.4*recon + 0.1*coverage
		rep.Pages = append(rep.Pages, pf)
	}

	// Structural integrity: edges and outline refs must resolve.
	broken := 0
	for _, e := range d.Edges {
		if !idSet[e.From] || !idSet[e.To] {
			broken++
			addIssue(FidelityIssue{Code: "broken_edge",
				Detail: "edge references a missing block: " + e.From + " -> " + e.To})
		}
	}
	brokenOutline := 0
	var walkOutline func(nodes []*OutlineNode)
	walkOutline = func(nodes []*OutlineNode) {
		for _, n := range nodes {
			if n.BlockID != "" && !idSet[n.BlockID] {
				brokenOutline++
				addIssue(FidelityIssue{Code: "broken_outline_ref", BlockID: n.BlockID,
					Detail: "outline entry references a missing block"})
			}
			walkOutline(n.Children)
		}
	}
	walkOutline(d.Outline)

	rep.Summary = FidelitySummary{
		PageCount:       len(d.Pages),
		BlockCount:      totalBlocks,
		LowConfidence:   lowConf,
		BrokenEdges:     broken,
		BrokenOutline:   brokenOutline,
		UnresolvedFonts: unresolved,
	}
	if confN > 0 {
		rep.Summary.AvgConfidence = round2(confSum / float64(confN))
	}
	if totalBlocks > 0 {
		rep.Summary.GeometryCoverage = round2(float64(withBBox) / float64(totalBlocks))
	}
	if len(d.Pages) > 0 {
		rep.Summary.Reconstructable = round2(reconSum / float64(len(d.Pages)))
	}

	// Overall score: mean page score, penalized for structural breaks.
	score := 0.0
	if len(d.Pages) > 0 {
		score = pageScoreSum / float64(len(d.Pages))
	}
	score -= 0.02 * float64(broken+brokenOutline)
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	rep.Score = round2(score)
	rep.Grade = fidelityGrade(rep.Score)
	rep.Issues = issues
	return rep
}

func fidelityGrade(score float64) string {
	switch {
	case score >= 0.8:
		return "high"
	case score >= 0.5:
		return "medium"
	default:
		return "low"
	}
}

// blockIDSet collects every block ID in the document (including nested and
// table-cell blocks).
func (d *Document) blockIDSet() map[string]bool {
	set := map[string]bool{}
	for _, p := range d.Pages {
		walkPageBlocks(p, func(b *Block) {
			if b.ID != "" {
				set[b.ID] = true
			}
		})
	}
	return set
}

// walkPageBlocks visits every block on a page, descending into children and
// table cells.
func walkPageBlocks(p *Page, fn func(*Block)) {
	var walk func(b *Block)
	walk = func(b *Block) {
		fn(b)
		for _, c := range b.Children {
			walk(c)
		}
		if b.TableData != nil {
			for _, row := range b.TableData.Rows {
				for _, cell := range row.Cells {
					for _, cb := range cell.Blocks {
						walk(cb)
					}
				}
			}
		}
	}
	for _, b := range p.Blocks {
		walk(b)
	}
}
