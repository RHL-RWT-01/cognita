package pdf

import (
	"strings"
)

// font is the decoded form of a font resource: everything the content
// interpreter needs to turn show-text strings into Unicode and advances.
type font struct {
	name string
	// ref is the raw, subset-qualified BaseFont name — a stable key that
	// selects this font's embedded program for rendering.
	ref    string
	bold   bool
	italic bool
	// program is the embedded font file (FontFile2/FontFile3) verbatim, kept
	// so the renderer can reconstruct pages with the original outlines;
	// programFormat is "truetype", "opentype", or "cff".
	program       []byte
	programFormat string
	// type0 fonts consume 2-byte codes (Identity-H/V assumed).
	type0 bool
	// widths maps character code (simple) or CID (type0) to glyph-space
	// width (units of 1/1000 em).
	widths       map[int]float64
	defaultWidth float64
	// encoding resolves single-byte codes to runes (simple fonts).
	encoding    *[256]rune
	differences map[byte]rune
	// toUnicode (from a /ToUnicode CMap) takes precedence for text.
	toUnicode map[int]string
	// gidToUnicode recovers text for Type0 fonts without /ToUnicode by
	// inverting the embedded font program's cmap (Identity-H: code = CID,
	// and CID = GID unless cidToGID says otherwise).
	gidToUnicode map[int]rune
	cidToGID     []uint16
}

// loadFont builds a font from a /Font resource dictionary. It never fails:
// a degenerate font (empty maps, default widths) still lets extraction
// continue.
func (d *document) loadFont(dict Dict) *font {
	f := &font{
		defaultWidth: 500,
		widths:       map[int]float64{},
	}
	base, _ := dict.name(d, "BaseFont")
	f.ref = string(base)
	f.name = stripSubsetPrefix(string(base))
	lower := strings.ToLower(f.name)
	f.bold = strings.Contains(lower, "bold") || strings.Contains(lower, "black") || strings.Contains(lower, "heavy") ||
		strings.Contains(lower, "semibold") || strings.Contains(lower, "demibold") ||
		strings.HasSuffix(lower, "-medi") || strings.Contains(lower, "-medi-") // TeX Nimbus bold ("...-Medi")
	f.italic = strings.Contains(lower, "italic") || strings.Contains(lower, "oblique")

	subtype, _ := dict.name(d, "Subtype")
	if subtype == "Type0" {
		f.type0 = true
		d.loadType0(dict, f)
	} else {
		d.loadSimpleFont(dict, f)
	}

	if desc, ok := dict.dict(d, "FontDescriptor"); ok {
		d.applyDescriptor(desc, f)
	}
	if stm, ok := dict.stream(d, "ToUnicode"); ok {
		if data, err := d.decodeStream(stm); err == nil {
			// Some producers emit a syntactically valid ToUnicode CMap with
			// zero mappings; an empty map must not be treated as authoritative.
			if m := parseToUnicode(data); len(m) > 0 {
				f.toUnicode = m
			}
		}
	}
	return f
}

func (d *document) loadSimpleFont(dict Dict, f *font) {
	firstChar, _ := dict.int(d, "FirstChar")
	if warr, ok := dict.array(d, "Widths"); ok {
		for i, w := range warr {
			if v, ok := toFloat(d.resolve(w)); ok {
				f.widths[int(firstChar)+i] = v
			}
		}
	}

	f.encoding = baseEncodingTable("StandardEncoding")
	if strings.Contains(f.name, "Symbol") || strings.Contains(f.name, "Dingbat") {
		// Symbolic standard fonts: leave codes unmapped rather than emit
		// wrong Latin letters; ToUnicode or Differences may still map them.
		f.encoding = nil
	}
	switch enc := d.resolve(dict["Encoding"]).(type) {
	case Name:
		f.encoding = baseEncodingTable(enc)
	case Dict:
		if be, ok := enc.name(d, "BaseEncoding"); ok {
			f.encoding = baseEncodingTable(be)
		} else if f.encoding == nil {
			f.encoding = baseEncodingTable("StandardEncoding")
		}
		if diffs, ok := enc.array(d, "Differences"); ok {
			f.differences = map[byte]rune{}
			code := 0
			for _, item := range diffs {
				switch v := d.resolve(item).(type) {
				case int64:
					code = int(v)
				case float64:
					code = int(v)
				case Name:
					if r, ok := glyphToRune(string(v)); ok && code >= 0 && code < 256 {
						f.differences[byte(code)] = r
					}
					code++
				}
			}
		}
	}
}

