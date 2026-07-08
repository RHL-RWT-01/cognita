package pdf

import (
	"errors"
	"fmt"
	"math"
	"strconv"
)

// tokenKind enumerates lexical token types of PDF syntax.
type tokenKind int

const (
	tokEOF tokenKind = iota
	tokInteger
	tokReal
	tokString    // literal or hex string, already decoded to raw bytes
	tokName      // /Name with #xx escapes resolved
	tokArrayOpen // [
	tokArrayClose
	tokDictOpen // <<
	tokDictClose
	tokKeyword // true false null R obj stream ... and content operators
)

type token struct {
	kind tokenKind
	// val holds decoded bytes for strings/names/keywords.
	val []byte
	i   int64
	f   float64
	pos int // byte offset where the token started
}

func (t token) keyword(s string) bool {
	return t.kind == tokKeyword && string(t.val) == s
}

// lexer tokenizes PDF syntax from a byte slice. It is used both for file
// body objects and for content streams.
type lexer struct {
	data []byte
	pos  int
	// peeked tokens for lookahead (needed for "N G R" references).
	peeked []token
}

func newLexer(data []byte) *lexer { return &lexer{data: data} }

func isWhitespace(b byte) bool {
	switch b {
	case 0x00, 0x09, 0x0A, 0x0C, 0x0D, 0x20:
		return true
	}
	return false
}

func isDelimiter(b byte) bool {
	switch b {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func isRegular(b byte) bool { return !isWhitespace(b) && !isDelimiter(b) }

// skipWS consumes whitespace and comments.
func (l *lexer) skipWS() {
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		if isWhitespace(b) {
			l.pos++
			continue
		}
		if b == '%' {
			for l.pos < len(l.data) && l.data[l.pos] != '\n' && l.data[l.pos] != '\r' {
				l.pos++
			}
			continue
		}
		return
	}
}

// peek returns the token n ahead (0 = next) without consuming it.
func (l *lexer) peek(n int) (token, error) {
	for len(l.peeked) <= n {
		t, err := l.lex()
		if err != nil {
			return token{}, err
		}
		l.peeked = append(l.peeked, t)
	}
	return l.peeked[n], nil
}

// next consumes and returns the next token.
func (l *lexer) next() (token, error) {
	if len(l.peeked) > 0 {
		t := l.peeked[0]
		l.peeked = l.peeked[1:]
		return t, nil
	}
	return l.lex()
}

func (l *lexer) lex() (token, error) {
	l.skipWS()
	if l.pos >= len(l.data) {
		return token{kind: tokEOF, pos: l.pos}, nil
	}
	start := l.pos
	b := l.data[l.pos]
	switch {
	case b == '[':
		l.pos++
		return token{kind: tokArrayOpen, pos: start}, nil
	case b == ']':
		l.pos++
		return token{kind: tokArrayClose, pos: start}, nil
	case b == '<':
		if l.pos+1 < len(l.data) && l.data[l.pos+1] == '<' {
			l.pos += 2
			return token{kind: tokDictOpen, pos: start}, nil
		}
		return l.lexHexString()
	case b == '>':
		if l.pos+1 < len(l.data) && l.data[l.pos+1] == '>' {
			l.pos += 2
			return token{kind: tokDictClose, pos: start}, nil
		}
		return token{}, fmt.Errorf("pdf: stray '>' at offset %d", start)
	case b == '(':
		return l.lexLiteralString()
	case b == '/':
		return l.lexName()
	case b == '+' || b == '-' || b == '.' || (b >= '0' && b <= '9'):
		return l.lexNumber()
	case b == '{' || b == '}':
		// PostScript procedure braces (Type 4 functions): treat as keywords.
		l.pos++
		return token{kind: tokKeyword, val: l.data[start : start+1], pos: start}, nil
	case isRegular(b):
		for l.pos < len(l.data) && isRegular(l.data[l.pos]) {
			l.pos++
		}
		return token{kind: tokKeyword, val: l.data[start:l.pos], pos: start}, nil
	}
	return token{}, fmt.Errorf("pdf: unexpected byte 0x%02x at offset %d", b, start)
}

func (l *lexer) lexNumber() (token, error) {
	start := l.pos
	real := false
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		if b == '.' {
			real = true
			l.pos++
			continue
		}
		if b == '+' || b == '-' || (b >= '0' && b <= '9') {
			l.pos++
			continue
		}
		break
	}
	raw := string(l.data[start:l.pos])
	if real {
		// PDF reals allow forms like ".5", "4.", "-.002".
		f, err := strconv.ParseFloat(normalizeReal(raw), 64)
		if err != nil {
			return token{}, fmt.Errorf("pdf: bad real %q at offset %d", raw, start)
		}
		return token{kind: tokReal, f: f, pos: start}, nil
	}
	i, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		// Buggy producers write absurd integers (hundreds of digits, e.g.
		// DBL_MAX spelled out in a /BBox). Saturate through float instead
		// of failing: losing one number must not lose the whole object.
		f, ferr := strconv.ParseFloat(raw, 64)
		if ferr == nil || errors.Is(ferr, strconv.ErrRange) {
			f = math.Max(-math.MaxFloat64, math.Min(math.MaxFloat64, f))
			return token{kind: tokReal, f: f, pos: start}, nil
		}
		return token{}, fmt.Errorf("pdf: bad integer %q at offset %d", raw, start)
	}
	return token{kind: tokInteger, i: i, pos: start}, nil
}

func normalizeReal(s string) string {
	if len(s) == 0 {
		return "0"
	}
	if s[0] == '.' {
		return "0" + s
	}
	if s[0] == '+' || s[0] == '-' {
		if len(s) > 1 && s[1] == '.' {
			return s[:1] + "0" + s[1:]
		}
	}
	if s[len(s)-1] == '.' {
		return s + "0"
	}
	return s
}

