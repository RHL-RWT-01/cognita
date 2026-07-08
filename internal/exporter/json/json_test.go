package json

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func TestExportRoundTrip(t *testing.T) {
	doc := &ir.Document{
		ID:           "abc",
		SourceFormat: ir.FormatDOCX,
		Metadata:     ir.Metadata{Title: "T", PageCount: 1},
		Pages: []*ir.Page{{Number: 1, Blocks: []*ir.Block{
			{ID: "p1-b0", Type: ir.Heading, Level: 1, Text: "Hi", Confidence: 1},
		}}},
	}
	var buf bytes.Buffer
	if err := New().Export(doc, &buf); err != nil {
		t.Fatal(err)
	}
	var back ir.Document
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if back.ID != "abc" || back.SourceFormat != ir.FormatDOCX ||
		len(back.Pages) != 1 || back.Pages[0].Blocks[0].Text != "Hi" {
		t.Errorf("round trip mismatch: %+v", back)
	}
}
