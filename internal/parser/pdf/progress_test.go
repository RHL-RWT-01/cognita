package pdf

import (
	"context"
	"testing"

	"github.com/cognita/cognita/internal/progress"
)

func TestParseEmitsPerPageProgress(t *testing.T) {
	var events []progress.Event
	ctx := progress.With(context.Background(), func(e progress.Event) { events = append(events, e) })

	// pdfWithOutlineAndLinks is a 2-page document.
	if _, err := New().Parse(ctx, pdfWithOutlineAndLinks()); err != nil {
		t.Fatalf("Parse: %v", err)
	}

	var pageEvents int
	for _, e := range events {
		if e.Stage == "parse" && e.Message == "page" {
			pageEvents++
			if e.Pages != 2 {
				t.Errorf("page event reports %d pages, want 2", e.Pages)
			}
		}
	}
	if pageEvents != 2 {
		t.Errorf("expected 2 per-page progress events, got %d", pageEvents)
	}
}
