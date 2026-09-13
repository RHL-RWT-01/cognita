// Reverse-engineerable-IR endpoints: the versioned schema (the IR "ABI"), the
// per-document source map (canonical text ↔ page geometry), and citation
// resolution (a stable address → its text, page and bounding box). Together
// they let AI applications decompile a document and ground any answer back to
// the exact region of the original.
package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// handleQuery runs a deterministic selector query over a stored document and
// returns the matching blocks (with citation context), in reading order.
func (s *Server) handleQuery(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	var sel ir.Selector
	// An empty body is a valid "match everything" query.
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&sel); err != nil {
			writeError(w, badRequestf("invalid query JSON: %v", err))
			return
		}
	}
	matches := doc.Query(sel)
	writeJSON(w, http.StatusOK, map[string]any{
		"document_id": doc.ID,
		"count":       len(matches),
		"matches":     matches,
	})
}

// handleContext packs the highest-value blocks of a document into a token
// budget and returns them in reading order with citations — a grounded,
// model-ready context window. GET /v1/documents/{id}/context?max_tokens=&
// heading_path=&page=&contains=&type=. The focus params (optional) restrict
// eligible content; heading breadcrumbs are always kept for coherence.
func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	opts := ir.ContextOptions{}
	if v := r.URL.Query().Get("max_tokens"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeError(w, badRequestf("invalid max_tokens %q (want a positive integer)", v))
			return
		}
		opts.MaxTokens = n
	}
	if focus := contextFocus(r); focus != nil {
		opts.Focus = focus
	}
	writeJSON(w, http.StatusOK, doc.PackContext(opts))
}

// contextFocus builds an optional focus selector from query params, or nil
// when none are set.
func contextFocus(r *http.Request) *ir.Selector {
	q := r.URL.Query()
	sel := ir.Selector{
		HeadingPath: strings.TrimSpace(q.Get("heading_path")),
		Contains:    strings.TrimSpace(q.Get("contains")),
	}
	for _, t := range q["type"] {
		if t = strings.TrimSpace(t); t != "" {
			sel.Type = append(sel.Type, ir.BlockType(t))
		}
	}
	if p := q.Get("page"); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			sel.Page = []int{n}
		}
	}
	if sel.HeadingPath == "" && sel.Contains == "" && len(sel.Type) == 0 && len(sel.Page) == 0 {
		return nil
	}
	return &sel
}

