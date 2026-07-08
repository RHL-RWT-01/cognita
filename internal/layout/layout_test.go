package layout

import (
	"reflect"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/primitive"
)

// frag builds a fragment whose bbox is derived from a rough char width of
// 0.5×size, which is close enough for layout heuristics.
func frag(text string, x, y, size float64) primitive.Fragment {
	return primitive.Fragment{
		Text: text, X: x, Y: y,
		Width: float64(len(text)) * size * 0.5, Height: size,
		Baseline: y + size*0.8, FontName: "Helvetica", FontSize: size,
	}
}

func boldFrag(text string, x, y, size float64) primitive.Fragment {
	f := frag(text, x, y, size)
	f.Bold = true
	f.FontName = "Helvetica-Bold"
	return f
}

func onePageDoc(frags []primitive.Fragment) *primitive.Document {
	return &primitive.Document{Pages: []*primitive.Page{{
		Number: 1, Width: 612, Height: 792, Fragments: frags,
	}}}
}

func analyze(t *testing.T, pd *primitive.Document) *ir.Document {
	t.Helper()
	doc, err := New().Analyze(pd)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func bodyBlocks(doc *ir.Document, page int) []*ir.Block {
	var out []*ir.Block
	for _, b := range doc.Pages[page].Blocks {
		if b.Type != ir.Header && b.Type != ir.Footer && b.Type != ir.PageNumber {
			out = append(out, b)
		}
	}
	return out
}

func TestLineGroupingAndSpaces(t *testing.T) {
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("Hello", 72, 100, 11),
		frag("world", 72+5*11*0.5+4, 100, 11), // gap ⇒ space
		frag("!", 72+11*11*0.5, 100.5, 11),    // tiny baseline jitter, no gap
	}))
	blocks := bodyBlocks(doc, 0)
	if len(blocks) != 1 {
		t.Fatalf("want 1 block, got %d", len(blocks))
	}
	if blocks[0].Text != "Hello world!" {
		t.Errorf("text = %q", blocks[0].Text)
	}
}

func TestBlockSplitOnGapAndHeading(t *testing.T) {
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("Big Title", 72, 72, 24),
		frag("Body line one continues here", 72, 120, 11),
		frag("and wraps to line two.", 72, 134, 11),
		frag("A second paragraph after a gap.", 72, 190, 11),
	}))
	blocks := bodyBlocks(doc, 0)
	if len(blocks) != 3 {
		t.Fatalf("want 3 blocks, got %d: %+v", len(blocks), summarize(blocks))
	}
	if blocks[0].Type != ir.Heading || blocks[0].Level != 1 {
		t.Errorf("first block: %s level %d, want heading level 1", blocks[0].Type, blocks[0].Level)
	}
	if blocks[0].Confidence >= 1.0 {
		t.Errorf("heuristic heading must carry confidence < 1, got %v", blocks[0].Confidence)
	}
	if blocks[1].Text != "Body line one continues here and wraps to line two." {
		t.Errorf("merged paragraph = %q", blocks[1].Text)
	}
}

func TestBoldShortLineIsHeading(t *testing.T) {
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		boldFrag("Methods", 72, 72, 11),
		frag("We measured everything twice to be sure of the results.", 72, 110, 11),
	}))
	blocks := bodyBlocks(doc, 0)
	if blocks[0].Type != ir.Heading {
		t.Errorf("bold short line type = %s, want heading", blocks[0].Type)
	}
}

func TestHyphenationMerge(t *testing.T) {
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("This word is hyphen-", 72, 100, 11),
		frag("ated across lines.", 72, 114, 11),
	}))
	blocks := bodyBlocks(doc, 0)
	if blocks[0].Text != "This word is hyphenated across lines." {
		t.Errorf("text = %q", blocks[0].Text)
	}
}

