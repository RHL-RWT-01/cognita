// Package pdf implements a PDF parser written from first principles per
// ISO 32000-1 (PDF 1.7), with no third-party PDF libraries.
//
// The package is organized as independent modules:
//
//	lexer.go    - byte-level tokenizer for PDF syntax
//	object.go   - the object model (this file)
//	document.go - xref tables/streams, trailer, object loading, object streams
//	filter.go   - stream filters (Flate, LZW, ASCIIHex, ASCII85, RunLength)
//	pages.go    - page tree walking with inherited attributes
//	content.go  - content-stream interpreter (graphics/text state machine)
//	font.go     - font & encoding handling, ToUnicode CMaps
//	encoding.go - built-in encoding tables and glyph-name mapping
//	pdf.go      - the parser.Parser implementation and primitive assembly
//
// The parser emits positioned primitives (internal/primitive); structure
// recovery is the layout engine's job.
package pdf

import (
	"fmt"
	"math"
)

// Object is any PDF object. Concrete types:
//
//	nil (null), bool, int64, float64, String, Name, Array, Dict, *Stream, Ref
type Object any

// Name is a PDF name object (written /Name).
type Name string

// String is a PDF string object (literal or hex); raw bytes, not Unicode.
type String []byte

// Array is a PDF array.
type Array []Object

// Dict is a PDF dictionary.
type Dict map[Name]Object

// Ref is an indirect object reference (e.g. "12 0 R").
type Ref struct {
	Num, Gen int
}

// Stream is a stream object: a dictionary plus raw (still encoded) data.
type Stream struct {
	Dict Dict
	Raw  []byte
}

// --- typed accessors ---------------------------------------------------------
//
// Accessors resolve indirect references through a resolver (the document).

type resolver interface {
	resolve(Object) Object
}

// nopResolver leaves references unresolved (used before the xref exists).
type nopResolver struct{}

func (nopResolver) resolve(o Object) Object { return o }

func (d Dict) get(r resolver, key Name) Object {
	if d == nil {
		return nil
	}
	return r.resolve(d[key])
}

func (d Dict) name(r resolver, key Name) (Name, bool) {
	n, ok := d.get(r, key).(Name)
	return n, ok
}

func (d Dict) dict(r resolver, key Name) (Dict, bool) {
	v, ok := d.get(r, key).(Dict)
	return v, ok
}

func (d Dict) array(r resolver, key Name) (Array, bool) {
	v := d.get(r, key)
	if a, ok := v.(Array); ok {
		return a, true
	}
	if v != nil {
		// A single element may stand in for a one-element array.
		return Array{v}, true
	}
	return nil, false
}

func (d Dict) int(r resolver, key Name) (int64, bool) {
	return toInt(d.get(r, key))
}

func (d Dict) float(r resolver, key Name) (float64, bool) {
	return toFloat(d.get(r, key))
}

func (d Dict) str(r resolver, key Name) (String, bool) {
	s, ok := d.get(r, key).(String)
	return s, ok
}

func (d Dict) stream(r resolver, key Name) (*Stream, bool) {
	s, ok := d.get(r, key).(*Stream)
	return s, ok
}

func toInt(o Object) (int64, bool) {
	switch v := o.(type) {
	case int64:
		return v, true
	case float64:
		if v == math.Trunc(v) {
			return int64(v), true
		}
	}
	return 0, false
}

func toFloat(o Object) (float64, bool) {
	switch v := o.(type) {
	case int64:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
}

func objType(o Object) string {
	switch o.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case int64:
		return "integer"
	case float64:
		return "real"
	case String:
		return "string"
	case Name:
		return "name"
	case Array:
		return "array"
	case Dict:
		return "dict"
	case *Stream:
		return "stream"
	case Ref:
		return "ref"
	}
	return fmt.Sprintf("%T", o)
}
