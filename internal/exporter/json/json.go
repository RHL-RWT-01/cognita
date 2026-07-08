// Package json implements the JSON exporter: a direct, stable serialization
// of the IR. The IR is designed as Go structs first; this package is merely
// one rendering of it.
package json

import (
	"encoding/json"
	"io"

	"github.com/cognita/cognita/internal/ir"
)

// Exporter renders the IR as indented JSON.
type Exporter struct{}

// New returns a JSON exporter.
func New() *Exporter { return &Exporter{} }

func (e *Exporter) Name() string        { return "json" }
func (e *Exporter) ContentType() string { return "application/json" }

func (e *Exporter) Export(doc *ir.Document, w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(doc)
}
