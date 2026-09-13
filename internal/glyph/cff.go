package glyph

import (
	"errors"
	"math"
)

// CFF/Type2 charstring outline support. This handles the "OTTO" OpenType/CFF
// flavour and bare CFF programs (PDF FontFile3, Subtype Type1C / CIDFontType0C).
// Outlines are produced per glyph id; a Type2 charstring interpreter walks the
// path operators and emits cubic Béziers into a glyph.Path. Pure standard
// library — no third-party font code.

// CFF is a parsed CFF font table: enough to render any glyph by id.
type CFF struct {
	charStrings [][]byte
	gsubrs      [][]byte
	lsubrs      [][]byte   // local subrs (non-CID fonts)
	fdSelect    []uint8    // per-glyph FD index (CID fonts); nil otherwise
	fdLocal     [][][]byte // local subrs per FD (CID fonts)
	isCID       bool
	defaultW    float64
	nominalW    float64
}

// ParseCFF parses a raw CFF font program.
func ParseCFF(data []byte) (*CFF, error) {
	if len(data) < 4 {
		return nil, errors.New("glyph: CFF too short")
	}
	hdrSize := int(data[2])
	if hdrSize < 4 || hdrSize > len(data) {
		return nil, errors.New("glyph: bad CFF header")
	}
	pos := hdrSize
	// Name INDEX, Top DICT INDEX, String INDEX, Global Subr INDEX.
	_, pos, err := readIndex(data, pos)
	if err != nil {
		return nil, err
	}
	topDicts, pos, err := readIndex(data, pos)
	if err != nil {
		return nil, err
	}
	_, pos, err = readIndex(data, pos) // string index (unused for outlines)
	if err != nil {
		return nil, err
	}
	gsubrs, _, err := readIndex(data, pos)
	if err != nil {
		return nil, err
	}
	if len(topDicts) == 0 {
		return nil, errors.New("glyph: empty Top DICT INDEX")
	}
	top := parseDict(topDicts[0])

	f := &CFF{gsubrs: gsubrs}
	csOff := dictInt(top, 17, -1) // CharStrings
	if csOff < 0 || csOff >= len(data) {
		return nil, errors.New("glyph: missing CharStrings")
	}
	f.charStrings, _, err = readIndex(data, csOff)
	if err != nil {
		return nil, err
	}

	// CID-keyed fonts carry FDArray + FDSelect; others carry one Private DICT.
	if fdaOff, ok := dictOp(top, 1236); ok && len(fdaOff) > 0 { // 12 36 FDArray
		f.isCID = true
		if err := f.loadFDArray(data, int(fdaOff[0])); err != nil {
			return nil, err
		}
		if fdsOff, ok := dictOp(top, 1237); ok && len(fdsOff) > 0 { // 12 37 FDSelect
			f.fdSelect = parseFDSelect(data, int(fdsOff[0]), len(f.charStrings))
		}
	} else if priv, ok := dictOp(top, 18); ok && len(priv) == 2 {
		size, off := int(priv[0]), int(priv[1])
		f.loadPrivate(data, off, size, &f.lsubrs, &f.defaultW, &f.nominalW)
	}
	return f, nil
}

func (f *CFF) loadFDArray(data []byte, off int) error {
	fdIndex, _, err := readIndex(data, off)
	if err != nil {
		return err
	}
	for _, fd := range fdIndex {
		d := parseDict(fd)
		var lsubrs [][]byte
		var dw, nw float64
		if priv, ok := dictOp(d, 18); ok && len(priv) == 2 {
			f.loadPrivate(data, int(priv[1]), int(priv[0]), &lsubrs, &dw, &nw)
		}
		f.fdLocal = append(f.fdLocal, lsubrs)
	}
	return nil
}

func (f *CFF) loadPrivate(data []byte, off, size int, lsubrs *[][]byte, dw, nw *float64) {
	if off < 0 || size <= 0 || off+size > len(data) {
		return
	}
	priv := parseDict(data[off : off+size])
	*dw = float64(dictInt(priv, 20, 0)) // defaultWidthX
	*nw = float64(dictInt(priv, 21, 0)) // nominalWidthX
	if so := dictInt(priv, 19, -1); so >= 0 { // Subrs (relative to Private)
		if s, _, err := readIndex(data, off+so); err == nil {
			*lsubrs = s
		}
	}
}

// NumGlyphs is the number of charstrings (glyphs) in the font.
func (f *CFF) NumGlyphs() int { return len(f.charStrings) }

