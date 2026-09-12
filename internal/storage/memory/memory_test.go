package memory

import (
	"fmt"
	"testing"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/storage"
)

func mkdoc(id string) *ir.Document {
	return &ir.Document{ID: id, SourceFormat: ir.FormatPDF,
		Metadata: ir.Metadata{Title: "T-" + id, PageCount: 1}}
}

func TestPutGetListDelete(t *testing.T) {
	s := New(10)
	sum, err := s.Put("", mkdoc("a1"), "report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if sum.ID != "a1" || sum.Name != "report.pdf" || sum.Title != "T-a1" {
		t.Errorf("summary: %+v", sum)
	}
	doc, err := s.Get("", "a1")
	if err != nil || doc.ID != "a1" {
		t.Fatalf("get: %v, %v", doc, err)
	}
	if _, err := s.Get("", "missing"); err != storage.ErrNotFound {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	s.Put("", mkdoc("b2"), "second.docx")
	list := s.List("")
	if len(list) != 2 || list[0].ID != "b2" {
		t.Errorf("list (newest first): %+v", list)
	}
	s.Delete("", "a1")
	if _, err := s.Get("", "a1"); err != storage.ErrNotFound {
		t.Error("delete did not remove document")
	}
	s.Delete("", "a1") // idempotent
}

func TestEviction(t *testing.T) {
	s := New(3)
	for i := 0; i < 5; i++ {
		s.Put("", mkdoc(fmt.Sprintf("d%d", i)), "")
	}
	if got := len(s.List("")); got != 3 {
		t.Fatalf("store holds %d docs, want 3", got)
	}
	if _, err := s.Get("", "d0"); err != storage.ErrNotFound {
		t.Error("oldest doc not evicted")
	}
	if _, err := s.Get("", "d4"); err != nil {
		t.Error("newest doc evicted")
	}
}
