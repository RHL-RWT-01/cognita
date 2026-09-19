package layout

import (
	"testing"

	"cognita/internal/primitive"
)

func TestDehyphenDropsSyllableSplit(t *testing.T) {
	// A split with no matching compound elsewhere joins into one word.
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("A long oper-", 72, 100, 11),
		frag("ation completed.", 72, 114, 11),
	}))
	got := bodyBlocks(doc, 0)[0].Text
	if got != "A long operation completed." {
		t.Errorf("text = %q, want syllable split joined", got)
	}
}

func TestDehyphenKeepsAttestedCompound(t *testing.T) {
	// "well-known" appears whole elsewhere in the document, so the wrapped
	// occurrence must keep its hyphen rather than collapse to "wellknown".
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("It is well-known already.", 72, 100, 11),
		frag("A very well-", 72, 200, 11),
		frag("known result here.", 72, 214, 11),
	}))
	blocks := bodyBlocks(doc, 0)
	last := blocks[len(blocks)-1].Text
	if last != "A very well-known result here." {
		t.Errorf("text = %q, want the compound hyphen kept", last)
	}
}

func TestDehyphenUnicodeHyphen(t *testing.T) {
	// A Unicode hyphen (U+2010) at a line end is recognized as a break hyphen.
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("Recon‐", 72, 100, 11),
		frag("struction done.", 72, 114, 11),
	}))
	got := bodyBlocks(doc, 0)[0].Text
	if got != "Reconstruction done." {
		t.Errorf("text = %q, want U+2010 wrap joined", got)
	}
}
