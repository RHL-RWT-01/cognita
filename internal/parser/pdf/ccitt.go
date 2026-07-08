package pdf

import (
	"fmt"
	"image"
)

// CCITT Group 3/4 fax decoding (ITU-T T.4 / T.6).
//
// Black-and-white scans and photocopies are almost always stored in PDF as
// CCITTFaxDecode image XObjects: a 1-bit-per-pixel bilevel raster compressed
// with run-length codes. Go's standard library has no CCITT decoder, so this
// file implements one from the specification, keeping the parser dependency
// free. Group 4 (K < 0, pure two-dimensional T.6) is the common case and is
// fully supported; one-dimensional Group 3 (K == 0, T.4 MH) is supported too.
//
// The decoder is defensive: any malformed code returns the rows decoded so
// far as a gray image rather than failing the whole document, matching the
// rest of the PDF parser's "hostile input must not break extraction" stance.

// ccittParams are the CCITTFaxDecode /DecodeParms that shape decoding.
type ccittParams struct {
	k            int
	columns      int
	rows         int
	blackIs1     bool
	byteAlign    bool
	invertDecode bool
}

func (d *document) ccittParamsFor(stm *Stream) ccittParams {
	p := ccittParams{k: 0, columns: 1728}
	parms := d.filterParms(stm, "CCITTFaxDecode", "CCF")
	if parms != nil {
		if v, ok := parms.int(d, "K"); ok {
			p.k = int(v)
		}
		if v, ok := parms.int(d, "Columns"); ok {
			p.columns = int(v)
		}
		if v, ok := parms.int(d, "Rows"); ok {
			p.rows = int(v)
		}
		if v, ok := parms.get(d, "BlackIs1").(bool); ok {
			p.blackIs1 = v
		}
		if v, ok := parms.get(d, "EncodedByteAlign").(bool); ok {
			p.byteAlign = v
		}
	}
	// Rows default to the image /Height when the params omit them.
	if p.rows <= 0 {
		if h, ok := stm.Dict.int(d, "Height"); ok {
			p.rows = int(h)
		}
	}
	if w, ok := stm.Dict.int(d, "Width"); ok && int(w) > 0 {
		p.columns = int(w) // the image dict Width is authoritative
	}
	p.invertDecode = decodeInverted(d, stm)
	return p
}

// filterParms returns the DecodeParms dict that applies to the named filter,
// handling both the single-dict and per-filter-array forms.
func (d *document) filterParms(stm *Stream, names ...string) Dict {
	filters, _ := stm.Dict.array(d, "Filter")
	// Single filter: /DecodeParms may be a bare dict.
	if single, ok := d.resolve(stm.Dict["DecodeParms"]).(Dict); ok {
		return single
	}
	if single, ok := d.resolve(stm.Dict["DP"]).(Dict); ok {
		return single
	}
	parmsArr, _ := stm.Dict.array(d, "DecodeParms")
	if parmsArr == nil {
		parmsArr, _ = stm.Dict.array(d, "DP")
	}
	for i, f := range filters {
		name, _ := d.resolve(f).(Name)
		for _, want := range names {
			if string(name) == want && i < len(parmsArr) {
				if pd, ok := d.resolve(parmsArr[i]).(Dict); ok {
					return pd
				}
			}
		}
	}
	return nil
}

// decodeCCITT decodes a CCITTFaxDecode image stream into a grayscale image.
func (d *document) decodeCCITT(stm *Stream) (image.Image, error) {
	raw, err := d.decodeStream(stm) // final CCITT filter passes bytes through
	if err != nil {
		return nil, err
	}
	p := d.ccittParamsFor(stm)
	if p.columns <= 0 || p.rows <= 0 {
		return nil, fmt.Errorf("pdf: ccitt image without dimensions")
	}
	if p.k > 0 {
		return nil, fmt.Errorf("pdf: ccitt Group 3 2D (K>0) not supported")
	}
	dec := &ccittDecoder{
		br:      &bitReader{data: raw},
		columns: p.columns,
		rows:    p.rows,
		twoD:    p.k < 0,
		align:   p.byteAlign,
	}
	pix := dec.decode()

	// Map decoded pixels to gray. The T.6/T.4 algorithm fixes colours by the
	// "first run of every line is white" convention, so black runs are truly
	// black regardless of BlackIs1; BlackIs1 and /Decode only flip polarity.
	img := image.NewGray(image.Rect(0, 0, p.columns, p.rows))
	black, white := byte(0), byte(255)
	if p.blackIs1 != p.invertDecode {
		black, white = white, black
	}
	rowLen := (p.columns + 7) / 8
	for y := 0; y < p.rows; y++ {
		for x := 0; x < p.columns; x++ {
			bit := pix[y*rowLen+x/8] >> (7 - uint(x%8)) & 1
			v := white
			if bit == 1 { // 1 = black in our packed buffer
				v = black
			}
			img.Pix[y*img.Stride+x] = v
		}
	}
	return img, nil
}

