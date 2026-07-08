package pdf

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"fmt"
	"io"
)

// decodeStream applies a stream's /Filter chain (with /DecodeParms) to its
// raw data. Image-only codecs (DCTDecode, JPXDecode, CCITTFaxDecode,
// JBIG2Decode) are passed through untouched: their consumers treat the
// bytes as an encoded image.
func (d *document) decodeStream(s *Stream) ([]byte, error) {
	filters, _ := s.Dict.array(d, "Filter")
	parmsArr, _ := s.Dict.array(d, "DecodeParms")
	if parmsArr == nil {
		parmsArr, _ = s.Dict.array(d, "DP") // abbreviated form (inline images)
	}
	data := s.Raw
	for i, f := range filters {
		name, ok := d.resolve(f).(Name)
		if !ok {
			return nil, fmt.Errorf("pdf: filter %d is %s, want name", i, objType(f))
		}
		var parms Dict
		if i < len(parmsArr) {
			parms, _ = d.resolve(parmsArr[i]).(Dict)
		}
		out, err := applyFilter(d, name, data, parms)
		if err != nil {
			return nil, fmt.Errorf("pdf: filter %s: %w", name, err)
		}
		data = out
	}
	return data, nil
}

// isImageCodec reports whether the final filter of a stream is an image
// codec rather than a data filter.
func (d *document) finalImageCodec(s *Stream) (Name, bool) {
	filters, _ := s.Dict.array(d, "Filter")
	if len(filters) == 0 {
		return "", false
	}
	name, _ := d.resolve(filters[len(filters)-1]).(Name)
	switch name {
	case "DCTDecode", "DCT", "JPXDecode", "CCITTFaxDecode", "CCF", "JBIG2Decode":
		return name, true
	}
	return "", false
}

func applyFilter(d *document, name Name, data []byte, parms Dict) ([]byte, error) {
	switch name {
	case "FlateDecode", "Fl":
		out, err := inflate(data)
		if err != nil {
			return nil, err
		}
		return applyPredictor(d, out, parms)
	case "LZWDecode", "LZW":
		early := int64(1)
		if parms != nil {
			if v, ok := parms.int(d, "EarlyChange"); ok {
				early = v
			}
		}
		out, err := lzwDecode(data, early == 1)
		if err != nil {
			return nil, err
		}
		return applyPredictor(d, out, parms)
	case "ASCIIHexDecode", "AHx":
		return asciiHexDecode(data)
	case "ASCII85Decode", "A85":
		return ascii85Decode(data)
	case "RunLengthDecode", "RL":
		return runLengthDecode(data)
	case "DCTDecode", "DCT", "JPXDecode", "CCITTFaxDecode", "CCF", "JBIG2Decode":
		return data, nil // image codec: pass through
	case "Crypt":
		return nil, fmt.Errorf("encrypted streams are not supported")
	}
	return nil, fmt.Errorf("unknown filter")
}

// inflate decompresses zlib data, falling back to raw deflate for producers
// that omit the zlib header.
func inflate(data []byte) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err == nil {
		out, err := io.ReadAll(zr)
		zr.Close()
		if err == nil || len(out) > 0 {
			// Tolerate truncated tails: damaged files are common and the
			// recovered prefix is still useful.
			return out, nil
		}
	}
	fr := flate.NewReader(bytes.NewReader(data))
	defer fr.Close()
	out, err2 := io.ReadAll(fr)
	if err2 == nil || len(out) > 0 {
		return out, nil
	}
	return nil, fmt.Errorf("inflate failed: %v", err)
}

