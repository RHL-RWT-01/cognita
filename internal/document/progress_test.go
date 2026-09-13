package document

import (
	"context"
	"testing"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/parser/html"
	"github.com/cognita/cognita/internal/progress"
)

func ensureHTMLParser() {
	if _, err := parser.Get(ir.Format("html")); err != nil {
		parser.Register(html.New())
	}
}

func TestProcessEmitsProgressStages(t *testing.T) {
	ensureHTMLParser()
	m := NewManager()
	var events []progress.Event
	ctx := progress.With(context.Background(), func(e progress.Event) { events = append(events, e) })

	html := []byte("<html><body><h1>Title</h1><p>Some body text here.</p></body></html>")
	if _, err := m.Process(ctx, html); err != nil {
		t.Fatalf("Process: %v", err)
	}

	seen := map[string]bool{}
	for _, e := range events {
		seen[e.Stage] = true
	}
	// HTML parses straight to IR, so "layout" is not emitted for it; detect
	// and parse are the universal stages that prove the reporter plumbing.
	for _, want := range []string{"detect", "parse"} {
		if !seen[want] {
			t.Errorf("missing progress stage %q; got %+v", want, events)
		}
	}
}

func TestNoReporterIsNoOp(t *testing.T) {
	// Processing without a reporter attached must still succeed (Report no-ops).
	ensureHTMLParser()
	m := NewManager()
	if _, err := m.Process(context.Background(), []byte("<html><body><p>x</p></body></html>")); err != nil {
		t.Fatalf("Process without reporter: %v", err)
	}
}
