package pdf

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"

	"github.com/cognita/cognita/internal/primitive"
)

// extractImage pulls the pixels out of an image XObject.
//
// Fidelity rules, in order:
//
//  1. Images with an /SMask (soft alpha mask) or a stencil /Mask are
//     COMPOSED: base pixels + mask alpha to PNG with transparency. This is
//     essential for correctness, not cosmetics - encoders routinely fill
//     the masked-out regions of the base image with arbitrary junk
//     (repeated tiles compress well), which only stays invisible because
//     the mask hides it. Extracting the base alone exposes the junk.
//  2. Unmasked DCT (JPEG) and JPX streams pass through byte-for-byte: the
//     embedded file is returned verbatim.
//  3. Unmasked raw rasters (Flate/LZW…) are decoded via the colorspace
//     machinery below and re-encoded losslessly as PNG.
//
// Failures degrade: a decodable base with an undecodable mask falls back
// to the unmasked behavior; an undecodable image keeps placement metadata
// with no payload.
func (d *document) extractImage(name string, stm *Stream) primitive.Image {
	img := primitive.Image{Name: name}
	if w, ok := stm.Dict.int(d, "Width"); ok {
		img.PixelWidth = int(w)
	}
	if h, ok := stm.Dict.int(d, "Height"); ok {
		img.PixelHeight = int(h)
	}

	// Masked image to compose with alpha.
	if composed, ok := d.composeMasked(stm); ok {
		var buf bytes.Buffer
		if err := png.Encode(&buf, composed); err == nil {
			img.MIME = "image/png"
			img.Data = buf.Bytes()
			return img
		}
	}

	// Verbatim passthrough codecs: the embedded file is returned as-is.
	if codec, ok := d.finalImageCodec(stm); ok {
		switch codec {
		case "DCTDecode", "DCT", "JPXDecode":
			data, err := d.decodeStream(stm) // applies pre-filters, passes codec through
			if err != nil {
				return img
			}
			if codec == "JPXDecode" {
				img.MIME = "image/jp2"
			} else {
				img.MIME = "image/jpeg"
			}
			img.Data = data
			return img
		}
		// Other codecs (CCITTFaxDecode) are decoded to pixels below.
	}

	// Raw raster to decode and re-encode losslessly.
	decoded, err := d.decodeImagePixels(stm)
	if err != nil {
		return img
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, decoded); err != nil {
		return img
	}
	img.MIME = "image/png"
	img.Data = buf.Bytes()
	return img
}

// --- mask compositing ---------------------------------------------------------

// composeMasked builds an RGBA image from a base image and its /SMask or
// stencil /Mask, when present.
func (d *document) composeMasked(stm *Stream) (image.Image, bool) {
	smask, hasSoft := stm.Dict.stream(d, "SMask")
	var stencil *Stream
	if !hasSoft {
		// /Mask may also be a color-key array; only stream masks apply here.
		if m, ok := stm.Dict.stream(d, "Mask"); ok {
			stencil = m
		}
	}
	if !hasSoft && stencil == nil {
		return nil, false
	}

	base, err := d.decodeImagePixels(stm)
	if err != nil {
		return nil, false
	}
	b := base.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil, false
	}

	var alphaAt func(x, y int) uint8
	if hasSoft {
		alphaAt, err = d.softMaskAlpha(smask, w, h)
	} else {
		alphaAt, err = d.stencilAlpha(stencil, w, h)
	}
	if err != nil {
		return nil, false
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := base.At(b.Min.X+x, b.Min.Y+y).RGBA()
			out.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bl >> 8),
				A: alphaAt(x, y),
			})
		}
	}
	return out, true
}

// softMaskAlpha decodes an /SMask (a grayscale image whose samples are
// alpha) and returns a sampler scaled to the base dimensions.
func (d *document) softMaskAlpha(smask *Stream, baseW, baseH int) (func(x, y int) uint8, error) {
	m, err := d.decodeImagePixels(smask)
	if err != nil {
		return nil, err
	}
	invert := decodeInverted(d, smask)
	mb := m.Bounds()
	mw, mh := mb.Dx(), mb.Dy()
	if mw == 0 || mh == 0 {
		return nil, fmt.Errorf("pdf: empty smask")
	}
	return func(x, y int) uint8 {
		sx := mb.Min.X + x*mw/baseW
		sy := mb.Min.Y + y*mh/baseH
		r, _, _, _ := m.At(sx, sy).RGBA()
		a := uint8(r >> 8)
		if invert {
			a = 255 - a
		}
		return a
	}, nil
}