// lexName reads /Name with #xx hex escapes.
func (l *lexer) lexName() (token, error) {
	start := l.pos
	l.pos++ // consume '/'
	var out []byte
	for l.pos < len(l.data) && isRegular(l.data[l.pos]) {
		b := l.data[l.pos]
		if b == '#' && l.pos+2 < len(l.data) {
			hi, ok1 := hexVal(l.data[l.pos+1])
			lo, ok2 := hexVal(l.data[l.pos+2])
			if ok1 && ok2 {
				out = append(out, hi<<4|lo)
				l.pos += 3
				continue
			}
		}
		out = append(out, b)
		l.pos++
	}
	return token{kind: tokName, val: out, pos: start}, nil
}

func hexVal(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}

// lexLiteralString reads (...) with backslash escapes, octal codes and
// balanced nested parentheses.
func (l *lexer) lexLiteralString() (token, error) {
	start := l.pos
	l.pos++ // consume '('
	var out []byte
	depth := 1
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		switch b {
		case '\\':
			l.pos++
			if l.pos >= len(l.data) {
				return token{}, fmt.Errorf("pdf: unterminated string escape at offset %d", start)
			}
			e := l.data[l.pos]
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '(', ')', '\\':
				out = append(out, e)
			case '\r':
				// Line continuation: swallow optional \n.
				if l.pos+1 < len(l.data) && l.data[l.pos+1] == '\n' {
					l.pos++
				}
			case '\n':
				// Line continuation: emit nothing.
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					for k := 0; k < 2 && l.pos+1 < len(l.data); k++ {
						nb := l.data[l.pos+1]
						if nb < '0' || nb > '7' {
							break
						}
						v = v*8 + int(nb-'0')
						l.pos++
					}
					out = append(out, byte(v))
				} else {
					// Unknown escape: the backslash is ignored per spec.
					out = append(out, e)
				}
			}
			l.pos++
		case '(':
			depth++
			out = append(out, b)
			l.pos++
		case ')':
			depth--
			l.pos++
			if depth == 0 {
				return token{kind: tokString, val: out, pos: start}, nil
			}
			out = append(out, b)
		default:
			out = append(out, b)
			l.pos++
		}
	}
	return token{}, fmt.Errorf("pdf: unterminated literal string at offset %d", start)
}

// lexHexString reads <hex digits>, ignoring whitespace; an odd final digit
// is padded with 0 per spec.
func (l *lexer) lexHexString() (token, error) {
	start := l.pos
	l.pos++ // consume '<'
	var out []byte
	var hi byte
	haveHi := false
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		if b == '>' {
			l.pos++
			if haveHi {
				out = append(out, hi<<4)
			}
			return token{kind: tokString, val: out, pos: start}, nil
		}
		if v, ok := hexVal(b); ok {
			if haveHi {
				out = append(out, hi<<4|v)
				haveHi = false
			} else {
				hi, haveHi = v, true
			}
		} else if !isWhitespace(b) {
			return token{}, fmt.Errorf("pdf: bad hex digit 0x%02x in string at offset %d", b, l.pos)
		}
		l.pos++
	}
	return token{}, fmt.Errorf("pdf: unterminated hex string at offset %d", start)
}

// --- object parsing -----------------------------------------------------------

// parseObject parses one object (not consuming indirect "obj" wrappers).
// Integer tokens are checked for the "N G R" reference pattern with
// two-token lookahead.
func (l *lexer) parseObject() (Object, error) {
	t, err := l.next()
	if err != nil {
		return nil, err
	}
	return l.parseObjectFrom(t)
}

func (l *lexer) parseObjectFrom(t token) (Object, error) {
	switch t.kind {
	case tokEOF:
		return nil, fmt.Errorf("pdf: unexpected end of input at offset %d", t.pos)
	case tokReal:
		return t.f, nil
	case tokString:
		return String(t.val), nil
	case tokName:
		return Name(t.val), nil
	case tokInteger:
		// Reference lookahead: INT INT R.
		t1, err := l.peek(0)
		if err == nil && t1.kind == tokInteger {
			t2, err := l.peek(1)
			if err == nil && t2.keyword("R") {
				l.next()
				l.next()
				return Ref{Num: int(t.i), Gen: int(t1.i)}, nil
			}
		}
		return t.i, nil
	case tokArrayOpen:
		arr := Array{}
		for {
			nt, err := l.peek(0)
			if err != nil {
				return nil, err
			}
			if nt.kind == tokArrayClose {
				l.next()
				return arr, nil
			}
			if nt.kind == tokEOF {
				return nil, fmt.Errorf("pdf: unterminated array at offset %d", t.pos)
			}
			el, err := l.parseObject()
			if err != nil {
				return nil, err
			}
			arr = append(arr, el)
		}
	case tokDictOpen:
		d := Dict{}
		for {
			nt, err := l.next()
			if err != nil {
				return nil, err
			}
			if nt.kind == tokDictClose {
				return d, nil
			}
			if nt.kind != tokName {
				return nil, fmt.Errorf("pdf: dict key must be a name, got kind %d at offset %d", nt.kind, nt.pos)
			}
			val, err := l.parseObject()
			if err != nil {
				return nil, err
			}
			d[Name(nt.val)] = val
		}
	case tokKeyword:
		switch string(t.val) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
		return nil, fmt.Errorf("pdf: unexpected keyword %q at offset %d", t.val, t.pos)
	}
	return nil, fmt.Errorf("pdf: unexpected token kind %d at offset %d", t.kind, t.pos)
}