// GlyphContours returns glyph gid's outline as flattened contours. CFF uses
// the same y-up coordinate system as TrueType (font units).
func (f *CFF) GlyphContours(gid uint16) ([][]Point, error) {
	i := int(gid)
	if i < 0 || i >= len(f.charStrings) {
		return nil, nil
	}
	lsubrs := f.lsubrs
	if f.isCID {
		fd := 0
		if f.fdSelect != nil && i < len(f.fdSelect) {
			fd = int(f.fdSelect[i])
		}
		if fd < len(f.fdLocal) {
			lsubrs = f.fdLocal[fd]
		}
	}
	ctx := &t2ctx{
		path:   &Path{},
		gsubrs: f.gsubrs,
		lsubrs: lsubrs,
		gbias:  subrBias(len(f.gsubrs)),
		lbias:  subrBias(len(lsubrs)),
	}
	if err := ctx.run(f.charStrings[i], 0); err != nil {
		return nil, err
	}
	ctx.path.Close()
	return ctx.path.Contours(), nil
}

// subrBias is the Type2 subroutine index bias.
func subrBias(n int) int {
	switch {
	case n < 1240:
		return 107
	case n < 33900:
		return 1131
	default:
		return 32768
	}
}

// t2ctx is the state of a running Type2 charstring interpreter.
type t2ctx struct {
	path         *Path
	stack        []float64
	x, y         float64
	nStems       int
	widthParsed  bool
	open         bool
	gsubrs       [][]byte
	lsubrs       [][]byte
	gbias, lbias int
}

func (c *t2ctx) push(v float64) {
	if len(c.stack) < 64 {
		c.stack = append(c.stack, v)
	}
}
func (c *t2ctx) clear() { c.stack = c.stack[:0] }

func (c *t2ctx) moveStart() {
	if c.open {
		c.path.Close()
	}
	c.path.MoveTo(Point{c.x, c.y})
	c.open = true
}

// takeWidth consumes an optional leading width operand. even=true means the
// operator expects an even number of remaining args (stems/rmoveto); the width
// is present when there is one extra arg.
func (c *t2ctx) takeWidth(even bool) {
	if c.widthParsed {
		return
	}
	c.widthParsed = true
	odd := len(c.stack)%2 == 1
	if even && odd {
		c.stack = c.stack[1:] // discard width
	}
}