// handleTransform recompiles a stored document through a deterministic IR→IR
// pipeline and returns the result as IR or an exported format:
//
//	POST /v1/documents/{id}/transform
//	{ "operations": [ {"op":"drop_furniture"}, ... ], "output": "ir"|"markdown"|"text" }
func (s *Server) handleTransform(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	var req struct {
		Operations []ir.Transform `json:"operations"`
		Output     string         `json:"output"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeError(w, badRequestf("invalid transform JSON: %v", err))
			return
		}
	}
	result, err := doc.Transform(req.Operations)
	if err != nil {
		writeError(w, badRequestf("%v", err))
		return
	}
	switch req.Output {
	case "", "ir":
		writeJSON(w, http.StatusOK, map[string]any{
			"document_id": doc.ID,
			"operations":  len(req.Operations),
			"document":    result,
		})
	case "markdown", "text", "json":
		exp, ok := s.exporters[req.Output]
		if !ok {
			writeError(w, badRequestf("unknown output %q", req.Output))
			return
		}
		w.Header().Set("Content-Type", exp.ContentType())
		if err := exp.Export(result, w); err != nil {
			s.log.Error("transform export failed", "output", req.Output, "error", err)
		}
	default:
		writeError(w, badRequestf("unknown output %q (want ir, markdown, text, or json)", req.Output))
	}
}

// handleFidelity returns the document's reconstruction fidelity report — a
// deterministic 0..1 quality score plus per-page breakdown and the concrete
// issues (low confidence, OCR gaps, broken refs) that hold it back.
func (s *Server) handleFidelity(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, doc.Fidelity())
}

// handleSchema serves the IR JSON Schema so SDKs can validate and pin to it.
func (s *Server) handleSchema(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/schema+json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(irSchema))
}

// handleSourceMap returns the document's canonical plain text plus a source map
// (character ranges ↔ block/page/bbox), so a caller can map any span of the
// text back to the page region it came from.
func (s *Server) handleSourceMap(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	text, spans := doc.SourceMap()
	writeJSON(w, http.StatusOK, map[string]any{
		"ir_version":  doc.IRVersion,
		"document_id": doc.ID,
		"text":        text,
		"spans":       spans,
	})
}

// handleLocate resolves a citation ref to its source. Ref forms:
//
//	p2-b7         → the whole block
//	p2-b7:c10-40  → bytes [10,40) of that block's text
func (s *Server) handleLocate(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	blockID, cs, ce, ok := parseRef(ref)
	if !ok {
		writeError(w, badRequestf("invalid ref %q (expected e.g. \"p2-b7\" or \"p2-b7:c10-40\")", ref))
		return
	}
	b, page := doc.BlockByID(blockID)
	if b == nil {
		writeError(w, &apiError{status: http.StatusNotFound, message: "no block with id " + blockID})
		return
	}
	text := b.Text
	if cs >= 0 {
		if cs > len(text) {
			cs = len(text)
		}
		if ce < 0 || ce > len(text) {
			ce = len(text)
		}
		if ce < cs {
			ce = cs
		}
		text = text[cs:ce]
	}
	resp := map[string]any{
		"ref":         ref,
		"document_id": doc.ID,
		"block_id":    b.ID,
		"type":        b.Type,
		"page":        page,
		"confidence":  b.Confidence,
		"text":        text,
	}
	if b.BBox != nil {
		resp["bbox"] = b.BBox
	}
	writeJSON(w, http.StatusOK, resp)
}

// parseRef splits a citation ref into its block id and optional byte range.
// Returns ok=false for an empty or malformed ref. start is -1 when no range.
func parseRef(ref string) (blockID string, start, end int, ok bool) {
	if ref == "" {
		return "", 0, 0, false
	}
	start, end = -1, -1
	blockID = ref
	if i := strings.IndexByte(ref, ':'); i >= 0 {
		blockID = ref[:i]
		rng := ref[i+1:]
		rng = strings.TrimPrefix(rng, "c")
		lo, hi, found := strings.Cut(rng, "-")
		if !found {
			return "", 0, 0, false
		}
		a, err1 := strconv.Atoi(lo)
		b, err2 := strconv.Atoi(hi)
		if err1 != nil || err2 != nil || a < 0 || b < 0 {
			return "", 0, 0, false
		}
		start, end = a, b
	}
	if blockID == "" {
		return "", 0, 0, false
	}
	return blockID, start, end, true
}

// irSchema is a JSON Schema (draft 2020-12) describing the Cognita IR. It is
// intentionally permissive (additionalProperties allowed) so additive IR
// evolution never breaks validators pinned to this version.
const irSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://api.cognita.rahulrawat.in/v1/schema",
  "title": "Cognita IR",
  "x-ir-version": "` + ir.IRVersion + `",
  "type": "object",
  "properties": {
    "ir_version": { "type": "string" },
    "id": { "type": "string" },
    "source_format": { "type": "string", "enum": ["pdf","docx","xlsx","pptx","html","email","image"] },
    "metadata": { "$ref": "#/$defs/metadata" },
    "pages": { "type": "array", "items": { "$ref": "#/$defs/page" } },
    "outline": { "type": "array", "items": { "$ref": "#/$defs/outline" } },
    "bookmarks": { "type": "array", "items": { "$ref": "#/$defs/bookmark" } },
    "diagnostics": { "type": "array", "items": { "$ref": "#/$defs/diagnostic" } }
  },
  "required": ["id", "source_format", "pages"],
  "$defs": {
    "bbox": {
      "type": "object",
      "properties": { "x": {"type":"number"}, "y": {"type":"number"}, "w": {"type":"number"}, "h": {"type":"number"} },
      "required": ["x","y","w","h"]
    },
    "style": {
      "type": "object",
      "properties": {
        "font_name": {"type":"string"}, "font_size": {"type":"number"},
        "bold": {"type":"boolean"}, "italic": {"type":"boolean"}, "underline": {"type":"boolean"},
        "strikethrough": {"type":"boolean"}, "superscript": {"type":"boolean"}, "subscript": {"type":"boolean"},
        "highlight": {"type":"boolean"}, "color": {"type":"string"}
      }
    },
    "span": {
      "type": "object",
      "properties": { "text": {"type":"string"}, "style": {"$ref":"#/$defs/style"}, "link": {"type":"string"} },
      "required": ["text"]
    },
    "block": {
      "type": "object",
      "properties": {
        "id": {"type":"string"},
        "type": {"type":"string","enum":["heading","paragraph","table","image","list","list_item","quote","code","header","footer","caption","page_number"]},
        "page": {"type":"integer"},
        "bbox": {"$ref":"#/$defs/bbox"},
        "reading_order": {"type":"integer"},
        "confidence": {"type":"number","minimum":0,"maximum":1},
        "level": {"type":"integer"},
        "text": {"type":"string"},
        "spans": {"type":"array","items":{"$ref":"#/$defs/span"}},
        "style": {"$ref":"#/$defs/style"},
        "children": {"type":"array","items":{"$ref":"#/$defs/block"}},
        "table": {"$ref":"#/$defs/table"},
        "image_ref": {"type":"string"},
        "metadata": {"type":"object"}
      },
      "required": ["id","type","page","reading_order","confidence"]
    },
    "table": {
      "type": "object",
      "properties": {
        "rows": {"type":"array","items":{"type":"object","properties":{"cells":{"type":"array","items":{
          "type":"object","properties":{"blocks":{"type":"array","items":{"$ref":"#/$defs/block"}},"row_span":{"type":"integer"},"col_span":{"type":"integer"}}
        }}}}},
        "header_rows": {"type":"integer"}
      }
    },
    "page": {
      "type": "object",
      "properties": {
        "number": {"type":"integer"},
        "width": {"type":"number"}, "height": {"type":"number"}, "unit": {"type":"string"},
        "blocks": {"type":"array","items":{"$ref":"#/$defs/block"}},
        "images": {"type":"array"},
        "preview": {"type":"object"},
        "links": {"type":"array","items":{"$ref":"#/$defs/link"}}
      },
      "required": ["number","blocks"]
    },
    "bookmark": {
      "type": "object",
      "properties": {
        "title": {"type":"string"}, "page": {"type":"integer"},
        "children": {"type":"array","items":{"$ref":"#/$defs/bookmark"}}
      },
      "required": ["title"]
    },
    "link": {
      "type": "object",
      "properties": {
        "bbox": {"$ref":"#/$defs/bbox"}, "uri": {"type":"string"}, "page": {"type":"integer"}
      }
    },
    "metadata": {
      "type": "object",
      "properties": {
        "title": {"type":"string"}, "author": {"type":"string"}, "language": {"type":"string"},
        "page_count": {"type":"integer"}, "stats": {"type":"object"}, "custom": {"type":"object"}
      }
    },
    "outline": {
      "type": "object",
      "properties": {
        "title": {"type":"string"}, "level": {"type":"integer"}, "page": {"type":"integer"},
        "block_id": {"type":"string"}, "children": {"type":"array","items":{"$ref":"#/$defs/outline"}}
      }
    },
    "diagnostic": {
      "type": "object",
      "properties": {
        "code": {"type":"string"}, "severity": {"type":"string","enum":["info","warning"]},
        "message": {"type":"string"}, "page": {"type":"integer"}, "block_id": {"type":"string"}
      },
      "required": ["code","severity","message"]
    }
  }
}`
