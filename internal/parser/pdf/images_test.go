package pdf

import (
	"bytes"
	"compress/zlib"
	"image"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/cognita/cognita/internal/primitive"
)

// testDoc builds an empty document good enough for direct-object streams.
func testDoc() *document {
	return &document{
		xref:    map[int]xrefEntry{},
		trailer: Dict{},
		cache:   map[int]Object{},
		objStms: map[int]map[int]Object{},
	}
}

func deflate(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	zw.Close()
	return buf.Bytes()
}

// rgbStream builds a FlateDecode DeviceRGB image stream from pixel bytes.
func rgbStream(t *testing.T, w, h int, pix []byte) *Stream {
	t.Helper()
	return &Stream{Dict: Dict{
		"Type": Name("XObject"), "Subtype": Name("Image"),
		"Width": int64(w), "Height": int64(h),
		"ColorSpace": Name("DeviceRGB"), "BitsPerComponent": int64(8),
		"Filter": Name("FlateDecode"),
	}, Raw: deflate(t, pix)}
}

// grayStream builds a FlateDecode DeviceGray stream.
func grayStream(t *testing.T, w, h int, pix []byte, extra Dict) *Stream {
	t.Helper()
	dict := Dict{
		"Type": Name("XObject"), "Subtype": Name("Image"),
		"Width": int64(w), "Height": int64(h),
		"ColorSpace": Name("DeviceGray"), "BitsPerComponent": int64(8),
		"Filter": Name("FlateDecode"),
	}
	for k, v := range extra {
		dict[k] = v
	}
	return &Stream{Dict: dict, Raw: deflate(t, pix)}
}

func decodePNG(t *testing.T, img primitive.Image) image.Image {
	t.Helper()
	if img.MIME != "image/png" {
		t.Fatalf("mime = %s, want image/png", img.MIME)
	}
	m, err := png.Decode(bytes.NewReader(img.Data))
	if err != nil {
		t.Fatalf("output not decodable: %v", err)
	}
	return m
}

func asPrim(t *testing.T, d *document, stm *Stream) primitive.Image {
	t.Helper()
	return d.extractImage("test", stm)
}

// TestSMaskHidesJunk is the regression for the tiled-junk bug: base pixels
// contain garbage in the masked-out region, and the composed output must
// make that region transparent while keeping visible content opaque.
func TestSMaskHidesJunk(t *testing.T) {
	d := testDoc()
	const w, h = 4, 2
	// Left half red ("real content"), right half green ("hidden junk").
	pix := make([]byte, 0, w*h*3)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				pix = append(pix, 255, 0, 0)
			} else {
				pix = append(pix, 0, 255, 0)
			}
		}
	}
	base := rgbStream(t, w, h, pix)
	// SMask: opaque over the left half, transparent over the junk.
	maskPix := []byte{255, 255, 0, 0, 255, 255, 0, 0}
	base.Dict["SMask"] = grayStream(t, w, h, maskPix, nil)

	out := decodePNG(t, asPrim(t, d, base))
	rr, _, _, ra := out.At(0, 0).RGBA()
	if ra != 0xFFFF || rr>>8 != 255 {
		t.Errorf("visible pixel: r=%d a=%d, want opaque red", rr>>8, ra>>8)
	}
	_, _, _, ja := out.At(3, 0).RGBA()
	if ja != 0 {
		t.Errorf("junk pixel alpha = %d, want 0 (transparent)", ja>>8)
	}
}

