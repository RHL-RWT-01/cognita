// Package textnorm normalizes extracted text so that every format produces
// clean, search- and RAG-friendly output: typographic ligatures are
// expanded to their component letters, exotic Unicode spaces are folded to
// a regular space, and zero-width and soft-hyphen artifacts are removed.
// It is deterministic and depends only on the standard library.
package textnorm

import "strings"

// ligatures maps precomposed Latin ligature runes to their ASCII
// expansion. PDF fonts frequently encode these as single glyphs, which
// otherwise leak into the text as U+FBxx code points.
var ligatures = map[rune]string{
	0xFB00: "ff",
	0xFB01: "fi",
	0xFB02: "fl",
	0xFB03: "ffi",
	0xFB04: "ffl",
	0xFB05: "st", // long s + t
	0xFB06: "st",
	0x0132: "IJ",
	0x0133: "ij",
}

// zeroWidth reports runes that carry no visible width and should be dropped.
func zeroWidth(r rune) bool {
	switch r {
	case 0x200B, // zero-width space
		0x200C, // zero-width non-joiner
		0x200D, // zero-width joiner
		0x2060, // word joiner
		0xFEFF, // zero-width no-break space / BOM
		0x00AD: // soft hyphen
		return true
	}
	return false
}

// spaceLike reports runes that should fold to a regular space. The regular
// space, tab and newline are handled by the caller, not here.
func spaceLike(r rune) bool {
	switch {
	case r == 0x00A0, // no-break space
		r == 0x1680,                // ogham space mark
		r >= 0x2000 && r <= 0x200A, // en quad .. hair space
		r == 0x202F,                // narrow no-break space
		r == 0x205F,                // medium mathematical space
		r == 0x3000:                // ideographic space
		return true
	}
	return false
}

// Clean normalizes prose: it expands ligatures, drops zero-width
// characters, folds exotic spaces to a regular space, and collapses runs of
// horizontal whitespace to a single space. Newlines are preserved.
func Clean(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	wrote := false
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteByte('\n')
			pendingSpace = false
			wrote = false // start of a new line: trim leading whitespace
		case zeroWidth(r):
			// drop
		case r == ' ' || r == '\t' || spaceLike(r):
			pendingSpace = true
		default:
			if pendingSpace && wrote {
				b.WriteByte(' ')
			}
			pendingSpace = false
			if exp, ok := ligatures[r]; ok {
				b.WriteString(exp)
			} else {
				b.WriteRune(r)
			}
			wrote = true
		}
	}
	if pendingSpace && wrote {
		b.WriteByte(' ')
	}
	return b.String()
}

// CleanCode normalizes preformatted text: it expands ligatures, drops
// zero-width characters and folds exotic spaces to a regular space, but
// preserves all layout whitespace (spaces, tabs and newlines) verbatim.
func CleanCode(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case zeroWidth(r):
			// drop
		case spaceLike(r):
			b.WriteByte(' ')
		default:
			if exp, ok := ligatures[r]; ok {
				b.WriteString(exp)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