// stencilAlpha decodes a 1-bit stencil /Mask: samples of 1 mark pixels
// that are masked out (transparent) per ISO 32000-1 §8.9.6.4.
func (d *document) stencilAlpha(mask *Stream, baseW, baseH int) (func(x, y int) uint8, error) {
	data, err := d.decodeStream(mask)
	if err != nil {
		return nil, err
	}
	mw64, _ := mask.Dict.int(d, "Width")
	mh64, _ := mask.Dict.int(d, "Height")
	mw, mh := int(mw64), int(mh64)
	if mw <= 0 || mh <= 0 {
		return nil, fmt.Errorf("pdf: stencil mask without dimensions")
	}
	rowLen := (mw + 7) / 8
	if len(data) < rowLen*mh {
		return nil, fmt.Errorf("pdf: truncated stencil mask")
	}
	invert := decodeInverted(d, mask)
	return func(x, y int) uint8 {
		sx := x * mw / baseW
		sy := y * mh / baseH
		bit := data[sy*rowLen+sx/8]>>(7-uint(sx%8))&1 == 1
		if invert {
			bit = !bit
		}
		if bit { // 1 = masked out
			return 0
		}
		return 255
	}, nil
}

// decodeInverted reports whether the stream's /Decode array flips samples
// (e.g. [1 0]).
func decodeInverted(d *document, stm *Stream) bool {
	arr, ok := stm.Dict.array(d, "Decode")
	if !ok || len(arr) < 2 {
		return false
	}
	lo, _ := toFloat(d.resolve(arr[0]))
	hi, _ := toFloat(d.resolve(arr[1]))
	return lo > hi
}

// --- pixel decoding -------------------------------------------------------------

// decodeImagePixels turns an image XObject into pixels. DCT streams go
// through the stdlib JPEG decoder (grayscale, YCbCr and Adobe CMYK);
// everything else is decoded from raw samples using the declared
// colorspace: DeviceGray/RGB/CMYK, Indexed, ICCBased (by component
// count), CalGray/CalRGB, at 1, 2, 4 or 8 bits per component.
func (d *document) decodeImagePixels(stm *Stream) (image.Image, error) {
	if codec, ok := d.finalImageCodec(stm); ok {
		switch codec {
		case "DCTDecode", "DCT":
			data, err := d.decodeStream(stm)
			if err != nil {
				return nil, err
			}
			return jpeg.Decode(bytes.NewReader(data))
		case "CCITTFaxDecode", "CCF":
			return d.decodeCCITT(stm)
		default:
			return nil, fmt.Errorf("pdf: cannot decode %s pixels", codec)
		}
	}

	data, err := d.decodeStream(stm)
	if err != nil {
		return nil, err
	}
	w64, _ := stm.Dict.int(d, "Width")
	h64, _ := stm.Dict.int(d, "Height")
	w, h := int(w64), int(h64)
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("pdf: image without dimensions")
	}
	bpc64, ok := stm.Dict.int(d, "BitsPerComponent")
	bpc := int(bpc64)
	if !ok {
		bpc = 8
	}
	if isMask, _ := stm.Dict.get(d, "ImageMask").(bool); isMask {
		bpc = 1
		return grayFromSamples(data, w, h, 1, decodeInverted(d, stm))
	}

	cs := d.resolve(stm.Dict["ColorSpace"])
	return d.rasterToImage(data, w, h, bpc, cs)
}

func (d *document) rasterToImage(data []byte, w, h, bpc int, cs Object) (image.Image, error) {
	switch v := cs.(type) {
	case Name:
		switch v {
		case "DeviceGray", "CalGray", "G":
			return grayFromSamples(data, w, h, bpc, false)
		case "DeviceRGB", "CalRGB", "RGB":
			return rgbFromSamples(data, w, h, bpc)
		case "DeviceCMYK", "CMYK":
			return cmykFromSamples(data, w, h, bpc)
		}
		return nil, fmt.Errorf("pdf: unsupported colorspace %s", v)
	case Array:
		if len(v) == 0 {
			return nil, fmt.Errorf("pdf: empty colorspace array")
		}
		family, _ := d.resolve(v[0]).(Name)
		switch family {
		case "Indexed", "I":
			return d.indexedToImage(data, w, h, bpc, v)
		case "ICCBased":
			// Use the stream's /N component count as the practical space.
			if len(v) >= 2 {
				if icc, ok := d.resolve(v[1]).(*Stream); ok {
					n, _ := icc.Dict.int(d, "N")
					switch n {
					case 1:
						return grayFromSamples(data, w, h, bpc, false)
					case 4:
						return cmykFromSamples(data, w, h, bpc)
					default:
						return rgbFromSamples(data, w, h, bpc)
					}
				}
			}
			return rgbFromSamples(data, w, h, bpc)
		case "CalRGB":
			return rgbFromSamples(data, w, h, bpc)
		case "CalGray":
			return grayFromSamples(data, w, h, bpc, false)
		case "DeviceN", "Separation":
			// Single-ink separations render as gray, best effort.
			return grayFromSamples(data, w, h, bpc, true)
		}
		return nil, fmt.Errorf("pdf: unsupported colorspace family %s", family)
	case nil:
		// Missing colorspace: guess from data volume.
		if len(data) >= w*h*3 {
			return rgbFromSamples(data, w, h, bpc)
		}
		return grayFromSamples(data, w, h, bpc, false)
	}
	return nil, fmt.Errorf("pdf: colorspace is %s", objType(cs))
}