func (c *t2ctx) run(code []byte, depth int) error {
	if depth > 10 {
		return errors.New("glyph: charstring recursion too deep")
	}
	i := 0
	for i < len(code) {
		b := code[i]
		i++
		if b >= 32 || b == 28 {
			// Operand.
			var v float64
			switch {
			case b == 28:
				if i+2 > len(code) {
					return errShort
				}
				v = float64(int16(uint16(code[i])<<8 | uint16(code[i+1])))
				i += 2
			case b < 247:
				v = float64(int(b) - 139)
			case b < 251:
				if i >= len(code) {
					return errShort
				}
				v = float64((int(b)-247)*256 + int(code[i]) + 108)
				i++
			case b < 255:
				if i >= len(code) {
					return errShort
				}
				v = float64(-(int(b)-251)*256 - int(code[i]) - 108)
				i++
			default: // 255: 16.16 fixed
				if i+4 > len(code) {
					return errShort
				}
				iv := int32(uint32(code[i])<<24 | uint32(code[i+1])<<16 | uint32(code[i+2])<<8 | uint32(code[i+3]))
				v = float64(iv) / 65536.0
				i += 4
			}
			c.push(v)
			continue
		}

		switch b {
		case 1, 3, 18, 23: // hstem vstem hstemhm vstemhm
			c.takeWidth(true)
			c.nStems += len(c.stack) / 2
			c.clear()
		case 19, 20: // hintmask cntrmask
			c.takeWidth(true)
			c.nStems += len(c.stack) / 2
			c.clear()
			i += (c.nStems + 7) / 8 // skip mask bytes
		case 21: // rmoveto
			c.takeWidth(true)
			if len(c.stack) >= 2 {
				c.x += c.stack[0]
				c.y += c.stack[1]
			}
			c.moveStart()
			c.clear()
		case 22: // hmoveto
			c.takeWidthN(1)
			if len(c.stack) >= 1 {
				c.x += c.stack[0]
			}
			c.moveStart()
			c.clear()
		case 4: // vmoveto
			c.takeWidthN(1)
			if len(c.stack) >= 1 {
				c.y += c.stack[0]
			}
			c.moveStart()
			c.clear()
		case 5: // rlineto
			for j := 0; j+1 < len(c.stack); j += 2 {
				c.x += c.stack[j]
				c.y += c.stack[j+1]
				c.path.LineTo(Point{c.x, c.y})
			}
			c.clear()
		case 6, 7: // hlineto / vlineto (alternating)
			horiz := b == 6
			for j := 0; j < len(c.stack); j++ {
				if horiz {
					c.x += c.stack[j]
				} else {
					c.y += c.stack[j]
				}
				c.path.LineTo(Point{c.x, c.y})
				horiz = !horiz
			}
			c.clear()
		case 8: // rrcurveto
			for j := 0; j+5 < len(c.stack); j += 6 {
				c.curve(c.stack[j], c.stack[j+1], c.stack[j+2], c.stack[j+3], c.stack[j+4], c.stack[j+5])
			}
			c.clear()
		case 24: // rcurveline
			j := 0
			for ; j+5 < len(c.stack)-2; j += 6 {
				c.curve(c.stack[j], c.stack[j+1], c.stack[j+2], c.stack[j+3], c.stack[j+4], c.stack[j+5])
			}
			if j+1 < len(c.stack) {
				c.x += c.stack[j]
				c.y += c.stack[j+1]
				c.path.LineTo(Point{c.x, c.y})
			}
			c.clear()
		case 25: // rlinecurve
			j := 0
			for ; j+1 < len(c.stack)-6; j += 2 {
				c.x += c.stack[j]
				c.y += c.stack[j+1]
				c.path.LineTo(Point{c.x, c.y})
			}
			if j+5 < len(c.stack) {
				c.curve(c.stack[j], c.stack[j+1], c.stack[j+2], c.stack[j+3], c.stack[j+4], c.stack[j+5])
			}
			c.clear()
		case 26: // vvcurveto
			j := 0
			var dx1 float64
			if len(c.stack)%4 == 1 {
				dx1 = c.stack[0]
				j = 1
			}
			for ; j+3 < len(c.stack); j += 4 {
				c.curve(dx1, c.stack[j], c.stack[j+1], c.stack[j+2], 0, c.stack[j+3])
				dx1 = 0
			}
			c.clear()
		case 27: // hhcurveto
			j := 0
			var dy1 float64
			if len(c.stack)%4 == 1 {
				dy1 = c.stack[0]
				j = 1
			}
			for ; j+3 < len(c.stack); j += 4 {
				c.curve(c.stack[j], dy1, c.stack[j+1], c.stack[j+2], c.stack[j+3], 0)
				dy1 = 0
			}
			c.clear()
		case 30, 31: // vhcurveto / hvcurveto (alternating)
			c.altCurve(b == 31)
			c.clear()
		case 10: // callsubr
			if len(c.stack) == 0 {
				return errStack
			}
			idx := int(c.stack[len(c.stack)-1]) + c.lbias
			c.stack = c.stack[:len(c.stack)-1]
			if idx < 0 || idx >= len(c.lsubrs) {
				return errSubr
			}
			if err := c.run(c.lsubrs[idx], depth+1); err != nil {
				return err
			}
		case 29: // callgsubr
			if len(c.stack) == 0 {
				return errStack
			}
			idx := int(c.stack[len(c.stack)-1]) + c.gbias
			c.stack = c.stack[:len(c.stack)-1]
			if idx < 0 || idx >= len(c.gsubrs) {
				return errSubr
			}
			if err := c.run(c.gsubrs[idx], depth+1); err != nil {
				return err
			}
		case 11: // return
			return nil
		case 14: // endchar
			c.takeWidth(true)
			if c.open {
				c.path.Close()
				c.open = false
			}
			return nil
		case 12: // escape (flex and arithmetic)
			if i >= len(code) {
				return errShort
			}
			op2 := code[i]
			i++
			c.escape(op2)
			c.clear()
		default:
			// Unknown operator: clear and continue defensively.
			c.clear()
		}
	}
	return nil
}

func (c *t2ctx) takeWidthN(n int) {
	if c.widthParsed {
		return
	}
	c.widthParsed = true
	if len(c.stack) > n {
		c.stack = c.stack[len(c.stack)-n:]
	}
}