func TestBulletAndNestedList(t *testing.T) {
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("• first item", 72, 100, 11),
		frag("• second item", 72, 116, 11),
		frag("• nested item", 100, 132, 11),
	}))
	blocks := bodyBlocks(doc, 0)
	if len(blocks) != 1 || blocks[0].Type != ir.List {
		t.Fatalf("want one list, got %v", summarize(blocks))
	}
	list := blocks[0]
	if ordered, _ := list.Metadata["ordered"].(bool); ordered {
		t.Error("bullet list marked ordered")
	}
	if len(list.Children) != 2 {
		t.Fatalf("want 2 top items, got %d", len(list.Children))
	}
	if list.Children[0].Text != "first item" {
		t.Errorf("item text = %q (marker not stripped?)", list.Children[0].Text)
	}
	second := list.Children[1]
	if len(second.Children) != 1 || second.Children[0].Type != ir.List {
		t.Fatalf("nested list missing under second item: %+v", second)
	}
	if second.Children[0].Children[0].Text != "nested item" {
		t.Errorf("nested item = %q", second.Children[0].Children[0].Text)
	}
}

func TestOrderedList(t *testing.T) {
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		frag("1. alpha", 72, 100, 11),
		frag("2. beta", 72, 116, 11),
	}))
	blocks := bodyBlocks(doc, 0)
	if blocks[0].Type != ir.List {
		t.Fatalf("want list, got %v", summarize(blocks))
	}
	if ordered, _ := blocks[0].Metadata["ordered"].(bool); !ordered {
		t.Error("numbered list not marked ordered")
	}
}

func TestTwoColumnReadingOrder(t *testing.T) {
	var frags []primitive.Fragment
	// Left column x∈[72,280], right column x∈[330,540].
	for i := 0; i < 5; i++ {
		frags = append(frags, frag("left text line number", 72, 100+float64(i)*20, 10))
		frags = append(frags, frag("right text line number", 330, 100+float64(i)*20, 10))
	}
	doc := analyze(t, onePageDoc(frags))
	blocks := bodyBlocks(doc, 0)
	var joined string
	for _, b := range blocks {
		joined += b.Text + " | "
	}
	// All left-column content must precede right-column content.
	leftFirst := true
	seenRight := false
	for _, b := range blocks {
		if b.BBox.X > 300 {
			seenRight = true
		} else if seenRight {
			leftFirst = false
		}
	}
	if !leftFirst {
		t.Errorf("column order wrong: %s", joined)
	}
}

// TestOCRWordFragmentsReadingOrder simulates OCR output: word-level
// fragments whose box heights (and therefore box-bottom baselines) vary
// with ascenders/descenders, and whose staggered word boundaries used to
// fake a column gutter. Reading order must remain natural.
func TestOCRWordFragmentsReadingOrder(t *testing.T) {
	word := func(text string, x, y, h float64) primitive.Fragment {
		return primitive.Fragment{
			Text: text, X: x, Y: y,
			Width: float64(len(text)) * 10, Height: h,
			Baseline: y + h, FontName: "OCR", FontSize: h,
		}
	}
	frags := []primitive.Fragment{
		// Line 1: "ACME Corp Invoice 2024" — Corp has a descender (taller box).
		word("ACME", 6, 6, 21), word("Corp", 99, 6, 30),
		word("Invoice", 183, 6, 21), word("2024", 270, 6, 21),
		// Line 2 with staggered boundaries relative to line 1 and 3.
		word("Total", 6, 45, 21), word("Due:", 90, 45, 21), word("1,250.00", 165, 45, 27),
		// Line 3.
		word("Thank", 6, 84, 21), word("you", 90, 84, 24),
		word("for", 140, 84, 21), word("your", 190, 84, 24), word("business", 250, 84, 21),
	}
	doc := analyze(t, &primitive.Document{Pages: []*primitive.Page{{
		Number: 1, Width: 360, Height: 140, Fragments: frags,
	}}})
	var all []string
	for _, b := range bodyBlocks(doc, 0) {
		all = append(all, b.Text)
	}
	joined := strings.Join(all, " ")
	want := "ACME Corp Invoice 2024 Total Due: 1,250.00 Thank you for your business"
	if joined != want {
		t.Errorf("reading order:\n got %q\nwant %q", joined, want)
	}
}