// applyPredictor undoes PNG (10-15) and TIFF (2) predictors.
func applyPredictor(d *document, data []byte, parms Dict) ([]byte, error) {
	if parms == nil {
		return data, nil
	}
	pred, _ := parms.int(d, "Predictor")
	if pred <= 1 {
		return data, nil
	}
	colors := int64(1)
	if v, ok := parms.int(d, "Colors"); ok {
		colors = v
	}
	bpc := int64(8)
	if v, ok := parms.int(d, "BitsPerComponent"); ok {
		bpc = v
	}
	columns := int64(1)
	if v, ok := parms.int(d, "Columns"); ok {
		columns = v
	}
	bpp := int((colors*bpc + 7) / 8)            // bytes per pixel (rounded up)
	rowLen := int((colors*bpc*columns + 7) / 8) // bytes per row
	if bpp <= 0 || rowLen <= 0 {
		return nil, fmt.Errorf("bad predictor parameters")
	}

	if pred == 2 {
		// TIFF predictor: horizontal differencing (8-bit components only).
		if bpc != 8 {
			return nil, fmt.Errorf("TIFF predictor with %d bits/component not supported", bpc)
		}
		out := make([]byte, len(data))
		copy(out, data)
		for r := 0; r+rowLen <= len(out); r += rowLen {
			row := out[r : r+rowLen]
			for i := bpp; i < len(row); i++ {
				row[i] += row[i-bpp]
			}
		}
		return out, nil
	}

	// PNG predictors: each row is prefixed with a filter-type byte.
	stride := rowLen + 1
	rows := len(data) / stride
	out := make([]byte, 0, rows*rowLen)
	prev := make([]byte, rowLen)
	for r := 0; r < rows; r++ {
		chunk := data[r*stride : (r+1)*stride]
		ft := chunk[0]
		row := make([]byte, rowLen)
		copy(row, chunk[1:])
		switch ft {
		case 0: // None
		case 1: // Sub
			for i := bpp; i < rowLen; i++ {
				row[i] += row[i-bpp]
			}
		case 2: // Up
			for i := 0; i < rowLen; i++ {
				row[i] += prev[i]
			}
		case 3: // Average
			for i := 0; i < rowLen; i++ {
				left := 0
				if i >= bpp {
					left = int(row[i-bpp])
				}
				row[i] += byte((left + int(prev[i])) / 2)
			}
		case 4: // Paeth
			for i := 0; i < rowLen; i++ {
				var left, upLeft byte
				if i >= bpp {
					left = row[i-bpp]
					upLeft = prev[i-bpp]
				}
				row[i] += paeth(left, prev[i], upLeft)
			}
		default:
			return nil, fmt.Errorf("unknown PNG filter type %d", ft)
		}
		out = append(out, row...)
		prev = row
	}
	return out, nil
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func asciiHexDecode(data []byte) ([]byte, error) {
	var out []byte
	var hi byte
	haveHi := false
	for _, b := range data {
		if b == '>' {
			break
		}
		if isWhitespace(b) {
			continue
		}
		v, ok := hexVal(b)
		if !ok {
			return nil, fmt.Errorf("bad hex digit 0x%02x", b)
		}
		if haveHi {
			out = append(out, hi<<4|v)
			haveHi = false
		} else {
			hi, haveHi = v, true
		}
	}
	if haveHi {
		out = append(out, hi<<4)
	}
	return out, nil
}

func ascii85Decode(data []byte) ([]byte, error) {
	var out []byte
	var group [5]byte
	n := 0
	i := 0
	// Optional <~ prefix.
	if bytes.HasPrefix(data, []byte("<~")) {
		i = 2
	}
	for ; i < len(data); i++ {
		b := data[i]
		if isWhitespace(b) {
			continue
		}
		if b == '~' {
			break
		}
		if b == 'z' && n == 0 {
			out = append(out, 0, 0, 0, 0)
			continue
		}
		if b < '!' || b > 'u' {
			return nil, fmt.Errorf("bad ascii85 byte 0x%02x", b)
		}
		group[n] = b - '!'
		n++
		if n == 5 {
			v := uint32(0)
			for _, g := range group {
				v = v*85 + uint32(g)
			}
			out = append(out, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
			n = 0
		}
	}
	if n > 0 {
		if n == 1 {
			return nil, fmt.Errorf("truncated ascii85 group")
		}
		for k := n; k < 5; k++ {
			group[k] = 84
		}
		v := uint32(0)
		for _, g := range group {
			v = v*85 + uint32(g)
		}
		full := []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
		out = append(out, full[:n-1]...)
	}
	return out, nil
}

func runLengthDecode(data []byte) ([]byte, error) {
	var out []byte
	i := 0
	for i < len(data) {
		l := int(data[i])
		i++
		switch {
		case l == 128:
			return out, nil
		case l < 128:
			end := i + l + 1
			if end > len(data) {
				return nil, fmt.Errorf("truncated literal run")
			}
			out = append(out, data[i:end]...)
			i = end
		default:
			if i >= len(data) {
				return nil, fmt.Errorf("truncated repeat run")
			}
			count := 257 - l
			for k := 0; k < count; k++ {
				out = append(out, data[i])
			}
			i++
		}
	}
	return out, nil
}

// lzwDecode implements the LZW variant used by PDF (MSB-first, code width
// 9-12 bits). earlyChange controls whether the code width grows one code
// early (the PDF default), which Go's compress/lzw does not model.
func lzwDecode(data []byte, earlyChange bool) ([]byte, error) {
	const (
		clearCode = 256
		eodCode   = 257
	)
	dict := make([][]byte, 258, 4096)
	for i := 0; i < 256; i++ {
		dict[i] = []byte{byte(i)}
	}
	width := 9
	var out []byte
	var prev []byte
	bitPos := 0
	readCode := func() (int, bool) {
		if (bitPos+width+7)/8 > len(data) {
			return 0, false
		}
		v := 0
		for k := 0; k < width; k++ {
			byteIdx := (bitPos + k) / 8
			if byteIdx >= len(data) {
				return 0, false
			}
			bit := (data[byteIdx] >> (7 - (bitPos+k)%8)) & 1
			v = v<<1 | int(bit)
		}
		bitPos += width
		return v, true
	}
	adjust := func() {
		// The encoder widens codes when the NEXT code to assign no longer
		// fits the current width; with EarlyChange that happens one code
		// early, i.e. as soon as len(dict)+1 reaches the boundary.
		limit := len(dict)
		if earlyChange {
			limit++
		}
		switch {
		case limit >= 2048:
			width = 12
		case limit >= 1024:
			width = 11
		case limit >= 512:
			width = 10
		default:
			width = 9
		}
	}
	for {
		code, ok := readCode()
		if !ok {
			return out, nil // tolerate missing EOD
		}
		switch {
		case code == clearCode:
			dict = dict[:258]
			width = 9
			prev = nil
			continue
		case code == eodCode:
			return out, nil
		}
		var entry []byte
		switch {
		case code < len(dict) && dict[code] != nil:
			entry = dict[code]
		case code == len(dict) && prev != nil:
			entry = append(append([]byte{}, prev...), prev[0])
		default:
			return nil, fmt.Errorf("bad LZW code %d", code)
		}
		out = append(out, entry...)
		if prev != nil && len(dict) < 4096 {
			dict = append(dict, append(append([]byte{}, prev...), entry[0]))
		}
		prev = entry
		adjust()
	}
}
