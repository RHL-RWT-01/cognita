// Package exporter defines the interface every output format implements.
//
// Exporters consume ONLY the IR. They must never know or care what the
// source document format was. Adding a new output format (HTML, RAG chunks,
// search index, ...) means implementing Exporter - nothing upstream changes.
package exporter

import (
	"io"

	"github.com/cognita/cognita/internal/ir"
)

// Exporter renders an IR document into one output format.
type Exporter interface {
	// Name is the canonical exporter name, e.g. "markdown", "json", "text".
	Name() string
	// ContentType is the MIME type of the output.
	ContentType() string
	// Export writes the rendered document to w. Exporters must be
	// deterministic and safe for concurrent use.
	Export(doc *ir.Document, w io.Writer) error
}