func TestSingleColumnNotSplit(t *testing.T) {
	var frags []primitive.Fragment
	for i := 0; i < 6; i++ {
		frags = append(frags, frag("a full width line of running prose crossing the middle of the page", 72, 100+float64(i)*14, 11))
	}
	doc := analyze(t, onePageDoc(frags))
	blocks := bodyBlocks(doc, 0)
	if len(blocks) != 1 {
		t.Errorf("full-width prose split into %d blocks", len(blocks))
	}
}

func TestHeaderFooterPageNumber(t *testing.T) {
	pages := make([]*primitive.Page, 3)
	for i := range pages {
		pages[i] = &primitive.Page{
			Number: i + 1, Width: 612, Height: 792,
			Fragments: []primitive.Fragment{
				frag("ACME Annual Report", 72, 20, 9), // repeated header band
				frag("Body content unique page", 72, 300, 11),
				frag("7", 300, 770, 9), // page number band
			},
		}
	}
	// Make body text differ per page so it can't be furniture.
	pages[1].Fragments[1].Text = "Totally different body here"
	pages[2].Fragments[1].Text = "Third page body prose text"

	doc := analyze(t, &primitive.Document{Pages: pages})
	first := doc.Pages[0].Blocks
	if first[0].Type != ir.Header {
		t.Errorf("first block = %s, want header", first[0].Type)
	}
	last := first[len(first)-1]
	if last.Type != ir.PageNumber {
		t.Errorf("last block = %s, want page_number", last.Type)
	}
	for _, b := range first {
		if b.Type == ir.Paragraph && b.Text == "ACME Annual Report" {
			t.Error("running header leaked into body")
		}
	}
}

func TestCodeBlock(t *testing.T) {
	f1 := frag("func main() {", 72, 100, 10)
	f1.FontName = "Courier"
	f2 := frag("}", 72, 112, 10)
	f2.FontName = "Courier"
	doc := analyze(t, onePageDoc([]primitive.Fragment{f1, f2}))
	blocks := bodyBlocks(doc, 0)
	if blocks[0].Type != ir.Code {
		t.Fatalf("type = %s, want code", blocks[0].Type)
	}
	if blocks[0].Text != "func main() {\n}" {
		t.Errorf("code text = %q (line breaks must survive)", blocks[0].Text)
	}
}

func TestTableDetectedAndRaggedNot(t *testing.T) {
	mkRow := func(y float64, a, b, c string) []primitive.Fragment {
		return []primitive.Fragment{
			frag(a, 72, y, 10), frag(b, 250, y, 10), frag(c, 420, y, 10),
		}
	}
	var frags []primitive.Fragment
	frags = append(frags, mkRow(100, "Name", "Qty", "Price")...)
	frags = append(frags, mkRow(115, "Bolt", "12", "0.30")...)
	frags = append(frags, mkRow(130, "Nut", "40", "0.10")...)
	doc := analyze(t, onePageDoc(frags))
	blocks := bodyBlocks(doc, 0)
	var table *ir.Block
	for _, b := range blocks {
		if b.Type == ir.Table {
			table = b
		}
	}
	if table == nil {
		t.Fatalf("aligned rows not detected as table: %v", summarize(blocks))
	}
	if len(table.TableData.Rows) != 3 || len(table.TableData.Rows[0].Cells) != 3 {
		t.Errorf("table shape %dx%d, want 3x3",
			len(table.TableData.Rows), len(table.TableData.Rows[0].Cells))
	}
	if got := table.TableData.Rows[1].Cells[0].CellText(); got != "Bolt" {
		t.Errorf("cell = %q", got)
	}

	// Ragged lines must NOT become a table.
	ragged := analyze(t, onePageDoc([]primitive.Fragment{
		frag("Some prose sentence", 72, 100, 10),
		frag("continues", 260, 100, 10),
		frag("Another line", 72, 115, 10),
		frag("with", 200, 115, 10),
		frag("words", 380, 115, 10),
	}))
	for _, b := range bodyBlocks(ragged, 0) {
		if b.Type == ir.Table {
			t.Error("ragged prose misdetected as table")
		}
	}
}