// curve appends a cubic relative to the current point.
func (c *t2ctx) curve(dx1, dy1, dx2, dy2, dx3, dy3 float64) {
	c1 := Point{c.x + dx1, c.y + dy1}
	c2 := Point{c1.X + dx2, c1.Y + dy2}
	end := Point{c2.X + dx3, c2.Y + dy3}
	c.path.CubicTo(c1, c2, end)
	c.x, c.y = end.X, end.Y
}

// altCurve handles vhcurveto/hvcurveto: sequences of curves alternating between
// starting horizontal and starting vertical, with an optional trailing df.
func (c *t2ctx) altCurve(startHoriz bool) {
	s := c.stack
	n := len(s)
	j := 0
	horiz := startHoriz
	for n-j >= 4 {
		last := n - j == 5
		var dx1, dy1, dx2, dy2, dx3, dy3 float64
		if horiz {
			dx1 = s[j]
			dx2 = s[j+1]
			dy2 = s[j+2]
			dy3 = s[j+3]
			if last {
				dx3 = s[j+4]
			}
		} else {
			dy1 = s[j]
			dx2 = s[j+1]
			dy2 = s[j+2]
			dx3 = s[j+3]
			if last {
				dy3 = s[j+4]
			}
		}
		c.curve(dx1, dy1, dx2, dy2, dx3, dy3)
		j += 4
		horiz = !horiz
	}
}

func (c *t2ctx) escape(op byte) {
	s := c.stack
	switch op {
	case 34: // hflex
		if len(s) >= 7 {
			c.curve(s[0], 0, s[1], s[2], s[3], 0)
			c.curve(s[4], 0, s[5], -s[2], s[6], 0)
		}
	case 36: // hflex1
		if len(s) >= 9 {
			c.curve(s[0], s[1], s[2], s[3], s[4], 0)
			c.curve(s[5], 0, s[6], s[7], s[8], -(s[1] + s[3] + s[7]))
		}
	case 35: // flex
		if len(s) >= 12 {
			c.curve(s[0], s[1], s[2], s[3], s[4], s[5])
			c.curve(s[6], s[7], s[8], s[9], s[10], s[11])
		}
	case 37: // flex1
		if len(s) >= 11 {
			dx := s[0] + s[2] + s[4] + s[6] + s[8]
			dy := s[1] + s[3] + s[5] + s[7] + s[9]
			c.curve(s[0], s[1], s[2], s[3], s[4], s[5])
			if math.Abs(dx) > math.Abs(dy) {
				c.curve(s[6], s[7], s[8], s[9], s[10], -dy)
			} else {
				c.curve(s[6], s[7], s[8], s[9], -dx, s[10])
			}
		}
	}
}

var (
	errShort = errors.New("glyph: charstring truncated")
	errStack = errors.New("glyph: charstring stack underflow")
	errSubr  = errors.New("glyph: subr index out of range")
)

// readIndex parses a CFF INDEX at pos, returning the entries and the position
// just past the INDEX.
func readIndex(data []byte, pos int) ([][]byte, int, error) {
	if pos < 0 || pos+2 > len(data) {
		return nil, pos, errors.New("glyph: INDEX out of range")
	}
	count := int(be16(data, pos))
	pos += 2
	if count == 0 {
		return nil, pos, nil
	}
	if pos >= len(data) {
		return nil, pos, errShort
	}
	offSize := int(data[pos])
	pos++
	if offSize < 1 || offSize > 4 {
		return nil, pos, errors.New("glyph: bad INDEX offSize")
	}
	readOff := func(p int) int {
		v := 0
		for k := 0; k < offSize; k++ {
			v = v<<8 | int(data[p+k])
		}
		return v
	}
	offEnd := pos + (count+1)*offSize
	if offEnd > len(data) {
		return nil, pos, errShort
	}
	offsets := make([]int, count+1)
	for k := 0; k <= count; k++ {
		offsets[k] = readOff(pos + k*offSize)
	}
	base := offEnd - 1 // offsets are 1-based from the byte before the data
	out := make([][]byte, count)
	for k := 0; k < count; k++ {
		s, e := base+offsets[k], base+offsets[k+1]
		if s < 0 || e > len(data) || s > e {
			return nil, pos, errShort
		}
		out[k] = data[s:e]
	}
	return out, base + offsets[count], nil
}

