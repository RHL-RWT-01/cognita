package layout

import "github.com/cognita/cognita/internal/primitive"

// applyDecorations marks fragments as underlined, struck-through or
// highlighted by matching the page's decoration graphics against fragment
// geometry. It mutates the page's fragments in place before line building
// so the styles flow into spans.
func applyDecorations(p *primitive.Page) {
	if len(p.Rules) == 0 && len(p.Highlights) == 0 {
		return
	}
	for i := range p.Fragments {
		f := &p.Fragments[i]
		size := f.FontSize
		if size <= 0 {
			size = f.Height
		}
		if size <= 0 {
			continue
		}
		for _, r := range p.Rules {
			if !hOverlap(f.X, f.Width, r.X, r.W, 0.6) {
				continue
			}
			mid := r.Y + r.H/2
			switch {
			// Underline: a bar at or just below the baseline.
			case mid >= f.Baseline-0.08*size && mid <= f.Baseline+0.35*size:
				f.Underline = true
			// Strikethrough: a bar through the x-height band.
			case mid >= f.Baseline-0.55*size && mid <= f.Baseline-0.15*size:
				f.Strikethrough = true
			}
		}
		for _, h := range p.Highlights {
			if hOverlap(f.X, f.Width, h.X, h.W, 0.7) &&
				f.Baseline > h.Y && f.Baseline <= h.Y+h.H+1 {
				f.Highlight = true
			}
		}
	}
}

// hOverlap reports whether at least frac of the span [x, x+w] lies inside
// [rx, rx+rw].
func hOverlap(x, w, rx, rw, frac float64) bool {
	if w <= 0 {
		return false
	}
	lo := maxf(x, rx)
	hi := minf(x+w, rx+rw)
	return hi-lo >= frac*w
}