func TestImageAndCaption(t *testing.T) {
	pd := onePageDoc([]primitive.Fragment{
		frag("Intro paragraph above.", 72, 80, 11),
		frag("Figure 1: The architecture", 72, 320, 9),
	})
	pd.Pages[0].Images = []primitive.Image{{
		Name: "img1.png", MIME: "image/png", X: 72, Y: 120, Width: 300, Height: 180,
		PixelWidth: 600, PixelHeight: 360, Data: []byte{1, 2, 3},
	}}
	doc := analyze(t, pd)
	blocks := bodyBlocks(doc, 0)
	if len(blocks) != 3 {
		t.Fatalf("want 3 blocks, got %v", summarize(blocks))
	}
	if blocks[1].Type != ir.Image || blocks[1].ImageData.Name != "img1.png" {
		t.Errorf("middle block: %+v", blocks[1])
	}
	if blocks[2].Type != ir.Caption {
		t.Errorf("caption block type = %s", blocks[2].Type)
	}
}

func TestMetadataMapping(t *testing.T) {
	doc := analyze(t, &primitive.Document{
		Metadata: map[string]string{
			"title":    "T",
			"author":   "A",
			"created":  "2024-05-01T10:00:00Z",
			"weirdkey": "custom-value",
		},
		Pages: []*primitive.Page{{Number: 1, Width: 100, Height: 100}},
	})
	md := doc.Metadata
	if md.Title != "T" || md.Author != "A" {
		t.Errorf("metadata: %+v", md)
	}
	if md.CreatedAt == nil || md.CreatedAt.Year() != 2024 {
		t.Errorf("created not parsed: %v", md.CreatedAt)
	}
	if md.Custom["weirdkey"] != "custom-value" {
		t.Errorf("custom key lost: %v", md.Custom)
	}
	if md.PageCount != 1 {
		t.Errorf("page count = %d", md.PageCount)
	}
}

func TestDeterminism(t *testing.T) {
	build := func() *primitive.Document {
		return onePageDoc([]primitive.Fragment{
			frag("Title Here", 72, 72, 20),
			frag("• one", 72, 120, 11),
			frag("• two", 72, 136, 11),
			frag("Prose paragraph after list.", 72, 180, 11),
		})
	}
	a := analyze(t, build())
	b := analyze(t, build())
	if !reflect.DeepEqual(a, b) {
		t.Error("Analyze is not deterministic")
	}
}

func TestEmptyAndDegenerate(t *testing.T) {
	if _, err := New().Analyze(&primitive.Document{}); err != nil {
		t.Fatal(err)
	}
	doc, err := New().Analyze(&primitive.Document{Pages: []*primitive.Page{
		{Number: 1}, // zero size, no fragments
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Pages) != 1 || len(doc.Pages[0].Blocks) != 0 {
		t.Errorf("degenerate page mishandled: %+v", doc.Pages)
	}
}

func summarize(blocks []*ir.Block) []string {
	var out []string
	for _, b := range blocks {
		out = append(out, string(b.Type)+":"+b.Text)
	}
	return out
}

func TestOverprintDedup(t *testing.T) {
	// Fake-bold: each word drawn twice at a ~0.3pt offset.
	mk := func(text string, x float64) primitive.Fragment {
		f := frag(text, x, 100, 11)
		return f
	}
	doc := analyze(t, onePageDoc([]primitive.Fragment{
		mk("Bold", 72), mk("Bold", 72.3), // double strike
		mk("text", 110), mk("text", 110.3),
	}))
	blocks := bodyBlocks(doc, 0)
	if len(blocks) != 1 {
		t.Fatalf("blocks: %v", summarize(blocks))
	}
	if blocks[0].Text != "Bold text" {
		t.Errorf("overprint not deduped: %q", blocks[0].Text)
	}
}

func TestAdjacentRepeatNotDeduped(t *testing.T) {
	// "1" then "1" as adjacent glyphs of "11" must NOT be deduped.
	f1 := frag("1", 72, 100, 11)
	f2 := frag("1", 72+f1.Width, 100, 11)
	doc := analyze(t, onePageDoc([]primitive.Fragment{f1, f2}))
	blocks := bodyBlocks(doc, 0)
	if blocks[0].Text != "11" {
		t.Errorf("adjacent repeat wrongly deduped: %q", blocks[0].Text)
	}
}
