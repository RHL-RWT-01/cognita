// Package parser defines the interface every format parser implements and
// a registry the document manager uses to look parsers up by format.
//
// A parser converts one file format into either a fully structured IR
// document (formats like DOCX whose structure is explicit) or a primitive
// document (coordinate-based formats like PDF) that the layout engine then
// converts into IR. Adding a new format means implementing Parser and
// registering it - nothing else in the system changes.
package parser

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/primitive"
)

// Result is the output of a parser. Exactly one of Document or Primitives
// is non-nil: Document when the format's structure is explicit, Primitives
// when layout analysis is required to recover structure.
type Result struct {
	Document   *ir.Document
	Primitives *primitive.Document
}

// Parser converts one document format into IR or primitives.
type Parser interface {
	// Format returns the canonical format name, e.g. "pdf", "docx".
	Format() ir.Format
	// Parse consumes the raw file bytes and produces a Result. Parsers must
	// be safe for concurrent use and deterministic: identical input yields
	// identical output.
	Parse(ctx context.Context, data []byte) (*Result, error)
}

var (
	mu       sync.RWMutex
	registry = map[ir.Format]Parser{}
)

// Register adds a parser to the global registry. It panics on duplicate
// registration, mirroring database/sql driver semantics.
func Register(p Parser) {
	mu.Lock()
	defer mu.Unlock()
	f := p.Format()
	if _, dup := registry[f]; dup {
		panic(fmt.Sprintf("parser: duplicate registration for format %q", f))
	}
	registry[f] = p
}

// Get returns the parser registered for the format.
func Get(f ir.Format) (Parser, error) {
	mu.RLock()
	defer mu.RUnlock()
	p, ok := registry[f]
	if !ok {
		return nil, fmt.Errorf("parser: no parser registered for format %q", f)
	}
	return p, nil
}

// Formats lists the registered formats, sorted.
func Formats() []ir.Format {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]ir.Format, 0, len(registry))
	for f := range registry {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
