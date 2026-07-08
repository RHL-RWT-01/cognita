package pdf

import "encoding/binary"

// sfntGIDToUnicode extracts a glyph-ID → Unicode mapping from an embedded
// TrueType/OpenType font program by inverting its 'cmap' table. Type0
// fonts with Identity-H encoding show text by glyph ID; when the PDF omits
// /ToUnicode, the font's own character map is the only bridge back to text.
//
// Only formats 4 and 12 are parsed (they cover practically every embedded
// font). The parser is defensive: any structural inconsistency returns what
// has been decoded so far - a hostile font must not break extraction.
func sfntGIDToUnicode(data []byte) map[int]rune {
	cmap := sfntTable(data, "cmap")
	if cmap == nil {
		return nil
	}
	sub := bestCmapSubtable(cmap)
	if sub == nil {
		return nil
	}
	uniToGID := map[rune]int{}
	switch binary.BigEndian.Uint16(sub) {
	case 4:
		parseCmapFormat4(sub, uniToGID)
	case 12:
		parseCmapFormat12(sub, uniToGID)
	}
	if len(uniToGID) == 0 {
		return nil
	}
	// Invert, preferring the smallest non-PUA code point per glyph so
	// symbol-remapped duplicates (U+F0xx) never shadow the real character.
	out := make(map[int]rune, len(uniToGID))
	for r, gid := range uniToGID {
		prev, ok := out[gid]
		if !ok || betterRune(r, prev) {
			out[gid] = r
		}
	}
	return out
}

func betterRune(candidate, current rune) bool {
	candPUA := candidate >= 0xE000 && candidate <= 0xF8FF
	curPUA := current >= 0xE000 && current <= 0xF8FF
	if candPUA != curPUA {
		return curPUA
	}
	return candidate < current
}

// sfntTable locates a top-level sfnt table by tag.
func sfntTable(data []byte, tag string) []byte {
	if len(data) < 12 {
		return nil
	}
	version := binary.BigEndian.Uint32(data)
	// 0x00010000 (TrueType), 'true', 'OTTO' (OpenType/CFF) all share the
	// same table directory layout.
	if version != 0x00010000 && version != 0x74727565 && version != 0x4F54544F {
		return nil
	}
	numTables := int(binary.BigEndian.Uint16(data[4:]))
	if numTables > 512 {
		return nil
	}
	for i := 0; i < numTables; i++ {
		rec := 12 + 16*i
		if rec+16 > len(data) {
			return nil
		}
		if string(data[rec:rec+4]) != tag {
			continue
		}
		off := int(binary.BigEndian.Uint32(data[rec+8:]))
		length := int(binary.BigEndian.Uint32(data[rec+12:]))
		if off < 0 || length < 0 || off+length > len(data) {
			return nil
		}
		return data[off : off+length]
	}
	return nil
}

// bestCmapSubtable picks the most useful Unicode subtable: full-repertoire
// (3,10) first, then BMP (3,1), then Unicode-platform tables, then the
// symbol table (3,0) as a last resort.
func bestCmapSubtable(cmap []byte) []byte {
	if len(cmap) < 4 {
		return nil
	}
	numTables := int(binary.BigEndian.Uint16(cmap[2:]))
	if numTables > 64 {
		return nil
	}
	best, bestScore := -1, -1
	for i := 0; i < numTables; i++ {
		rec := 4 + 8*i
		if rec+8 > len(cmap) {
			break
		}
		plat := binary.BigEndian.Uint16(cmap[rec:])
		enc := binary.BigEndian.Uint16(cmap[rec+2:])
		off := int(binary.BigEndian.Uint32(cmap[rec+4:]))
		if off < 0 || off+2 > len(cmap) {
			continue
		}
		score := -1
		switch {
		case plat == 3 && enc == 10:
			score = 5
		case plat == 0 && enc >= 3:
			score = 4
		case plat == 3 && enc == 1:
			score = 3
		case plat == 0:
			score = 2
		case plat == 3 && enc == 0:
			score = 1
		}
		if score > bestScore {
			best, bestScore = off, score
		}
	}
	if best < 0 {
		return nil
	}
	return cmap[best:]
}

func parseCmapFormat4(sub []byte, out map[rune]int) {
	if len(sub) < 14 {
		return
	}
	segCountX2 := int(binary.BigEndian.Uint16(sub[6:]))
	segCount := segCountX2 / 2
	if segCount == 0 || segCount > 20_000 {
		return
	}
	endBase := 14
	startBase := endBase + segCountX2 + 2 // +2 reservedPad
	deltaBase := startBase + segCountX2
	rangeBase := deltaBase + segCountX2
	if rangeBase+segCountX2 > len(sub) {
		return
	}
	for seg := 0; seg < segCount; seg++ {
		end := int(binary.BigEndian.Uint16(sub[endBase+2*seg:]))
		start := int(binary.BigEndian.Uint16(sub[startBase+2*seg:]))
		delta := int(int16(binary.BigEndian.Uint16(sub[deltaBase+2*seg:])))
		rangeOff := int(binary.BigEndian.Uint16(sub[rangeBase+2*seg:]))
		if start == 0xFFFF || end < start {
			continue
		}
		for c := start; c <= end; c++ {
			var gid int
			if rangeOff == 0 {
				gid = (c + delta) & 0xFFFF
			} else {
				idx := rangeBase + 2*seg + rangeOff + 2*(c-start)
				if idx+2 > len(sub) {
					break
				}
				g := int(binary.BigEndian.Uint16(sub[idx:]))
				if g == 0 {
					continue
				}
				gid = (g + delta) & 0xFFFF
			}
			if gid != 0 {
				out[rune(c)] = gid
			}
		}
	}
}

func parseCmapFormat12(sub []byte, out map[rune]int) {
	if len(sub) < 16 {
		return
	}
	numGroups := int(binary.BigEndian.Uint32(sub[12:]))
	if numGroups > 100_000 {
		return
	}
	for g := 0; g < numGroups; g++ {
		rec := 16 + 12*g
		if rec+12 > len(sub) {
			return
		}
		start := int(binary.BigEndian.Uint32(sub[rec:]))
		end := int(binary.BigEndian.Uint32(sub[rec+4:]))
		startGID := int(binary.BigEndian.Uint32(sub[rec+8:]))
		if end < start || end-start > 65_536 || start > 0x10FFFF {
			continue
		}
		for c := start; c <= end && c <= 0x10FFFF; c++ {
			out[rune(c)] = startGID + (c - start)
		}
	}
}