func (d *document) loadType0(dict Dict, f *font) {
	f.defaultWidth = 1000
	descs, ok := dict.array(d, "DescendantFonts")
	if !ok || len(descs) == 0 {
		return
	}
	desc, ok := d.resolve(descs[0]).(Dict)
	if !ok {
		return
	}
	if dw, ok := desc.float(d, "DW"); ok {
		f.defaultWidth = dw
	}
	if warr, ok := desc.array(d, "W"); ok {
		d.parseCIDWidths(warr, f)
	}
	if fd, ok := desc.dict(d, "FontDescriptor"); ok {
		d.applyDescriptor(fd, f)
		// Recover a glyph → Unicode map from the embedded font program so
		// text survives even when the PDF omits /ToUnicode.
		for _, key := range []Name{"FontFile2", "FontFile3"} {
			stm, ok := fd.stream(d, key)
			if !ok {
				continue
			}
			if data, err := d.decodeStream(stm); err == nil {
				if m := sfntGIDToUnicode(data); len(m) > 0 {
					f.gidToUnicode = m
				}
			}
			break
		}
	}
	if stm, ok := desc.stream(d, "CIDToGIDMap"); ok {
		if data, err := d.decodeStream(stm); err == nil {
			f.cidToGID = make([]uint16, len(data)/2)
			for i := range f.cidToGID {
				f.cidToGID[i] = uint16(data[2*i])<<8 | uint16(data[2*i+1])
			}
		}
	}
}

// parseCIDWidths decodes the /W array: entries are either
// "c [w1 w2 ...]" (consecutive CIDs from c) or "cFirst cLast w".
func (d *document) parseCIDWidths(arr Array, f *font) {
	i := 0
	for i < len(arr) {
		c1, ok := toInt(d.resolve(arr[i]))
		if !ok {
			return
		}
		i++
		if i >= len(arr) {
			return
		}
		switch v := d.resolve(arr[i]).(type) {
		case Array:
			for k, wv := range v {
				if w, ok := toFloat(d.resolve(wv)); ok {
					f.widths[int(c1)+k] = w
				}
			}
			i++
		default:
			c2, ok := toInt(v)
			if !ok {
				return
			}
			i++
			if i >= len(arr) {
				return
			}
			w, _ := toFloat(d.resolve(arr[i]))
			i++
			if c2-c1 > 65_536 {
				continue // implausible range; skip defensively
			}
			for c := c1; c <= c2; c++ {
				f.widths[int(c)] = w
			}
		}
	}
}

func (d *document) applyDescriptor(desc Dict, f *font) {
	d.captureFontProgram(desc, f)
	const (
		flagItalic    = 1 << 6
		flagForceBold = 1 << 18
	)
	if flags, ok := desc.int(d, "Flags"); ok {
		f.italic = f.italic || flags&flagItalic != 0
		f.bold = f.bold || flags&flagForceBold != 0
	}
	// CJK and subsetted fonts often carry weight only here, not in the name.
	if weight, ok := desc.float(d, "FontWeight"); ok && weight >= 600 {
		f.bold = true
	}
	if angle, ok := desc.float(d, "ItalicAngle"); ok && (angle <= -4 || angle >= 4) {
		f.italic = true
	}
	if mw, ok := desc.float(d, "MissingWidth"); ok && !f.type0 {
		f.defaultWidth = mw
	}
}

// captureFontProgram retains the embedded font file from a FontDescriptor so
// the renderer can draw the document's own glyphs. FontFile2 is raw TrueType;
// FontFile3 is CFF unless its /Subtype marks it OpenType.
func (d *document) captureFontProgram(desc Dict, f *font) {
	if f.program != nil {
		return
	}
	if stm, ok := desc.stream(d, "FontFile2"); ok {
		if data, err := d.decodeStream(stm); err == nil && len(data) > 0 {
			f.program, f.programFormat = data, "truetype"
			return
		}
	}
	if stm, ok := desc.stream(d, "FontFile3"); ok {
		if data, err := d.decodeStream(stm); err == nil && len(data) > 0 {
			f.program = data
			f.programFormat = "cff"
			if st, ok := stm.Dict.name(d, "Subtype"); ok && string(st) == "OpenType" {
				f.programFormat = "opentype"
			}
		}
	}
}

func stripSubsetPrefix(name string) string {
	// Subset fonts are named like "ABCDEF+Times-Roman".
	if len(name) > 7 && name[6] == '+' {
		allUpper := true
		for _, c := range name[:6] {
			if c < 'A' || c > 'Z' {
				allUpper = false
				break
			}
		}
		if allUpper {
			return name[7:]
		}
	}
	return name
}

// embeddedRef returns the font's program ref when an embedded program was
// captured, else "" (so fragments only reference renderable fonts).
func (f *font) embeddedRef() string {
	if f == nil || len(f.program) == 0 {
		return ""
	}
	return f.ref
}

// decodedRun is one character code decoded from a show-text string.
type decodedRun struct {
	text  string
	width float64 // glyph-space width (1/1000 em)
}

