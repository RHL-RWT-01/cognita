package pdf

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/primitive"
)

// --- test PDF builder --------------------------------------------------------

// builder assembles a classic-xref PDF from numbered objects, computing
// byte offsets so tests stay readable.
type builder struct {
	objs []string // object bodies; object number = index+1
	root int
	info int
}

func (b *builder) add(body string) int {
	b.objs = append(b.objs, body)
	return len(b.objs)
}

func (b *builder) addStream(dict, data string) int {
	return b.add(fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data))
}

func (b *builder) bytes() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(b.objs)+1)
	for i, obj := range b.objs {
		offsets[i+1] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(b.objs)+1)
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(b.objs); i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	root := b.root
	if root == 0 {
		root = 1
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root %d 0 R", len(b.objs)+1, root)
	if b.info != 0 {
		fmt.Fprintf(&buf, " /Info %d 0 R", b.info)
	}
	fmt.Fprintf(&buf, " >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// singlePage builds a one-page PDF with Helvetica as /F1 and the given
// content stream.
func singlePage(content string) []byte {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	b.addStream("", content)
	b.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	return b.bytes()
}

func parsePrimitives(t *testing.T, data []byte) *primitive.Document {
	t.Helper()
	res, err := New().Parse(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	return res.Primitives
}

func pageText(p *primitive.Page) string {
	var parts []string
	for _, f := range p.Fragments {
		parts = append(parts, f.Text)
	}
	return strings.Join(parts, "|")
}

// --- lexer ---------------------------------------------------------------

func TestLexerObjects(t *testing.T) {
	cases := []struct {
		src  string
		want Object
	}{
		{"/Name#20With#23Hash", Name("Name With#Hash")},
		{"(simple)", String("simple")},
		{`(esc \( \) \\ \n oct \101)`, String("esc ( ) \\ \n oct A")},
		{"(nested (parens) work)", String("nested (parens) work")},
		{"<48656C6C 6F>", String("Hello")},
		{"<48656C6C6", String(nil)}, // unterminated → error case below
		{"123", int64(123)},
		{"-4.5", -4.5},
		{".5", 0.5},
		{"true", true},
		{"null", nil},
	}
	for _, tc := range cases {
		l := newLexer([]byte(tc.src))
		obj, err := l.parseObject()
		if tc.src == "<48656C6C6" {
			if err == nil {
				t.Errorf("%q: want error for unterminated hex string", tc.src)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.src, err)
			continue
		}
		switch want := tc.want.(type) {
		case String:
			if got, ok := obj.(String); !ok || !bytes.Equal(got, want) {
				t.Errorf("%q: got %v (%s), want %q", tc.src, obj, objType(obj), want)
			}
		default:
			if obj != tc.want {
				t.Errorf("%q: got %v, want %v", tc.src, obj, tc.want)
			}
		}
	}
}

func TestLexerDictArrayRef(t *testing.T) {
	l := newLexer([]byte("<< /A [1 2 0 R 3.5] /B << /C (x) >> >>"))
	obj, err := l.parseObject()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := obj.(Dict)
	if !ok {
		t.Fatalf("got %s", objType(obj))
	}
	arr := d["A"].(Array)
	if len(arr) != 3 {
		t.Fatalf("array len %d, want 3 (ref must consume 3 tokens)", len(arr))
	}
	if ref, ok := arr[1].(Ref); !ok || ref.Num != 2 {
		t.Errorf("arr[1] = %v, want Ref{2,0}", arr[1])
	}
	inner := d["B"].(Dict)
	if string(inner["C"].(String)) != "x" {
		t.Errorf("nested dict wrong: %v", inner)
	}
}

// --- filters --------------------------------------------------------------

func TestASCIIFilters(t *testing.T) {
	out, err := asciiHexDecode([]byte("48 65 6C6C6F>"))
	if err != nil || string(out) != "Hello" {
		t.Errorf("asciihex: %q, %v", out, err)
	}
	out, err = asciiHexDecode([]byte("484>")) // odd digit pads with 0
	if err != nil || string(out) != "H@" {
		t.Errorf("asciihex odd: %q, %v", out, err)
	}
	out, err = ascii85Decode([]byte("87cURDZ~>")) // "Hello" in ascii85
	if err != nil || string(out) != "Hello" {
		t.Errorf("ascii85: %q, %v", out, err)
	}
	out, err = runLengthDecode([]byte{2, 'a', 'b', 'c', 254, 'x', 128})
	if err != nil || string(out) != "abcxxx" {
		t.Errorf("runlength: %q, %v", out, err)
	}
}

func TestFlateWithPNGPredictor(t *testing.T) {
	// Two rows of 4 bytes, PNG Up predictor (filter type 2 per row).
	raw := []byte{
		0, 1, 2, 3, 4, // row 1: filter None
		2, 1, 1, 1, 1, // row 2: Up → adds row 1
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(raw)
	zw.Close()

	d := &document{}
	out, err := applyFilter(d, "FlateDecode", comp.Bytes(), Dict{
		"Predictor": int64(12), "Colors": int64(1),
		"BitsPerComponent": int64(8), "Columns": int64(4),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{1, 2, 3, 4, 2, 3, 4, 5}
	if !bytes.Equal(out, want) {
		t.Errorf("got %v, want %v", out, want)
	}
}

func TestLZWDecode(t *testing.T) {
	// The canonical PDF spec example: LZW of "-----A---B" with EarlyChange.
	in := []byte{0x80, 0x0B, 0x60, 0x50, 0x22, 0x0C, 0x0C, 0x85, 0x01}
	out, err := lzwDecode(in, true)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "-----A---B" {
		t.Errorf("got %q", out)
	}
}

// --- file structure ---------------------------------------------------------

func TestClassicXrefAndPositions(t *testing.T) {
	pd := parsePrimitives(t, singlePage(
		"BT /F1 12 Tf 72 720 Td (Hello) Tj ET"))
	if len(pd.Pages) != 1 {
		t.Fatalf("pages = %d", len(pd.Pages))
	}
	p := pd.Pages[0]
	if p.Width != 612 || p.Height != 792 {
		t.Errorf("page size %vx%v", p.Width, p.Height)
	}
	if len(p.Fragments) != 1 {
		t.Fatalf("fragments: %v", p.Fragments)
	}
	f := p.Fragments[0]
	if f.Text != "Hello" {
		t.Errorf("text %q", f.Text)
	}
	// Top-left origin: baseline at 792-720 = 72.
	if math.Abs(f.Baseline-72) > 0.01 || math.Abs(f.X-72) > 0.01 {
		t.Errorf("pos: x=%v baseline=%v, want 72,72", f.X, f.Baseline)
	}
	if f.FontSize != 12 || f.FontName != "Helvetica" {
		t.Errorf("font %q size %v", f.FontName, f.FontSize)
	}
}

func TestTextOperators(t *testing.T) {
	content := `BT /F1 10 Tf 100 700 Td (A) Tj 0 -20 Td (B) Tj ET
BT /F1 10 Tf 20 TL 100 600 Td (C) Tj T* (D) Tj ET
BT /F1 10 Tf 1 0 0 1 300 500 Tm [(E) -1000 (F)] TJ ET`
	pd := parsePrimitives(t, singlePage(content))
	frags := pd.Pages[0].Fragments
	if len(frags) != 5 {
		t.Fatalf("got %d fragments: %s", len(frags), pageText(pd.Pages[0]))
	}
	get := func(text string) primitive.Fragment {
		for _, f := range frags {
			if f.Text == text {
				return f
			}
		}
		t.Fatalf("fragment %q missing", text)
		return primitive.Fragment{}
	}
	a, b := get("A"), get("B")
	if math.Abs(b.Baseline-(a.Baseline+20)) > 0.01 {
		t.Errorf("Td offset: A at %v, B at %v", a.Baseline, b.Baseline)
	}
	c, dd := get("C"), get("D")
	if math.Abs(dd.Baseline-(c.Baseline+20)) > 0.01 {
		t.Errorf("T* leading: C at %v, D at %v", c.Baseline, dd.Baseline)
	}
	// TJ with -1000 (a full em) is a word gap: the pen shift becomes a
	// space and F lands 1000/1000*10 = 10pt beyond E's width.
	ef := get("E F")
	wantWidth := ef.FontSize * 0.5 * 2 // two Helvetica default-width glyphs (500/1000)
	if ef.Width < wantWidth+9 {
		t.Errorf("TJ adjustment lost: width %v, want ≥ %v", ef.Width, wantWidth+9)
	}
	if math.Abs(ef.X-300) > 0.01 || math.Abs(ef.Baseline-292) > 0.01 {
		t.Errorf("Tm position: %v,%v", ef.X, ef.Baseline)
	}
}

func TestPageTreeInheritance(t *testing.T) {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	// MediaBox and Resources live on the Pages node, inherited by the leaf.
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 400 600] " +
		"/Resources << /Font << /F1 5 0 R >> >> >>")
	b.add("<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>")
	b.addStream("", "BT /F1 12 Tf 50 550 Td (inherited) Tj ET")
	b.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	pd := parsePrimitives(t, b.bytes())
	p := pd.Pages[0]
	if p.Width != 400 || p.Height != 600 {
		t.Errorf("inherited MediaBox lost: %vx%v", p.Width, p.Height)
	}
	if len(p.Fragments) != 1 || p.Fragments[0].Text != "inherited" {
		t.Errorf("inherited Resources lost: %v", p.Fragments)
	}
}

func TestRotate90(t *testing.T) {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Rotate 90 " +
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	b.addStream("", "BT /F1 12 Tf 100 700 Td (rot) Tj ET")
	b.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	pd := parsePrimitives(t, b.bytes())
	p := pd.Pages[0]
	if p.Width != 792 || p.Height != 612 {
		t.Fatalf("rotated page size %vx%v, want 792x612", p.Width, p.Height)
	}
	f := p.Fragments[0]
	// User (100,700) → device (y, x) = (700, 100).
	if math.Abs(f.Baseline-100) > 0.01 {
		t.Errorf("rotated baseline %v, want 100", f.Baseline)
	}
	if f.X > 700.01 || f.X < 690 {
		// X is the fragment's left edge; the baseline point maps to 700.
		t.Errorf("rotated x %v, want ≈700", f.X)
	}
}

func TestXrefStreamAndObjStm(t *testing.T) {
	// Objects 1 (catalog), 2 (pages), 5 (font) live inside object stream 6;
	// objects 3 (page), 4 (contents) are regular; 7 is the xref stream.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}

	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}

	// Object stream payload.
	inner := []struct {
		num  int
		body string
	}{
		{1, "<< /Type /Catalog /Pages 2 0 R >>"},
		{2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>"},
		{5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"},
	}
	var header, payload strings.Builder
	for _, o := range inner {
		fmt.Fprintf(&header, "%d %d ", o.num, payload.Len())
		payload.WriteString(o.body)
		payload.WriteString(" ")
	}
	stmContent := header.String() + payload.String()
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(stmContent))
	zw.Close()

	content := "BT /F1 12 Tf 72 720 Td (compressed) Tj ET"
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "+
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	writeObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	offsets[6] = buf.Len()
	fmt.Fprintf(&buf, "6 0 obj\n<< /Type /ObjStm /N %d /First %d /Length %d /Filter /FlateDecode >>\nstream\n",
		len(inner), len(header.String()), comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	// Xref stream (object 7): W [1 4 2], entries 0-7.
	xrefOffset := buf.Len()
	row := func(typ byte, f2 int, f3 int) []byte {
		return []byte{typ,
			byte(f2 >> 24), byte(f2 >> 16), byte(f2 >> 8), byte(f2),
			byte(f3 >> 8), byte(f3)}
	}
	var xdata bytes.Buffer
	xdata.Write(row(0, 0, 0xFFFF))     // 0: free
	xdata.Write(row(2, 6, 0))          // 1: in objstm 6 idx 0
	xdata.Write(row(2, 6, 1))          // 2: in objstm 6 idx 1
	xdata.Write(row(1, offsets[3], 0)) // 3
	xdata.Write(row(1, offsets[4], 0)) // 4
	xdata.Write(row(2, 6, 2))          // 5: in objstm 6 idx 2
	xdata.Write(row(1, offsets[6], 0)) // 6
	xdata.Write(row(1, xrefOffset, 0)) // 7: the xref stream itself
	var xcomp bytes.Buffer
	zw = zlib.NewWriter(&xcomp)
	zw.Write(xdata.Bytes())
	zw.Close()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Type /XRef /Size 8 /W [1 4 2] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n", xcomp.Len())
	buf.Write(xcomp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", xrefOffset)

	pd := parsePrimitives(t, buf.Bytes())
	if got := pageText(pd.Pages[0]); got != "compressed" {
		t.Errorf("text = %q", got)
	}
}

// --- fonts & encodings -------------------------------------------------------

func TestWinAnsiAndDifferences(t *testing.T) {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	// \x93 = “ in WinAnsi; code 65 remapped to /bullet by Differences.
	b.addStream("", "BT /F1 12 Tf 72 720 Td (\x93A\x94) Tj ET")
	b.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica " +
		"/Encoding << /BaseEncoding /WinAnsiEncoding /Differences [65 /bullet] >> >>")

	pd := parsePrimitives(t, b.bytes())
	if got := pageText(pd.Pages[0]); got != "“•”" {
		t.Errorf("text = %q, want “•”", got)
	}
}

func TestToUnicodeBfrange(t *testing.T) {
	cmap := `/CIDInit /ProcSet findresource begin
12 dict begin begincmap
1 begincodespacerange <00> <FF> endcodespacerange
1 beginbfrange <41> <43> <0061> endbfrange
1 beginbfchar <44> <00640065> endbfchar
endcmap end end`
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	b.addStream("", "BT /F1 12 Tf 72 720 Td (ABCD) Tj ET")
	b.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>")
	b.addStream("", cmap)

	pd := parsePrimitives(t, b.bytes())
	// A,B,C map through the bfrange to a,b,c; D maps to "de".
	if got := pageText(pd.Pages[0]); got != "abcde" {
		t.Errorf("text = %q, want abcde", got)
	}
}

func TestType0IdentityH(t *testing.T) {
	cmap := `1 beginbfrange <0001> <0002> <0048> endbfrange`
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +
		"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	b.addStream("", "BT /F1 12 Tf 72 720 Td <00010002> Tj ET")
	b.add("<< /Type /Font /Subtype /Type0 /BaseFont /Test-Bold /Encoding /Identity-H " +
		"/DescendantFonts [6 0 R] /ToUnicode 7 0 R >>")
	b.add("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /Test-Bold /DW 1000 " +
		"/W [1 [600 700]] >>")
	b.addStream("", cmap)

	pd := parsePrimitives(t, b.bytes())
	frags := pd.Pages[0].Fragments
	if len(frags) != 1 || frags[0].Text != "HI" {
		t.Fatalf("fragments: %+v", frags)
	}
	if !frags[0].Bold {
		t.Error("bold not inferred from BaseFont name")
	}
	// Widths: (600+700)/1000 × 12 = 15.6.
	if math.Abs(frags[0].Width-15.6) > 0.01 {
		t.Errorf("width = %v, want 15.6", frags[0].Width)
	}
}

// --- resilience ---------------------------------------------------------------

func TestBrokenXrefRecovery(t *testing.T) {
	data := singlePage("BT /F1 12 Tf 72 720 Td (recovered) Tj ET")
	// Corrupt the startxref pointer.
	data = bytes.Replace(data, []byte("startxref\n"), []byte("startxref\n999999 "), 1)
	pd := parsePrimitives(t, data)
	if got := pageText(pd.Pages[0]); got != "recovered" {
		t.Errorf("text = %q", got)
	}
}

func TestEncryptedRejected(t *testing.T) {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [] /Count 0 >>")
	data := b.bytes()
	data = bytes.Replace(data, []byte("/Root 1 0 R"), []byte("/Root 1 0 R /Encrypt 9 0 R"), 1)
	_, err := New().Parse(context.Background(), data)
	if err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Errorf("want encrypted error, got %v", err)
	}
}

func TestGarbageInput(t *testing.T) {
	for _, data := range [][]byte{
		[]byte("%PDF-1.7\ngarbage"),
		[]byte("%PDF-"),
		bytes.Repeat([]byte{0x00, 0xFF}, 512),
	} {
		if _, err := New().Parse(context.Background(), data); err == nil {
			t.Errorf("garbage %q...: expected error", data[:min(8, len(data))])
		}
	}
}

func TestContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New().Parse(ctx, singlePage("BT /F1 12 Tf 72 720 Td (x) Tj ET"))
	if err == nil {
		t.Error("cancelled context must abort parsing")
	}
}

func TestDeterminism(t *testing.T) {
	data := singlePage("BT /F1 12 Tf 72 720 Td (same) Tj 10 0 Td (again) Tj ET")
	a := parsePrimitives(t, data)
	b := parsePrimitives(t, data)
	if pageText(a.Pages[0]) != pageText(b.Pages[0]) {
		t.Error("non-deterministic output")
	}
}

func TestInfoMetadata(t *testing.T) {
	b := &builder{}
	b.add("<< /Type /Catalog /Pages 2 0 R >>")
	b.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	b.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>")
	b.addStream("", "")
	b.add("<< /Title (My Doc) /Author (Ada) /CreationDate (D:20240102030405+05'30') >>")
	b.info = 5

	pd := parsePrimitives(t, b.bytes())
	if pd.Metadata["title"] != "My Doc" || pd.Metadata["author"] != "Ada" {
		t.Errorf("metadata: %v", pd.Metadata)
	}
	if got := pd.Metadata["created"]; got != "2024-01-02T03:04:05+05:30" {
		t.Errorf("created = %q", got)
	}
}
