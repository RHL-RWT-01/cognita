package pdf

import (
	"strconv"
	"strings"
)

// Built-in single-byte encodings (ISO 32000-1 Annex D) and a glyph-name to
// rune table (a practical subset of the Adobe Glyph List) used to resolve
// /Differences arrays and font built-in encodings.

var winAnsi, macRoman, standard [256]rune

func init() {
	// WinAnsiEncoding is CP1252: Latin-1 with the 0x80-0x9F range remapped.
	for i := range winAnsi {
		winAnsi[i] = rune(i)
	}
	for b, r := range map[byte]rune{
		0x80: '€', 0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…', 0x86: '†',
		0x87: '‡', 0x88: 'ˆ', 0x89: '‰', 0x8A: 'Š', 0x8B: '‹', 0x8C: 'Œ',
		0x8E: 'Ž', 0x91: '‘', 0x92: '’', 0x93: '“', 0x94: '”', 0x95: '•',
		0x96: '–', 0x97: '—', 0x98: '˜', 0x99: '™', 0x9A: 'š', 0x9B: '›',
		0x9C: 'œ', 0x9E: 'ž', 0x9F: 'Ÿ',
	} {
		winAnsi[b] = r
	}

	// MacRomanEncoding: ASCII plus the classic Mac high half.
	for i := 0; i < 128; i++ {
		macRoman[i] = rune(i)
	}
	const macHigh = "ÄÅÇÉÑÖÜáàâäãåçéèêëíìîïñóòôöõúùûü" +
		"†°¢£§•¶ß®©™´¨≠ÆØ∞±≤≥¥µ∂∑∏π∫ªºΩæø" +
		"¿¡¬√ƒ≈∆«»… ÀÃÕŒœ–—“”‘’÷◊ÿŸ⁄€‹›ﬁﬂ" +
		"‡·‚„‰ÂÊÁËÈÍÎÏÌÓÔ�ÒÚÛÙıˆ˜¯˘˙˚¸˝˛ˇ"
	for i, r := range []rune(macHigh) {
		macRoman[128+i] = r
	}

	// StandardEncoding: ASCII with typographic quotes and a distinct high half.
	for i := 0; i < 128; i++ {
		standard[i] = rune(i)
	}
	standard['\''] = '’'
	standard['`'] = '‘'
	for b, r := range map[byte]rune{
		0xA1: '¡', 0xA2: '¢', 0xA3: '£', 0xA4: '⁄', 0xA5: '¥', 0xA6: 'ƒ',
		0xA7: '§', 0xA8: '¤', 0xA9: '\'', 0xAA: '“', 0xAB: '«', 0xAC: '‹',
		0xAD: '›', 0xAE: 'ﬁ', 0xAF: 'ﬂ', 0xB1: '–', 0xB2: '†', 0xB3: '‡',
		0xB4: '·', 0xB6: '¶', 0xB7: '•', 0xB8: '‚', 0xB9: '„', 0xBA: '”',
		0xBB: '»', 0xBC: '…', 0xBD: '‰', 0xBF: '¿', 0xC1: '`', 0xC2: '´',
		0xC3: 'ˆ', 0xC4: '˜', 0xC5: '¯', 0xC6: '˘', 0xC7: '˙', 0xC8: '¨',
		0xCA: '˚', 0xCB: '¸', 0xCD: '˝', 0xCE: '˛', 0xCF: 'ˇ', 0xD0: '—',
		0xE1: 'Æ', 0xE3: 'ª', 0xE8: 'Ł', 0xE9: 'Ø', 0xEA: 'Œ', 0xEB: 'º',
		0xF1: 'æ', 0xF5: 'ı', 0xF8: 'ł', 0xF9: 'ø', 0xFA: 'œ', 0xFB: 'ß',
	} {
		standard[b] = r
	}
}

func baseEncodingTable(name Name) *[256]rune {
	switch name {
	case "WinAnsiEncoding":
		return &winAnsi
	case "MacRomanEncoding":
		return &macRoman
	case "StandardEncoding", "":
		return &standard
	}
	return &standard
}

// glyphToRune resolves an Adobe glyph name to a rune. Names of the forms
// "uniXXXX", "uXXXX[XX]" and "gNN"/"cidNN" (no mapping) are handled
// programmatically; common names come from the table below.
func glyphToRune(name string) (rune, bool) {
	if r, ok := aglSubset[name]; ok {
		return r, true
	}
	if strings.HasPrefix(name, "uni") && len(name) >= 7 {
		if v, err := strconv.ParseUint(name[3:7], 16, 32); err == nil {
			return rune(v), true
		}
	}
	if strings.HasPrefix(name, "u") && len(name) >= 5 && len(name) <= 7 {
		if v, err := strconv.ParseUint(name[1:], 16, 32); err == nil {
			return rune(v), true
		}
	}
	return 0, false
}

