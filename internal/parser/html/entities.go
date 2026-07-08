package html

import (
	"strconv"
	"strings"
)

// namedEntities covers the common HTML named character references. Unknown
// names are left verbatim.
var namedEntities = map[string]rune{
	"amp": '&', "lt": '<', "gt": '>', "quot": '"', "apos": '\'',
	"nbsp": ' ', "copy": '©', "reg": '®', "trade": '™',
	"hellip": '…', "mdash": '—', "ndash": '–', "lsquo": '‘', "rsquo": '’',
	"ldquo": '“', "rdquo": '”', "laquo": '«', "raquo": '»', "bull": '•',
	"middot": '·', "deg": '°', "plusmn": '±', "times": '×', "divide": '÷',
	"frac12": '½', "frac14": '¼', "frac34": '¾', "sup2": '²', "sup3": '³',
	"euro": '€', "pound": '£', "yen": '¥', "cent": '¢', "sect": '§',
	"para": '¶', "dagger": '†', "Dagger": '‡', "permil": '‰', "prime": '′',
	"Prime": '″', "larr": '←', "rarr": '→', "uarr": '↑', "darr": '↓',
	"harr": '↔', "hearts": '♥', "spades": '♠', "clubs": '♣', "diams": '♦',
	"agrave": 'à', "aacute": 'á', "acirc": 'â', "atilde": 'ã', "auml": 'ä',
	"aring": 'å', "aelig": 'æ', "ccedil": 'ç', "egrave": 'è', "eacute": 'é',
	"ecirc": 'ê', "euml": 'ë', "igrave": 'ì', "iacute": 'í', "icirc": 'î',
	"iuml": 'ï', "ntilde": 'ñ', "ograve": 'ò', "oacute": 'ó', "ocirc": 'ô',
	"otilde": 'õ', "ouml": 'ö', "oslash": 'ø', "ugrave": 'ù', "uacute": 'ú',
	"ucirc": 'û', "uuml": 'ü', "yacute": 'ý', "yuml": 'ÿ', "szlig": 'ß',
	"Auml": 'Ä', "Ouml": 'Ö', "Uuml": 'Ü', "Aring": 'Å', "Ccedil": 'Ç',
	"Eacute": 'É', "Ntilde": 'Ñ', "Oslash": 'Ø', "AElig": 'Æ',
}

// decodeEntities replaces character references in s. Malformed references
// are left unchanged.
func decodeEntities(s string) string {
	if !strings.ContainsRune(s, '&') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '&' {
			b.WriteByte(s[i])
			i++
			continue
		}
		semi := strings.IndexByte(s[i:], ';')
		if semi < 0 || semi > 32 {
			b.WriteByte('&')
			i++
			continue
		}
		ref := s[i+1 : i+semi]
		if r, ok := resolveEntity(ref); ok {
			b.WriteRune(r)
			i += semi + 1
			continue
		}
		b.WriteByte('&')
		i++
	}
	return b.String()
}

func resolveEntity(ref string) (rune, bool) {
	if ref == "" {
		return 0, false
	}
	if ref[0] == '#' {
		var n int64
		var err error
		if len(ref) > 1 && (ref[1] == 'x' || ref[1] == 'X') {
			n, err = strconv.ParseInt(ref[2:], 16, 32)
		} else {
			n, err = strconv.ParseInt(ref[1:], 10, 32)
		}
		if err != nil || n <= 0 {
			return 0, false
		}
		return rune(n), true
	}
	if r, ok := namedEntities[ref]; ok {
		return r, true
	}
	return 0, false
}
