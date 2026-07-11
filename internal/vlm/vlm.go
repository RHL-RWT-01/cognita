// Package vlm defines the vision-language-model parsing contract and the
// shared machinery every VLM backend needs: the Engine interface the
// document manager calls, and a converter that turns the per-page Markdown
// a VLM emits back into Cognita IR.
//
// VLM parsing is an alternative front end to the same IR, not a bypass of
// it: a backend (e.g. internal/vlm/gemini) transcribes the document
// visually into Markdown, PagesToIR lifts that Markdown into IR blocks, and
// from there every exporter, the chunker and the console work unchanged.
// The deterministic code pipeline remains the default; VLM mode is opt-in
// per request.
package vlm

import (
	"context"
	"errors"

	"github.com/cognita/cognita/internal/ir"
)

// ErrUnavailable is returned when VLM parsing is requested but no engine is
// configured (e.g. no API key was provided).
var ErrUnavailable = errors.New("vlm: no vision model configured (set GEMINI_API_KEY)")

// Request carries one document into a VLM engine.
type Request struct {
	// Data is the raw file bytes exactly as uploaded.
	Data []byte
	// Format is the detected source format (pdf, image, ...).
	Format ir.Format
	// MIME is the concrete media type of Data, e.g. "application/pdf" or
	// "image/png".
	MIME string
	// LanguageHint is the client's OCR language spec ("tha+eng"), passed to
	// the model as a hint. Empty means unspecified.
	LanguageHint string
	// Instructions is an optional client-supplied addendum to the
	// transcription prompt (e.g. "extract the invoice line items as a
	// table"). It refines the output but cannot override the page-break
	// protocol the converter depends on.
	Instructions string
}

// Engine transcribes a document visually into an IR document. Engines must
// be safe for concurrent use.
type Engine interface {
	// Name identifies the backend, e.g. "gemini".
	Name() string
	// Model is the concrete model id, e.g. "gemini-2.5-flash".
	Model() string
	// Supports reports whether the engine can consume this format natively.
	Supports(f ir.Format) bool
	// Parse converts the document into IR. The returned document carries
	// pages and blocks only; the manager finalizes IDs, metadata and images.
	Parse(ctx context.Context, req Request) (*ir.Document, error)
}

// RemoteError marks a failure of the remote model API (network, quota,
// upstream 5xx) so the HTTP layer can map it to 502 instead of 500.
type RemoteError struct{ Err error }

func (e *RemoteError) Error() string { return e.Err.Error() }
func (e *RemoteError) Unwrap() error { return e.Err }

// PagesToIR builds an IR document from per-page Markdown transcriptions.
func PagesToIR(pages []string) *ir.Document {
	doc := &ir.Document{}
	for i, md := range pages {
		page := &ir.Page{Number: i + 1, Blocks: BlocksFromMarkdown(md)}
		doc.Pages = append(doc.Pages, page)
	}
	doc.AssignIDs()
	return doc
}