// decode maps the bytes of a show-text string to text and advances.
func (f *font) decode(s []byte) []decodedRun {
	var out []decodedRun
	if f.type0 {
		for i := 0; i+1 < len(s); i += 2 {
			cid := int(s[i])<<8 | int(s[i+1])
			out = append(out, decodedRun{text: f.textForCID(cid), width: f.widthFor(cid)})
		}
		return out
	}
	for _, b := range s {
		code := int(b)
		var fallback rune
		if f.differences != nil {
			if r, ok := f.differences[b]; ok {
				fallback = r
			}
		}
		if fallback == 0 && f.encoding != nil {
			fallback = f.encoding[b]
		}
		out = append(out, decodedRun{text: f.textFor(code, fallback), width: f.widthFor(code)})
	}
	return out
}

func (f *font) textFor(code int, fallback rune) string {
	if f.toUnicode != nil {
		if s, ok := f.toUnicode[code]; ok {
			return s
		}
	}
	if fallback == 0 || fallback == 0xFFFD {
		return ""
	}
	return string(fallback)
}

// textForCID resolves a Type0 CID to text: /ToUnicode first, then the
// embedded font's own cmap. Treating the raw CID as a code point is a last
// resort reserved for fonts that expose no mapping at all - with a font
// cmap present, an unmapped glyph is dropped rather than emitted as noise.
func (f *font) textForCID(cid int) string {
	if f.toUnicode != nil {
		if s, ok := f.toUnicode[cid]; ok {
			return s
		}
	}
	if f.gidToUnicode != nil {
		gid := cid
		if f.cidToGID != nil {
			if cid < len(f.cidToGID) {
				gid = int(f.cidToGID[cid])
			} else {
				gid = 0
			}
		}
		if r, ok := f.gidToUnicode[gid]; ok && r != 0 && r != 0xFFFD {
			return string(r)
		}
		return ""
	}
	if f.toUnicode != nil {
		// A ToUnicode CMap exists but does not cover this CID: emitting the
		// CID as a code point would be noise.
		return ""
	}
	r := rune(cid)
	if r == 0 || r == 0xFFFD {
		return ""
	}
	return string(r)
}

func (f *font) widthFor(code int) float64 {
	if w, ok := f.widths[code]; ok {
		return w
	}
	return f.defaultWidth
}

// spaceCode returns the code that /Tw word spacing applies to (byte 32 in
// simple fonts; single-byte code 32 never occurs in 2-byte type0 strings).
func (f *font) isWordSpace(code int) bool { return !f.type0 && code == 32 }

// parseToUnicode extracts code to string mappings from a ToUnicode CMap.
func parseToUnicode(data []byte) map[int]string {
	out := map[int]string{}
	l := newLexer(data)
	var stack []token
	for {
		t, err := l.next()
		if err != nil {
			// Skip a byte and continue: CMaps embed PostScript we don't model.
			l.pos++
			l.peeked = nil
			if l.pos >= len(l.data) {
				break
			}
			continue
		}
		if t.kind == tokEOF {
			break
		}
		if t.kind == tokKeyword {
			switch string(t.val) {
			case "beginbfchar":
				parseBfChar(l, out)
			case "beginbfrange":
				parseBfRange(l, out)
			}
			stack = stack[:0]
			continue
		}
		stack = append(stack, t)
		if len(stack) > 64 {
			stack = stack[:0]
		}
	}
	return out
}

func parseBfChar(l *lexer, out map[int]string) {
	for {
		t, err := l.next()
		if err != nil || t.kind == tokEOF || t.keyword("endbfchar") {
			return
		}
		if t.kind != tokString {
			continue
		}
		dst, err := l.next()
		if err != nil || dst.kind != tokString {
			return
		}
		out[bytesToCode(t.val)] = decodeUTF16BE(dst.val)
	}
}

func parseBfRange(l *lexer, out map[int]string) {
	for {
		lo, err := l.next()
		if err != nil || lo.kind == tokEOF || lo.keyword("endbfrange") {
			return
		}
		if lo.kind != tokString {
			continue
		}
		hi, err := l.next()
		if err != nil || hi.kind != tokString {
			return
		}
		dstTok, err := l.peek(0)
		if err != nil {
			return
		}
		loC, hiC := bytesToCode(lo.val), bytesToCode(hi.val)
		if hiC < loC || hiC-loC > 65_536 {
			return
		}
		if dstTok.kind == tokArrayOpen {
			obj, err := l.parseObject()
			if err != nil {
				return
			}
			arr, _ := obj.(Array)
			for i := 0; i <= hiC-loC && i < len(arr); i++ {
				if s, ok := arr[i].(String); ok {
					out[loC+i] = decodeUTF16BE(s)
				}
			}
			continue
		}
		dst, err := l.next()
		if err != nil || dst.kind != tokString {
			return
		}
		base := append([]byte{}, dst.val...)
		for i := 0; i <= hiC-loC; i++ {
			out[loC+i] = decodeUTF16BE(base)
			// Increment the last code unit for the next mapping.
			for k := len(base) - 1; k >= 0; k-- {
				base[k]++
				if base[k] != 0 {
					break
				}
			}
		}
	}
}

func bytesToCode(b []byte) int {
	v := 0
	for _, x := range b {
		v = v<<8 | int(x)
	}
	return v
}