// aglSubset covers ASCII, Latin-1 letters, common punctuation, ligatures
// and symbols - the names that appear in practice in /Differences arrays.
var aglSubset = map[string]rune{
	"space": ' ', "exclam": '!', "quotedbl": '"', "numbersign": '#',
	"dollar": '$', "percent": '%', "ampersand": '&', "quotesingle": '\'',
	"parenleft": '(', "parenright": ')', "asterisk": '*', "plus": '+',
	"comma": ',', "hyphen": '-', "period": '.', "slash": '/',
	"zero": '0', "one": '1', "two": '2', "three": '3', "four": '4',
	"five": '5', "six": '6', "seven": '7', "eight": '8', "nine": '9',
	"colon": ':', "semicolon": ';', "less": '<', "equal": '=',
	"greater": '>', "question": '?', "at": '@',
	"bracketleft": '[', "backslash": '\\', "bracketright": ']',
	"asciicircum": '^', "underscore": '_', "grave": '`',
	"braceleft": '{', "bar": '|', "braceright": '}', "asciitilde": '~',
	"quoteleft": '‘', "quoteright": '’', "quotedblleft": '“',
	"quotedblright": '”', "quotesinglbase": '‚', "quotedblbase": '„',
	"guillemotleft": '«', "guillemotright": '»', "guilsinglleft": '‹',
	"guilsinglright": '›', "endash": '–', "emdash": '—', "bullet": '•',
	"dagger": '†', "daggerdbl": '‡', "ellipsis": '…', "perthousand": '‰',
	"minus": '−', "fraction": '⁄', "periodcentered": '·',
	"exclamdown": '¡', "questiondown": '¿', "cent": '¢', "sterling": '£',
	"currency": '¤', "yen": '¥', "florin": 'ƒ', "section": '§',
	"paragraph": '¶', "brokenbar": '¦', "copyright": '©',
	"registered": '®', "trademark": '™', "degree": '°', "plusminus": '±',
	"multiply": '×', "divide": '÷', "logicalnot": '¬', "mu": 'µ',
	"onequarter": '¼', "onehalf": '½', "threequarters": '¾',
	"onesuperior": '¹', "twosuperior": '²', "threesuperior": '³',
	"ordfeminine": 'ª', "ordmasculine": 'º', "macron": '¯',
	"acute": '´', "cedilla": '¸', "dieresis": '¨', "tilde": '˜',
	"circumflex": 'ˆ', "caron": 'ˇ', "breve": '˘', "dotaccent": '˙',
	"ring": '˚', "hungarumlaut": '˝', "ogonek": '˛',
	"fi": 'ﬁ', "fl": 'ﬂ', "ff": 'ﬀ', "ffi": 'ﬃ', "ffl": 'ﬄ',
	"AE": 'Æ', "ae": 'æ', "OE": 'Œ', "oe": 'œ', "Oslash": 'Ø',
	"oslash": 'ø', "Thorn": 'Þ', "thorn": 'þ', "Eth": 'Ð', "eth": 'ð',
	"germandbls": 'ß', "dotlessi": 'ı', "Lslash": 'Ł', "lslash": 'ł',
	"Aacute": 'Á', "aacute": 'á', "Agrave": 'À', "agrave": 'à',
	"Acircumflex": 'Â', "acircumflex": 'â', "Adieresis": 'Ä',
	"adieresis": 'ä', "Atilde": 'Ã', "atilde": 'ã', "Aring": 'Å',
	"aring": 'å', "Ccedilla": 'Ç', "ccedilla": 'ç',
	"Eacute": 'É', "eacute": 'é', "Egrave": 'È', "egrave": 'è',
	"Ecircumflex": 'Ê', "ecircumflex": 'ê', "Edieresis": 'Ë',
	"edieresis": 'ë',
	"Iacute":    'Í', "iacute": 'í', "Igrave": 'Ì', "igrave": 'ì',
	"Icircumflex": 'Î', "icircumflex": 'î', "Idieresis": 'Ï',
	"idieresis": 'ï',
	"Ntilde":    'Ñ', "ntilde": 'ñ',
	"Oacute": 'Ó', "oacute": 'ó', "Ograve": 'Ò', "ograve": 'ò',
	"Ocircumflex": 'Ô', "ocircumflex": 'ô', "Odieresis": 'Ö',
	"odieresis": 'ö', "Otilde": 'Õ', "otilde": 'õ',
	"Uacute": 'Ú', "uacute": 'ú', "Ugrave": 'Ù', "ugrave": 'ù',
	"Ucircumflex": 'Û', "ucircumflex": 'û', "Udieresis": 'Ü',
	"udieresis": 'ü',
	"Yacute":    'Ý', "yacute": 'ý', "ydieresis": 'ÿ', "Ydieresis": 'Ÿ',
	"Scaron": 'Š', "scaron": 'š', "Zcaron": 'Ž', "zcaron": 'ž',
	"Euro": '€', "nbspace": ' ', "sfthyphen": '­',
	"middot": '·', "afii61664": '‌',
}

// decodeUTF16BE converts big-endian UTF-16 bytes (with surrogate pairs) to
// a string; used for ToUnicode CMap values and PDF text strings with BOM.
func decodeUTF16BE(b []byte) string {
	var sb strings.Builder
	for i := 0; i+1 < len(b); i += 2 {
		u := rune(b[i])<<8 | rune(b[i+1])
		if u >= 0xD800 && u <= 0xDBFF && i+3 < len(b) {
			lo := rune(b[i+2])<<8 | rune(b[i+3])
			if lo >= 0xDC00 && lo <= 0xDFFF {
				sb.WriteRune(0x10000 + (u-0xD800)<<10 + (lo - 0xDC00))
				i += 2
				continue
			}
		}
		sb.WriteRune(u)
	}
	return sb.String()
}

// pdfTextString decodes a PDF text string: UTF-16BE if BOM-prefixed,
// otherwise PDFDocEncoding (approximated by Latin-1).
func pdfTextString(s String) string {
	if len(s) >= 2 && s[0] == 0xFE && s[1] == 0xFF {
		return decodeUTF16BE(s[2:])
	}
	var sb strings.Builder
	for _, b := range s {
		sb.WriteRune(rune(b))
	}
	return sb.String()
}
