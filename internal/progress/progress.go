// Package progress carries an optional, context-scoped progress reporter
// through the parse pipeline. Stages report what they are doing; a streaming
// endpoint (SSE) relays those events to the client so the UI shows the real
// work happening instead of a canned animation. When no reporter is attached
// (the normal, non-streaming path) Report is a cheap no-op.
package progress

import "context"

// Event is one progress update emitted during parsing.
type Event struct {
	// Stage is a coarse machine-readable phase, e.g. "detect", "parse",
	// "ocr", "layout", "analyze".
	Stage string `json:"stage"`
	// Message is a short human-readable detail.
	Message string `json:"message,omitempty"`
	// Page / Pages describe per-page progress within a stage (0 when N/A).
	Page  int `json:"page,omitempty"`
	Pages int `json:"pages,omitempty"`
}

// Reporter receives progress events. Implementations must be safe to call from
// the goroutine running the parse.
type Reporter func(Event)

type reporterKey struct{}

// With attaches a reporter to ctx. A nil reporter leaves ctx unchanged.
func With(ctx context.Context, fn Reporter) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, reporterKey{}, fn)
}

// Report delivers an event to the reporter attached to ctx, if any.
func Report(ctx context.Context, ev Event) {
	if fn, ok := ctx.Value(reporterKey{}).(Reporter); ok && fn != nil {
		fn(ev)
	}
}
