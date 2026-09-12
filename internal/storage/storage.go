// Package storage defines the document store abstraction: parse once,
// retrieve/re-export/chunk later. The interface hides the backing medium;
// the in-memory implementation ships today, and disk or database backends
// implement the same interface without touching consumers.
package storage

import (
	"errors"
	"time"

	"github.com/cognita/cognita/internal/ir"
)

// ErrNotFound is returned when no document has the requested ID.
var ErrNotFound = errors.New("storage: document not found")

// Summary is the listing view of a stored document.
type Summary struct {
	ID           string    `json:"id"`
	Name         string    `json:"name,omitempty"`
	SourceFormat ir.Format `json:"source_format"`
	Title        string    `json:"title,omitempty"`
	PageCount    int       `json:"page_count"`
	StoredAt     time.Time `json:"stored_at"`
}

// Store persists parsed documents keyed by their deterministic IR ID.
// Implementations must be safe for concurrent use.
// Store persists parsed documents, scoped per owner. ownerID is the account
// that owns the document (empty string is a valid shared namespace used when
// authentication is disabled). A document is only visible to its owner.
type Store interface {
	// Put stores a document for an owner (idempotent: same content, same ID).
	// Name is a display name, typically the uploaded filename.
	Put(ownerID string, doc *ir.Document, name string) (Summary, error)
	// Get returns the owner's stored document, or ErrNotFound.
	Get(ownerID, id string) (*ir.Document, error)
	// List returns the owner's summaries, newest first.
	List(ownerID string) []Summary
	// Delete removes the owner's document; deleting a missing ID is not an error.
	Delete(ownerID, id string)
}