// bitReader reads bits MSB-first from a byte slice.
type bitReader struct {
	data []byte
	pos  int // bit offset
}

func (r *bitReader) readBit() (int, bool) {
	byteIdx := r.pos / 8
	if byteIdx >= len(r.data) {
		return 0, false
	}
	bit := int(r.data[byteIdx] >> (7 - uint(r.pos%8)) & 1)
	r.pos++
	return bit, true
}

func (r *bitReader) align() {
	if r.pos%8 != 0 {
		r.pos += 8 - r.pos%8
	}
}

// ccittDecoder holds decode state for one image.
type ccittDecoder struct {
	br      *bitReader
	columns int
	rows    int
	twoD    bool // Group 4 (T.6) when true, else 1D Group 3 (T.4 MH)
	align   bool
	packed  []byte
	rowLen  int
}

func (c *ccittDecoder) decode() []byte {
	c.rowLen = (c.columns + 7) / 8
	c.packed = make([]byte, c.rowLen*c.rows)
	ref := []int{c.columns, c.columns} // reference line: all white
	for y := 0; y < c.rows; y++ {
		var line []int
		var ok bool
		if c.twoD {
			line, ok = c.decode2D(ref)
		} else {
			line, ok = c.decode1D()
		}
		if !ok {
			break // out of data or EOFB: return what we have
		}
		c.emit(y, line)
		ref = append(line, c.columns, c.columns)
		if c.align {
			c.br.align()
		}
	}
	return c.packed
}

// emit rasterizes a line's transition list into the packed buffer. The line
// starts white; each transition flips colour. Bit 1 marks black pixels.
func (c *ccittDecoder) emit(y int, transitions []int) {
	pos, black := 0, false
	base := y * c.rowLen
	for _, t := range transitions {
		if t > c.columns {
			t = c.columns
		}
		if black {
			for x := pos; x < t; x++ {
				c.packed[base+x/8] |= 1 << (7 - uint(x%8))
			}
		}
		pos = t
		black = !black
	}
	if black {
		for x := pos; x < c.columns; x++ {
			c.packed[base+x/8] |= 1 << (7 - uint(x%8))
		}
	}
}

// decode1D decodes a single T.4 one-dimensional (Modified Huffman) line.
func (c *ccittDecoder) decode1D() ([]int, bool) {
	var line []int
	a0, black := 0, false
	for a0 < c.columns {
		run, ok := c.readRun(black)
		if !ok {
			return line, len(line) > 0
		}
		a0 += run
		if a0 > c.columns {
			a0 = c.columns
		}
		line = append(line, a0)
		black = !black
	}
	return line, true
}

// Two-dimensional (T.6) mode codes.
const (
	modePass = iota
	modeHorizontal
	modeV0
	modeVR1
	modeVR2
	modeVR3
	modeVL1
	modeVL2
	modeVL3
	modeEOFB
)

// decode2D decodes one T.6 (Group 4) coding line against the reference line.
func (c *ccittDecoder) decode2D(ref []int) ([]int, bool) {
	var line []int
	a0 := -1
	color := 0 // 0 = white, 1 = black
	for a0 < c.columns {
		mode, ok := c.readMode()
		if !ok || mode == modeEOFB {
			return line, len(line) > 0 && mode == modeEOFB
		}
		b1, b1i := findB1(ref, a0, color, c.columns)
		switch mode {
		case modePass:
			b2 := c.columns
			if b1i+1 < len(ref) {
				b2 = ref[b1i+1]
			}
			a0 = b2 // colour unchanged, no transition recorded
		case modeHorizontal:
			r1, ok1 := c.readRun(color == 1)
			r2, ok2 := c.readRun(color == 0)
			if !ok1 || !ok2 {
				return line, false
			}
			start := a0
			if start < 0 {
				start = 0
			}
			a1 := start + r1
			a2 := a1 + r2
			line = append(line, clamp(a1, c.columns), clamp(a2, c.columns))
			a0 = a2
		default: // vertical modes
			a1 := b1 + vDelta(mode)
			line = append(line, clamp(a1, c.columns))
			a0 = a1
			color = 1 - color
		}
	}
	return line, true
}

