// Package ir defines the Cognita Intermediate Representation (IR).
//
// The IR is the heart of Cognita: every supported document format (PDF,
// DOCX, and future formats) is translated into this common, format-agnostic
// representation. Nothing outside the parsers should ever care what the
// original file format was.
//
// The hierarchy is:
//
//	Document
//	 └── Page (number, dimensions)
//	      └── Block (heading, paragraph, table, image, list, ...)
//	           └── Span (styled inline text runs) / Children (nested blocks)
//
// Every Block carries a deterministic unique ID, its page number, an
// optional bounding box, a reading-order index, a confidence score, style
// information, optional children, and an open-ended metadata map. The open
// metadata map plus additive struct evolution is how future fields
// (embeddings, semantic labels, entities, summaries, relationships) are
// added without breaking compatibility.
//
// The IR is designed as Go structs first; JSON is merely one serialization
// of it (see internal/exporter/json).
package ir