// indexedToImage resolves [/Indexed base hival lookup] palettes.
func (d *document) indexedToImage(data []byte, w, h, bpc int, cs Array) (image.Image, error) {
	if len(cs) < 4 {
		return nil, fmt.Errorf("pdf: malformed Indexed colorspace")
	}
	base := d.resolve(cs[1])
	hival, _ := toInt(d.resolve(cs[2]))

	var lookup []byte
	switch lv := d.resolve(cs[3]).(type) {
	case String:
		lookup = []byte(lv)
	case *Stream:
		dec, err := d.decodeStream(lv)
		if err != nil {
			return nil, err
		}
		lookup = dec
	default:
		return nil, fmt.Errorf("pdf: Indexed lookup is %s", objType(lv))
	}

	// Components per palette entry.
	comps := 3
	switch bn := base.(type) {
	case Name:
		if bn == "DeviceGray" || bn == "CalGray" {
			comps = 1
		} else if bn == "DeviceCMYK" {
			comps = 4
		}
	case Array:
		if fam, _ := d.resolve(bn[0]).(Name); fam == "ICCBased" && len(bn) >= 2 {
			if icc, ok := d.resolve(bn[1]).(*Stream); ok {
				if n, ok := icc.Dict.int(d, "N"); ok {
					comps = int(n)
				}
			}
		}
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	rowBits := w * bpc
	rowLen := (rowBits + 7) / 8
	for y := 0; y < h; y++ {
		row := sliceRow(data, y, rowLen)
		if row == nil {
			break
		}
		for x := 0; x < w; x++ {
			idx := sampleAt(row, x, bpc)
			if idx > int(hival) {
				idx = int(hival)
			}
			off := idx * comps
			if off+comps > len(lookup) {
				continue
			}
			var r, g, b uint8
			switch comps {
			case 1:
				r, g, b = lookup[off], lookup[off], lookup[off]
			case 4:
				r, g, b = cmykToRGB(lookup[off], lookup[off+1], lookup[off+2], lookup[off+3])
			default:
				r, g, b = lookup[off], lookup[off+1], lookup[off+2]
			}
			out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return out, nil
}

func grayFromSamples(data []byte, w, h, bpc int, invert bool) (image.Image, error) {
	out := image.NewGray(image.Rect(0, 0, w, h))
	rowLen := (w*bpc + 7) / 8
	maxVal := (1 << uint(bpc)) - 1
	for y := 0; y < h; y++ {
		row := sliceRow(data, y, rowLen)
		if row == nil {
			return nil, fmt.Errorf("pdf: truncated gray raster at row %d", y)
		}
		for x := 0; x < w; x++ {
			v := sampleAt(row, x, bpc) * 255 / maxVal
			if invert {
				v = 255 - v
			}
			out.Pix[y*out.Stride+x] = uint8(v)
		}
	}
	return out, nil
}

func rgbFromSamples(data []byte, w, h, bpc int) (image.Image, error) {
	if bpc != 8 {
		return nil, fmt.Errorf("pdf: RGB with %d bits/component not supported", bpc)
	}
	if len(data) < w*h*3 {
		return nil, fmt.Errorf("pdf: truncated RGB raster")
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 3
			out.SetNRGBA(x, y, color.NRGBA{R: data[i], G: data[i+1], B: data[i+2], A: 255})
		}
	}
	return out, nil
}

func cmykFromSamples(data []byte, w, h, bpc int) (image.Image, error) {
	if bpc != 8 {
		return nil, fmt.Errorf("pdf: CMYK with %d bits/component not supported", bpc)
	}
	if len(data) < w*h*4 {
		return nil, fmt.Errorf("pdf: truncated CMYK raster")
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			r, g, b := cmykToRGB(data[i], data[i+1], data[i+2], data[i+3])
			out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return out, nil
}

func cmykToRGB(c, m, y, k byte) (uint8, uint8, uint8) {
	r := 255 - min(255, int(c)+int(k))
	g := 255 - min(255, int(m)+int(k))
	b := 255 - min(255, int(y)+int(k))
	return uint8(r), uint8(g), uint8(b)
}

// sliceRow returns row y of a padded raster, or nil when truncated.
func sliceRow(data []byte, y, rowLen int) []byte {
	start := y * rowLen
	if start+rowLen > len(data) {
		return nil
	}
	return data[start : start+rowLen]
}

// sampleAt extracts the x-th sample of bpc bits from a packed row.
func sampleAt(row []byte, x, bpc int) int {
	switch bpc {
	case 8:
		return int(row[x])
	case 4:
		b := row[x/2]
		if x%2 == 0 {
			return int(b >> 4)
		}
		return int(b & 0x0F)
	case 2:
		b := row[x/4]
		shift := uint(6 - 2*(x%4))
		return int(b >> shift & 0x03)
	case 1:
		return int(row[x/8] >> (7 - uint(x%8)) & 1)
	}
	return 0
}
