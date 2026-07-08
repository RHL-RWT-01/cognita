package html

import "strings"

type tokenKind int

const (
	tokText tokenKind = iota
	tokStart
	tokEnd
)

type token struct {
	kind      tokenKind
	name      string
	attrs     map[string]string
	text      string
	selfClose bool
}

// tokenizer walks HTML source producing text, start-tag and end-tag tokens.
// It tolerates malformed markup: unterminated tags and stray '<' are
// emitted as text.
type tokenizer struct {
	src string
	pos int
}

func (t *tokenizer) next() (token, bool) {
	if t.pos >= len(t.src) {
		return token{}, false
	}
	if t.src[t.pos] == '<' {
		if tok, ok := t.readTag(); ok {
			return tok, true
		}
	}
	return t.readText(), true
}

// readText consumes character data up to the next '<', decoding entities.
func (t *tokenizer) readText() token {
	start := t.pos
	for t.pos < len(t.src) && t.src[t.pos] != '<' {
		t.pos++
	}
	if t.pos == start { // lone '<' that did not start a tag
		t.pos++
		return token{kind: tokText, text: "<"}
	}
	return token{kind: tokText, text: decodeEntities(t.src[start:t.pos])}
}

// readTag parses a tag starting at '<'. It returns ok=false when the '<'
// does not begin a well-formed tag, so the caller emits it as text.
func (t *tokenizer) readTag() (token, bool) {
	rest := t.src[t.pos:]
	switch {
	case strings.HasPrefix(rest, "<!--"):
		t.skipUntil("-->")
		return t.next2()
	case strings.HasPrefix(rest, "<!"), strings.HasPrefix(rest, "<?"):
		t.skipUntil(">")
		return t.next2()
	}

	i := t.pos + 1
	end := false
	if i < len(t.src) && t.src[i] == '/' {
		end = true
		i++
	}
	nameStart := i
	for i < len(t.src) && isNameChar(t.src[i]) {
		i++
	}
	if i == nameStart {
		return token{}, false
	}
	name := strings.ToLower(t.src[nameStart:i])

	attrs, selfClose, close := parseAttrs(t.src, i)
	t.pos = close

	if end {
		return token{kind: tokEnd, name: name}, true
	}
	if rawTextElements[name] {
		text := t.readRawText(name)
		// Emit the start tag now; raw text was consumed and discarded.
		_ = text
		return token{kind: tokStart, name: name, attrs: attrs, selfClose: true}, true
	}
	return token{kind: tokStart, name: name, attrs: attrs, selfClose: selfClose}, true
}

// next2 continues after a skipped comment/declaration.
func (t *tokenizer) next2() (token, bool) {
	return t.next()
}

// readRawText consumes the literal body of a script/style element up to its
// end tag and returns it (discarded by the caller).
func (t *tokenizer) readRawText(name string) string {
	closeTag := "</" + name
	lower := strings.ToLower(t.src)
	idx := strings.Index(lower[t.pos:], closeTag)
	if idx < 0 {
		body := t.src[t.pos:]
		t.pos = len(t.src)
		return body
	}
	body := t.src[t.pos : t.pos+idx]
	t.pos += idx
	t.skipUntil(">")
	return body
}

func (t *tokenizer) skipUntil(marker string) {
	idx := strings.Index(t.src[t.pos:], marker)
	if idx < 0 {
		t.pos = len(t.src)
		return
	}
	t.pos += idx + len(marker)
}

// parseAttrs reads attributes from position i until the tag closes,
// returning the attribute map, whether the tag self-closes, and the index
// just past '>'.
func parseAttrs(src string, i int) (map[string]string, bool, int) {
	attrs := map[string]string{}
	selfClose := false
	for i < len(src) {
		for i < len(src) && isSpace(src[i]) {
			i++
		}
		if i >= len(src) {
			break
		}
		if src[i] == '>' {
			i++
			break
		}
		if src[i] == '/' {
			selfClose = true
			i++
			continue
		}
		nameStart := i
		for i < len(src) && isNameChar(src[i]) {
			i++
		}
		if i == nameStart {
			i++ // skip an unexpected character
			continue
		}
		name := strings.ToLower(src[nameStart:i])
		for i < len(src) && isSpace(src[i]) {
			i++
		}
		val := ""
		if i < len(src) && src[i] == '=' {
			i++
			val, i = readAttrValue(src, i)
		}
		attrs[name] = decodeEntities(val)
	}
	return attrs, selfClose, i
}

func readAttrValue(src string, i int) (string, int) {
	for i < len(src) && isSpace(src[i]) {
		i++
	}
	if i >= len(src) {
		return "", i
	}
	if q := src[i]; q == '"' || q == '\'' {
		i++
		start := i
		for i < len(src) && src[i] != q {
			i++
		}
		val := src[start:i]
		if i < len(src) {
			i++ // closing quote
		}
		return val, i
	}
	start := i
	for i < len(src) && !isSpace(src[i]) && src[i] != '>' {
		i++
	}
	return src[start:i], i
}

func isNameChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' ||
		b >= '0' && b <= '9' || b == '-' || b == '_' || b == ':'
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}
