package pdf

import (
	"math"

	"cognita/internal/primitive"
)

// Marked-content tracking for tagged PDF.
//
// A tagged PDF wraps on-page content in marked-content sequences
// (BDC /Tag << /MCID n >> ... EMC) whose ids the /StructTreeRoot references
// to declare logical structure. This file tracks the active sequence so each
// emitted primitive can be stamped with its marked-content id (MCID) and
// whether it sits inside an /Artifact (declared page furniture). It also
// honors /ActualText: text the producer says should be extracted in place of
// the glyphs actually drawn (ligatures, hyphenation splits, superscript
// ordinals).

// mcFrame is one active marked-content sequence.
type mcFrame struct {
	mcid     int  // -1 when the sequence carries no /MCID
	artifact bool // inside an /Artifact sequence (inherited by nesting)
	// actual is the /ActualText replacement for the whole sequence; hasActual
	// distinguishes an empty replacement from none. While a frame hasActual,
	// glyph fragments are buffered in captured and coalesced into one
	// replacement fragment at EMC.
	actual    string
	hasActual bool
	captured  []primitive.Fragment
}

// beginMarkedContent pushes a marked-content frame for a BDC/BMC operator,
// inheriting the parent's mcid/artifact and reading /MCID and /ActualText from
// a BDC property list (an inline dict, or a name resolved via the page's
// /Properties resource).
func (in *interpreter) beginMarkedContent(op string, args []Object, res Dict) {
	fr := &mcFrame{mcid: in.curMCID(), artifact: in.curArtifact()}
	var tag Name
	if len(args) >= 1 {
		tag, _ = args[0].(Name)
	}
	if tag == "Artifact" {
		fr.artifact = true
	}
	if op == "BDC" && len(args) >= 2 {
		if props := in.markedProps(args[1], res); props != nil {
			if m, ok := props.int(in.doc, "MCID"); ok {
				fr.mcid = int(m)
			}
			if at, ok := props.str(in.doc, "ActualText"); ok {
				fr.actual = pdfTextString(at)
				fr.hasActual = true
			}
		}
	}
	in.mc = append(in.mc, fr)
}

// endMarkedContent pops the top frame; if it carried /ActualText, its buffered
// glyphs are coalesced into a single replacement fragment.
func (in *interpreter) endMarkedContent() {
	n := len(in.mc)
	if n == 0 {
		return
	}
	top := in.mc[n-1]
	in.mc = in.mc[:n-1]
	if top.hasActual {
		in.flushActual(top)
	}
}

// markedProps resolves a BDC property operand to a Dict: either an inline
// dictionary or a Name looked up in the resource dictionary's /Properties.
func (in *interpreter) markedProps(o Object, res Dict) Dict {
	switch v := o.(type) {
	case Dict:
		return v
	case Name:
		if props, ok := res.dict(in.doc, "Properties"); ok {
			if d, ok := props.dict(in.doc, v); ok {
				return d
			}
		}
	}
	return nil
}

// curMCID returns the active marked-content id, or -1 outside any sequence.
func (in *interpreter) curMCID() int {
	if n := len(in.mc); n > 0 {
		return in.mc[n-1].mcid
	}
	return -1
}

// curArtifact reports whether the active sequence is declared page furniture.
func (in *interpreter) curArtifact() bool {
	if n := len(in.mc); n > 0 {
		return in.mc[n-1].artifact
	}
	return false
}

// actualFrame returns the innermost frame in force that carries /ActualText,
// or nil when none is active.
func (in *interpreter) actualFrame() *mcFrame {
	for i := len(in.mc) - 1; i >= 0; i-- {
		if in.mc[i].hasActual {
			return in.mc[i]
		}
	}
	return nil
}

// emit records a text fragment, stamping it with the active marked-content id
// and artifact flag. When an /ActualText sequence is in force the fragment is
// buffered for coalescing rather than emitted, so the drawn glyphs are
// replaced by the declared text at EMC.
func (in *interpreter) emit(f primitive.Fragment) {
	f.MCID = in.curMCID()
	f.Artifact = in.curArtifact()
	if fr := in.actualFrame(); fr != nil {
		fr.captured = append(fr.captured, f)
		return
	}
	in.frags = append(in.frags, f)
}

// flushActual coalesces the glyphs buffered under an /ActualText frame into a
// single fragment carrying the replacement text over their union bounding box,
// then routes it to the enclosing /ActualText frame (if any) or the page.
func (in *interpreter) flushActual(fr *mcFrame) {
	if len(fr.captured) == 0 {
		return
	}
	out := fr.captured[0]
	minX, minY := out.X, out.Y
	maxX, maxY := out.X+out.Width, out.Y+out.Height
	for _, g := range fr.captured[1:] {
		minX = math.Min(minX, g.X)
		minY = math.Min(minY, g.Y)
		maxX = math.Max(maxX, g.X+g.Width)
		maxY = math.Max(maxY, g.Y+g.Height)
	}
	out.X, out.Y = minX, minY
	out.Width, out.Height = maxX-minX, maxY-minY
	out.Text = fr.actual
	if p := in.actualFrame(); p != nil {
		p.captured = append(p.captured, out)
		return
	}
	in.frags = append(in.frags, out)
}
