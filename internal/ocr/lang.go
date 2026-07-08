package ocr

import "context"

// Per-request language selection. The engine is built once at startup with a
// default language set, but a caller (e.g. an HTTP handler that lets the user
// name the document's language) can override it for a single Process call by
// putting the languages on the context. The Tesseract engine reads it in
// Recognize; the builtin engine ignores it.

type langCtxKey struct{}

// WithLanguages returns a context that overrides the OCR language set for the
// work done under it. An empty langs is ignored (the engine default stands).
func WithLanguages(ctx context.Context, langs string) context.Context {
	if langs == "" {
		return ctx
	}
	return context.WithValue(ctx, langCtxKey{}, langs)
}

// languagesFrom reports the per-request language override, if any.
func languagesFrom(ctx context.Context) (string, bool) {
	l, ok := ctx.Value(langCtxKey{}).(string)
	return l, ok && l != ""
}