// TestSMaskOverJPEGBase composes an alpha mask over a DCT-encoded base:
// the extractor must decode the JPEG rather than passing it through.
func TestSMaskOverJPEGBase(t *testing.T) {
	d := testDoc()
	const w, h = 8, 8
	src := image.NewGray(image.Rect(0, 0, w, h))
	for i := range src.Pix {
		src.Pix[i] = 200
	}
	var jbuf bytes.Buffer
	if err := jpeg.Encode(&jbuf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	base := &Stream{Dict: Dict{
		"Subtype": Name("Image"), "Width": int64(w), "Height": int64(h),
		"ColorSpace": Name("DeviceGray"), "BitsPerComponent": int64(8),
		"Filter": Name("DCTDecode"),
	}, Raw: jbuf.Bytes()}
	// Fully transparent mask on the top row, opaque below.
	maskPix := make([]byte, w*h)
	for i := w; i < len(maskPix); i++ {
		maskPix[i] = 255
	}
	base.Dict["SMask"] = grayStream(t, w, h, maskPix, nil)

	out := decodePNG(t, asPrim(t, d, base))
	if _, _, _, a := out.At(0, 0).RGBA(); a != 0 {
		t.Errorf("top row alpha = %d, want 0", a>>8)
	}
	if _, _, _, a := out.At(0, 4).RGBA(); a != 0xFFFF {
		t.Errorf("body alpha = %d, want 255", a>>8)
	}
}

// TestSMaskDecodeInversion honors /Decode [1 0] on the mask.
func TestSMaskDecodeInversion(t *testing.T) {
	d := testDoc()
	base := rgbStream(t, 2, 1, []byte{10, 20, 30, 40, 50, 60})
	// Raw samples 255,0 — inverted by Decode to alphas 0,255.
	base.Dict["SMask"] = grayStream(t, 2, 1, []byte{255, 0},
		Dict{"Decode": Array{int64(1), int64(0)}})

	out := decodePNG(t, asPrim(t, d, base))
	if _, _, _, a := out.At(0, 0).RGBA(); a != 0 {
		t.Errorf("inverted mask: pixel 0 alpha = %d, want 0", a>>8)
	}
	if _, _, _, a := out.At(1, 0).RGBA(); a != 0xFFFF {
		t.Errorf("inverted mask: pixel 1 alpha = %d, want 255", a>>8)
	}
}

// TestStencilMask applies a 1-bit /Mask: bit 1 = masked out.
func TestStencilMask(t *testing.T) {
	d := testDoc()
	base := rgbStream(t, 8, 1, bytes.Repeat([]byte{100, 100, 100}, 8))
	// One row, bits 10101010 → even columns transparent.
	mask := &Stream{Dict: Dict{
		"Subtype": Name("Image"), "ImageMask": true,
		"Width": int64(8), "Height": int64(1),
		"BitsPerComponent": int64(1), "Filter": Name("FlateDecode"),
	}, Raw: deflate(t, []byte{0b10101010})}
	base.Dict["Mask"] = mask

	out := decodePNG(t, asPrim(t, d, base))
	if _, _, _, a := out.At(0, 0).RGBA(); a != 0 {
		t.Errorf("masked column alpha = %d, want 0", a>>8)
	}
	if _, _, _, a := out.At(1, 0).RGBA(); a != 0xFFFF {
		t.Errorf("painted column alpha = %d, want 255", a>>8)
	}
}

// TestUnmaskedJPEGPassthrough keeps the verbatim guarantee for images
// without masks.
func TestUnmaskedJPEGPassthrough(t *testing.T) {
	d := testDoc()
	src := image.NewGray(image.Rect(0, 0, 4, 4))
	var jbuf bytes.Buffer
	jpeg.Encode(&jbuf, src, nil)
	stm := &Stream{Dict: Dict{
		"Subtype": Name("Image"), "Width": int64(4), "Height": int64(4),
		"Filter": Name("DCTDecode"),
	}, Raw: jbuf.Bytes()}

	got := d.extractImage("x", stm)
	if got.MIME != "image/jpeg" || !bytes.Equal(got.Data, jbuf.Bytes()) {
		t.Errorf("unmasked JPEG must pass through verbatim (mime=%s, equal=%v)",
			got.MIME, bytes.Equal(got.Data, jbuf.Bytes()))
	}
}

// TestIndexedColorspace decodes palette images ([/Indexed /DeviceRGB ...]).
func TestIndexedColorspace(t *testing.T) {
	d := testDoc()
	// Palette: 0 → red, 1 → blue. 4-bit samples: pixels 0,1,1,0.
	stm := &Stream{Dict: Dict{
		"Subtype": Name("Image"), "Width": int64(4), "Height": int64(1),
		"BitsPerComponent": int64(4), "Filter": Name("FlateDecode"),
		"ColorSpace": Array{Name("Indexed"), Name("DeviceRGB"), int64(1),
			String([]byte{255, 0, 0, 0, 0, 255})},
	}, Raw: deflate(t, []byte{0x01, 0x10})}

	out := decodePNG(t, asPrim(t, d, stm))
	r, _, b, _ := out.At(0, 0).RGBA()
	if r>>8 != 255 || b>>8 != 0 {
		t.Errorf("pixel 0 = %d,%d, want red", r>>8, b>>8)
	}
	r, _, b, _ = out.At(1, 0).RGBA()
	if r>>8 != 0 || b>>8 != 255 {
		t.Errorf("pixel 1 = %d,%d, want blue", r>>8, b>>8)
	}
}

// TestOneBitGray decodes bilevel rasters (common in faxes and line art).
func TestOneBitGray(t *testing.T) {
	d := testDoc()
	stm := grayStream(t, 8, 1, nil, Dict{"BitsPerComponent": int64(1)})
	stm.Raw = deflate(t, []byte{0b11110000})

	out := decodePNG(t, asPrim(t, d, stm))
	if r, _, _, _ := out.At(0, 0).RGBA(); r>>8 != 255 {
		t.Errorf("bit 1 should be white, got %d", r>>8)
	}
	if r, _, _, _ := out.At(7, 0).RGBA(); r>>8 != 0 {
		t.Errorf("bit 0 should be black, got %d", r>>8)
	}
}

// TestCMYK decodes 8-bit CMYK rasters.
func TestCMYK(t *testing.T) {
	d := testDoc()
	stm := &Stream{Dict: Dict{
		"Subtype": Name("Image"), "Width": int64(2), "Height": int64(1),
		"BitsPerComponent": int64(8), "Filter": Name("FlateDecode"),
		"ColorSpace": Name("DeviceCMYK"),
	}, Raw: deflate(t, []byte{
		0, 0, 0, 0, // white
		255, 0, 0, 0, // cyan → no red
	})}

	out := decodePNG(t, asPrim(t, d, stm))
	if r, g, b, _ := out.At(0, 0).RGBA(); r>>8 != 255 || g>>8 != 255 || b>>8 != 255 {
		t.Errorf("CMYK 0,0,0,0 should be white, got %d,%d,%d", r>>8, g>>8, b>>8)
	}
	if r, _, _, _ := out.At(1, 0).RGBA(); r>>8 != 0 {
		t.Errorf("full cyan should have no red, got %d", r>>8)
	}
}

// TestMaskedImageInRenderPreview: transparent regions of a composed image
// must not paint over the page preview canvas.
func TestMaskedImageInRenderPreview(t *testing.T) {
	d := testDoc()
	base := rgbStream(t, 2, 1, []byte{0, 0, 255, 0, 255, 0})
	base.Dict["SMask"] = grayStream(t, 2, 1, []byte{255, 0}, nil)
	got := d.extractImage("cutout", base)
	if got.MIME != "image/png" {
		t.Fatalf("mime %s", got.MIME)
	}
	// Decoded PNG carries alpha; DrawScaled blending is covered in
	// internal/imaging tests. Here we just assert alpha survives encode.
	m, err := png.Decode(bytes.NewReader(got.Data))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := m.At(1, 0).RGBA(); a != 0 {
		t.Errorf("alpha lost in PNG round trip: %d", a>>8)
	}
}

// TestSMaskDifferentSize verifies masks are scaled to base dimensions.
func TestSMaskDifferentSize(t *testing.T) {
	d := testDoc()
	base := rgbStream(t, 4, 4, bytes.Repeat([]byte{9, 9, 9}, 16))
	// 2×2 mask: left column opaque, right transparent.
	base.Dict["SMask"] = grayStream(t, 2, 2, []byte{255, 0, 255, 0}, nil)

	out := decodePNG(t, asPrim(t, d, base))
	if _, _, _, a := out.At(0, 0).RGBA(); a != 0xFFFF {
		t.Errorf("left region alpha = %d, want 255", a>>8)
	}
	if _, _, _, a := out.At(3, 3).RGBA(); a != 0 {
		t.Errorf("right region alpha = %d, want 0", a>>8)
	}
}
