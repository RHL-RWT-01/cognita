package glyph

import (
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
)

// Face is a ready-to-render font: it turns runes into positioned, anti-aliased
// glyphs. It unifies the three outline sources — TrueType glyf, OpenType/CFF
// (OTTO), and bare CFF (PDF Type1C) — behind one drawing API, so the renderer
// can composite real embedded-font glyphs onto a page without caring which
// flavour the document shipped.
type Face struct {
	unitsPerEm int
	cmap       map[rune]uint16
	hmtx       []byte
	numHMetric int
	outl       outliner
}

type outliner interface {
	GlyphContours(gid uint16) ([][]Point, error)
}

// NewFace parses a font program (TrueType, OpenType/CFF, or bare CFF) into a
// renderable Face.
func NewFace(data []byte) (*Face, error) {
	if len(data) < 4 {
		return nil, errors.New("glyph: font too short")
	}
	// Bare CFF starts with major version 1 (0x01) and a small header size,
	// never the sfnt version tags.
	sfntVer := be32(data, 0)
	isSfnt := sfntVer == 0x00010000 || sfntVer == 0x74727565 || sfntVer == 0x4F54544F
	if !isSfnt {
		if data[0] == 1 { // CFF major version 1
			cff, err := ParseCFF(data)
			if err != nil {
				return nil, err
			}
			return &Face{unitsPerEm: 1000, outl: cff}, nil
		}
		return nil, errors.New("glyph: unrecognized font program")
	}

	tables, err := readSfntTables(data)
	if err != nil {
		return nil, err
	}
	f := &Face{unitsPerEm: 1000}
	if head := tables["head"]; len(head) >= 20 {
		if u := int(be16(head, 18)); u > 0 {
			f.unitsPerEm = u
		}
	}
	if hhea := tables["hhea"]; len(hhea) >= 36 {
		f.numHMetric = int(be16(hhea, 34))
	}
	f.hmtx = tables["hmtx"]
	if cm := tables["cmap"]; cm != nil {
		f.cmap = parseCmap(cm)
	}

	if tables["glyf"] != nil && tables["loca"] != nil {
		tt, err := Parse(data)
		if err != nil {
			return nil, err
		}
		f.outl = tt
		if f.cmap == nil {
			f.cmap = tt.cmap
		}
	} else if cffData := tables["CFF "]; cffData != nil {
		cff, err := ParseCFF(cffData)
		if err != nil {
			return nil, err
		}
		f.outl = cff
	} else {
		return nil, ErrNoGlyf
	}
	return f, nil
}

// UnitsPerEm is the font's design grid size.
func (f *Face) UnitsPerEm() int { return f.unitsPerEm }

// GlyphIndex maps a rune to a glyph id (0 when unmapped or no cmap).
func (f *Face) GlyphIndex(r rune) uint16 {
	if f.cmap == nil {
		return 0
	}
	return f.cmap[r]
}

// Advance returns the glyph's advance width in font units.
func (f *Face) Advance(gid uint16) int {
	if f.numHMetric == 0 || len(f.hmtx) == 0 {
		return f.unitsPerEm / 2
	}
	i := int(gid)
	if i >= f.numHMetric {
		i = f.numHMetric - 1
	}
	if i*4+2 > len(f.hmtx) {
		return f.unitsPerEm / 2
	}
	return int(be16(f.hmtx, i*4))
}

// GlyphMask rasterizes glyph gid at sizePx (em size in pixels) into a tight
// alpha mask. originX/originY is where the glyph's pen origin (baseline, left
// side) sits relative to the mask's top-left corner, in pixels. A nil mask
// means a blank glyph (e.g. space).
func (f *Face) GlyphMask(gid uint16, sizePx float64) (mask *image.Alpha, originX, originY int, err error) {
	contours, err := f.outl.GlyphContours(gid)
	if err != nil {
		return nil, 0, 0, err
	}
	if len(contours) == 0 {
		return nil, 0, 0, nil
	}
	scale := sizePx / float64(f.unitsPerEm)
	// Transform to pixel space (y-down) with the pen origin at (0,0).
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	tc := make([][]Point, len(contours))
	for i, c := range contours {
		nc := make([]Point, len(c))
		for j, p := range c {
			px := p.X * scale
			py := -p.Y * scale
			nc[j] = Point{px, py}
			minX, maxX = math.Min(minX, px), math.Max(maxX, px)
			minY, maxY = math.Min(minY, py), math.Max(maxY, py)
		}
		tc[i] = nc
	}
	// Pad by one pixel so anti-aliased edges are not clipped.
	ox := int(math.Floor(minX)) - 1
	oy := int(math.Floor(minY)) - 1
	w := int(math.Ceil(maxX)) - ox + 1
	h := int(math.Ceil(maxY)) - oy + 1
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 {
		return nil, 0, 0, nil
	}
	for i := range tc {
		for j := range tc[i] {
			tc[i][j].X -= float64(ox)
			tc[i][j].Y -= float64(oy)
		}
	}
	mask = Rasterize(tc, w, h)
	return mask, -ox, -oy, nil
}

// DrawText renders text onto dst with its baseline left origin at (penX, penY)
// in pixels, at em size sizePx and the given color. It returns the pen X after
// the last glyph. Shaping is monotonic: rune → cmap gid → advance, no kerning
// or ligatures (documents position runs explicitly; this fills a single run).
func (f *Face) DrawText(dst draw.Image, text string, penX, penY, sizePx float64, col color.Color) float64 {
	scale := sizePx / float64(f.unitsPerEm)
	for _, r := range text {
		gid := f.GlyphIndex(r)
		if r != ' ' && gid != 0 {
			if mask, ox, oy, err := f.GlyphMask(gid, sizePx); err == nil && mask != nil {
				// Mask top-left in dst space: pen origin minus the origin offset.
				dx := int(math.Round(penX)) - ox
				dy := int(math.Round(penY)) - oy
				compositeMask(dst, mask, dx, dy, col)
			}
		}
		adv := f.Advance(gid)
		if adv == 0 {
			adv = f.unitsPerEm / 2
		}
		penX += float64(adv) * scale
	}
	return penX
}

// compositeMask alpha-blends col into dst through an alpha mask placed with its
// top-left at (dstX, dstY).
func compositeMask(dst draw.Image, mask *image.Alpha, dstX, dstY int, col color.Color) {
	cr, cg, cb, _ := col.RGBA() // 16-bit
	b := dst.Bounds()
	mb := mask.Bounds()
	for my := mb.Min.Y; my < mb.Max.Y; my++ {
		for mx := mb.Min.X; mx < mb.Max.X; mx++ {
			a := mask.AlphaAt(mx, my).A
			if a == 0 {
				continue
			}
			x := dstX + (mx - mb.Min.X)
			y := dstY + (my - mb.Min.Y)
			if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
				continue
			}
			af := float64(a) / 255.0
			or, og, ob, oa := dst.At(x, y).RGBA()
			nr := uint8((float64(cr>>8)*af + float64(or>>8)*(1-af)))
			ng := uint8((float64(cg>>8)*af + float64(og>>8)*(1-af)))
			nb := uint8((float64(cb>>8)*af + float64(ob>>8)*(1-af)))
			na := uint8(math.Max(float64(a), float64(oa>>8)))
			dst.Set(x, y, color.RGBA{nr, ng, nb, na})
		}
	}
}