func clamp(v, max int) int {
	if v < 0 {
		return 0
	}
	if v > max {
		return max
	}
	return v
}

func vDelta(mode int) int {
	switch mode {
	case modeVR1:
		return 1
	case modeVR2:
		return 2
	case modeVR3:
		return 3
	case modeVL1:
		return -1
	case modeVL2:
		return -2
	case modeVL3:
		return -3
	}
	return 0
}

// findB1 returns the first changing element on the reference line strictly to
// the right of a0 whose colour is opposite to the current coding colour, and
// its index. Reference transitions alternate colour starting black (the first
// changing element of a line that begins white is where it turns black).
func findB1(ref []int, a0, color, columns int) (int, int) {
	i := 0
	for i < len(ref) && ref[i] <= a0 {
		i++
	}
	// Colour of transition i: even index -> black(1), odd -> white(0).
	if i < len(ref) {
		ci := 1 - (i % 2)
		if ci != 1-color {
			i++
		}
	}
	if i >= len(ref) {
		return columns, len(ref)
	}
	return ref[i], i
}

// readMode reads one T.6 two-dimensional mode code.
func (c *ccittDecoder) readMode() (int, bool) {
	b, ok := c.br.readBit()
	if !ok {
		return 0, false
	}
	if b == 1 {
		return modeV0, true // 1
	}
	b, ok = c.br.readBit()
	if !ok {
		return 0, false
	}
	if b == 1 { // 01x
		if b, ok = c.br.readBit(); !ok {
			return 0, false
		}
		if b == 1 {
			return modeVR1, true // 011
		}
		return modeVL1, true // 010
	}
	// 00
	if b, ok = c.br.readBit(); !ok {
		return 0, false
	}
	if b == 1 {
		return modeHorizontal, true // 001
	}
	// 000
	if b, ok = c.br.readBit(); !ok {
		return 0, false
	}
	if b == 1 {
		return modePass, true // 0001
	}
	// 0000
	if b, ok = c.br.readBit(); !ok {
		return 0, false
	}
	if b == 1 { // 00001x
		if b, ok = c.br.readBit(); !ok {
			return 0, false
		}
		if b == 1 {
			return modeVR2, true // 000011
		}
		return modeVL2, true // 000010
	}
	// 00000
	if b, ok = c.br.readBit(); !ok {
		return 0, false
	}
	if b == 1 { // 000001x
		if b, ok = c.br.readBit(); !ok {
			return 0, false
		}
		if b == 1 {
			return modeVR3, true // 0000011
		}
		return modeVL3, true // 0000010
	}
	// 000000... : EOFB / extension / padding -> treat as end of data.
	return modeEOFB, true
}

// readRun reads a full run length (makeup codes then a terminating code) for
// the given colour (black=true) using the Modified Huffman tables.
func (c *ccittDecoder) readRun(black bool) (int, bool) {
	table := whiteCodes
	if black {
		table = blackCodes
	}
	total := 0
	for {
		run, ok := c.readCode(table)
		if !ok {
			return 0, false
		}
		total += run
		if run < 64 { // terminating code
			return total, true
		}
	}
}

// readCode reads one Huffman code from a table by longest-prefix match. Codes
// are at most 13 bits and prefix-free, so the first match is correct.
func (c *ccittDecoder) readCode(table map[uint32]int) (int, bool) {
	acc, n := 0, 0
	for n < 14 {
		b, ok := c.br.readBit()
		if !ok {
			return 0, false
		}
		acc = acc<<1 | b
		n++
		if run, ok := table[codeKey(n, acc)]; ok {
			return run, true
		}
	}
	return 0, false
}

func codeKey(n, bits int) uint32 { return uint32(n)<<16 | uint32(bits) }
