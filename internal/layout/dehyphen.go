package layout

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"cognita/internal/primitive"
)

// dehyphen.go handles words split by a hyphen at a line break. Removing the
// break hyphen is right for a syllable split ("hyphen-\nated" -> "hyphenated")
// but wrong for a genuine compound that merely happened to wrap
// ("well-\nknown" must stay "well-known"). The two are told apart
// deterministically by document frequency: if the same hyphenated compound
// occurs elsewhere in the document it is kept, otherwise the hyphen is a
// syllable break and is dropped.

// breakHyphen reports whether r is a hyphen that can end a wrapped word.
func breakHyphen(r rune) bool {
	switch r {
	case '-', // hyphen-minus U+002D
		'‐', // hyphen
		'‑': // non-breaking hyphen
		return true
	}
	return false
}

// endsWithBreakHyphen reports whether s ends in a break hyphen.
func endsWithBreakHyphen(s string) bool {
	r, sz := utf8.DecodeLastRuneInString(s)
	return sz > 0 && breakHyphen(r)
}

// trimTrailingHyphen drops a single trailing break hyphen.
func trimTrailingHyphen(s string) string {
	if r, sz := utf8.DecodeLastRuneInString(s); sz > 0 && breakHyphen(r) {
		return s[:len(s)-sz]
	}
	return s
}

// trailingLetters returns the run of letters at the end of s.
func trailingLetters(s string) string {
	i := len(s)
	for i > 0 {
		r, sz := utf8.DecodeLastRuneInString(s[:i])
		if !unicode.IsLetter(r) {
			break
		}
		i -= sz
	}
	return s[i:]
}

// leadingLetters returns the run of letters at the start of s.
func leadingLetters(s string) string {
	i := 0
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsLetter(r) {
			break
		}
		i += sz
	}
	return s[:i]
}

// dropBreakHyphen decides whether the break hyphen ending prevText should be
// removed when joining the next line. It is dropped unless the resulting
// hyphenated compound is attested elsewhere in the document (vocab), in which
// case the wrap fell on a real compound and the hyphen is kept.
func dropBreakHyphen(prevText, nextText string, vocab map[string]bool) bool {
	pfx := trailingLetters(trimTrailingHyphen(prevText))
	suf := leadingLetters(nextText)
	if pfx == "" || suf == "" {
		return true // no word context around the hyphen: treat as a split
	}
	if vocab != nil && vocab[strings.ToLower(pfx+"-"+suf)] {
		return false // a real compound seen elsewhere: keep the hyphen
	}
	return true
}

// buildHyphenVocab collects the set of hyphenated compounds ("well-known")
// that appear as whole tokens anywhere in the document, lowercased. It is the
// evidence dropBreakHyphen uses to keep a compound's hyphen across a wrap.
func buildHyphenVocab(pd *primitive.Document) map[string]bool {
	vocab := map[string]bool{}
	for _, p := range pd.Pages {
		for _, f := range p.Fragments {
			for _, tok := range strings.Fields(f.Text) {
				addHyphenToken(vocab, tok)
			}
		}
	}
	return vocab
}

// addHyphenToken records a token as a compound when, after trimming edge
// punctuation, it is letters-hyphen-letters (e.g. "state-of-the-art" records
// each adjacent letter pair too, so any wrap point matches).
func addHyphenToken(vocab map[string]bool, tok string) {
	tok = strings.TrimFunc(tok, func(r rune) bool {
		return !unicode.IsLetter(r) && !breakHyphen(r)
	})
	if !strings.ContainsRune(tok, '-') {
		return
	}
	parts := strings.Split(strings.ToLower(tok), "-")
	for i := 0; i+1 < len(parts); i++ {
		a, b := parts[i], parts[i+1]
		if a == "" || b == "" || !allLetters(a) || !allLetters(b) {
			continue
		}
		vocab[a+"-"+b] = true
	}
}

func allLetters(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return s != ""
}
