// Package apikey defines the API-key authorization contract. The interface
// here is storage-agnostic and dependency-free; concrete backends (such as
// the MongoDB store in the mongostore subpackage) implement it, so the API
// layer never depends on a specific database.
package apikey

import (
	"context"
	"time"
)

// Validator reports whether a presented API key is authorized. Valid
// returns (true, nil) for a known key, (false, nil) for an unknown key, and
// a non-nil error only when the backend itself is unavailable.
type Validator interface {
	Valid(ctx context.Context, key string) (bool, error)
}

// ParseEvent is the audit record written for one parse request, associated
// with the API key that made it.
type ParseEvent struct {
	Key        string    // the API key that made the request (empty for session auth)
	UserID     string    // owning user id, when known (session auth or a user key)
	Filename   string    // uploaded filename, if any
	Format     string    // detected source format (pdf, docx, ...)
	SizeBytes  int       // uploaded document size
	Pages      int       // page count of the result
	OCREngine  string    // OCR engine used, if the document was OCR'd
	Languages  string    // effective OCR language set
	Mode       string    // parse mode used: "code" or "vlm"
	DocumentID string    // deterministic document id
	DurationMS int64     // wall-clock parse time in milliseconds
	At         time.Time // when the request completed (UTC)
}

// EventRecorder records per-key parse metadata. Backends that don't support
// it simply aren't wired in; the API layer treats recording as best-effort.
type EventRecorder interface {
	RecordParse(ctx context.Context, ev ParseEvent) error
}