// parseDict parses a CFF DICT into operator→operands. Two-byte (escape)
// operators are keyed as 1200+op2.
func parseDict(b []byte) map[int][]float64 {
	out := map[int][]float64{}
	var operands []float64
	i := 0
	for i < len(b) {
		v := b[i]
		switch {
		case v <= 21: // operator
			op := int(v)
			i++
			if v == 12 && i < len(b) {
				op = 1200 + int(b[i])
				i++
			}
			out[op] = append([]float64(nil), operands...)
			operands = operands[:0]
		case v == 28:
			if i+3 > len(b) {
				return out
			}
			operands = append(operands, float64(int16(uint16(b[i+1])<<8|uint16(b[i+2]))))
			i += 3
		case v == 29:
			if i+5 > len(b) {
				return out
			}
			operands = append(operands, float64(int32(uint32(b[i+1])<<24|uint32(b[i+2])<<16|uint32(b[i+3])<<8|uint32(b[i+4]))))
			i += 5
		case v == 30: // real (BCD)
			i++
			f, ni := parseBCD(b, i)
			operands = append(operands, f)
			i = ni
		case v >= 32 && v <= 246:
			operands = append(operands, float64(int(v)-139))
			i++
		case v >= 247 && v <= 250:
			if i+2 > len(b) {
				return out
			}
			operands = append(operands, float64((int(v)-247)*256+int(b[i+1])+108))
			i += 2
		case v >= 251 && v <= 254:
			if i+2 > len(b) {
				return out
			}
			operands = append(operands, float64(-(int(v)-251)*256-int(b[i+1])-108))
			i += 2
		default:
			i++
		}
	}
	return out
}

func parseBCD(b []byte, i int) (float64, int) {
	var sb []byte
	for i < len(b) {
		byteVal := b[i]
		i++
		for _, nib := range []byte{byteVal >> 4, byteVal & 0xf} {
			switch nib {
			case 0x0, 0x1, 0x2, 0x3, 0x4, 0x5, 0x6, 0x7, 0x8, 0x9:
				sb = append(sb, '0'+nib)
			case 0xa:
				sb = append(sb, '.')
			case 0xb:
				sb = append(sb, 'E')
			case 0xc:
				sb = append(sb, 'E', '-')
			case 0xe:
				sb = append(sb, '-')
			case 0xf:
				return parseFloat(string(sb)), i
			}
		}
	}
	return parseFloat(string(sb)), i
}

func parseFloat(s string) float64 {
	// Minimal float parse for DICT reals; failures yield 0.
	var f float64
	var neg bool
	i := 0
	if i < len(s) && s[i] == '-' {
		neg = true
		i++
	}
	intPart := 0.0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		intPart = intPart*10 + float64(s[i]-'0')
		i++
	}
	f = intPart
	if i < len(s) && s[i] == '.' {
		i++
		frac, scale := 0.0, 1.0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			frac = frac*10 + float64(s[i]-'0')
			scale *= 10
			i++
		}
		f += frac / scale
	}
	if i < len(s) && (s[i] == 'E' || s[i] == 'e') {
		i++
		eneg := false
		if i < len(s) && s[i] == '-' {
			eneg = true
			i++
		}
		exp := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			exp = exp*10 + int(s[i]-'0')
			i++
		}
		p := math.Pow(10, float64(exp))
		if eneg {
			f /= p
		} else {
			f *= p
		}
	}
	if neg {
		f = -f
	}
	return f
}

func dictOp(d map[int][]float64, op int) ([]float64, bool) {
	v, ok := d[op]
	return v, ok
}

func dictInt(d map[int][]float64, op, def int) int {
	if v, ok := d[op]; ok && len(v) > 0 {
		return int(v[len(v)-1])
	}
	return def
}

// parseFDSelect reads an FDSelect table mapping each glyph to an FD index.
func parseFDSelect(data []byte, off, nGlyphs int) []uint8 {
	if off < 0 || off >= len(data) || nGlyphs <= 0 {
		return nil
	}
	out := make([]uint8, nGlyphs)
	switch data[off] {
	case 0:
		if off+1+nGlyphs > len(data) {
			return nil
		}
		for i := 0; i < nGlyphs; i++ {
			out[i] = data[off+1+i]
		}
	case 3:
		if off+3 > len(data) {
			return nil
		}
		nRanges := int(be16(data, off+1))
		p := off + 3
		for r := 0; r < nRanges; r++ {
			if p+5 > len(data) {
				break
			}
			first := int(be16(data, p))
			fd := data[p+2]
			next := int(be16(data, p+3))
			for g := first; g < next && g < nGlyphs; g++ {
				out[g] = fd
			}
			p += 3
		}
	default:
		return nil
	}
	return out
}
