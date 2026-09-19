package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"cognita/internal/canonical"
	"cognita/internal/chunk"
	"cognita/internal/ir"
	"cognita/internal/ocr"
	"cognita/internal/render"
	"cognita/internal/search"
	"cognita/internal/storage"
)

// maxSearchDocs caps how many of an owner's documents a single search scans.
const maxSearchDocs = 1000

// handleSearch runs full-text search across the caller's stored documents:
// GET /v1/search?q=&limit=. Returns block-level hits with citations and
// snippets, most relevant first.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if len(q) > 500 {
		q = q[:500]
	}
	opts := search.Options{}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeError(w, badRequestf("invalid limit %q", v))
			return
		}
		opts.Limit = n
	}

	owner := s.docOwner(r)
	summaries := s.store.List(owner)
	if len(summaries) > maxSearchDocs {
		summaries = summaries[:maxSearchDocs]
	}
	docs := make([]*ir.Document, 0, len(summaries))
	for _, sum := range summaries {
		d, err := s.store.Get(owner, sum.ID)
		if err != nil {
			continue
		}
		// The listing summary carries the display title even when the IR's
		// metadata title is blank.
		if d.Metadata.Title == "" && sum.Title != "" {
			d.Metadata.Title = sum.Title
		}
		docs = append(docs, d)
	}

	hits := search.Query(docs, q, opts)
	writeJSON(w, http.StatusOK, map[string]any{
		"query":     q,
		"documents": len(docs),
		"count":     len(hits),
		"hits":      hits,
	})
}

// handleChunk splits a document into RAG chunks. The body is either an
// uploaded file (multipart or raw, parsed first) or an already-parsed IR
// document (Content-Type: application/json). Options come from the
// "max_chars" and "overlap" parameters.
func (s *Server) handleChunk(w http.ResponseWriter, r *http.Request) {
	opts := chunkOptions(r)

	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/json" {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxUpload))
		if err != nil {
			writeError(w, wrapBodyErr(err))
			return
		}
		var doc ir.Document
		if err := json.Unmarshal(body, &doc); err != nil {
			writeError(w, badRequestf("invalid IR document JSON: %v", err))
			return
		}
		writeChunks(w, &doc, opts)
		return
	}

	start := time.Now()
	data, filename, _, err := s.readDocument(r)
	if err != nil {
		writeError(w, err)
		return
	}
	langs, err := requestLanguages(r)
	if err != nil {
		writeError(w, err)
		return
	}
	popts, err := parseOptions(r, langs)
	if err != nil {
		writeError(w, err)
		return
	}
	// Chunking an upload parses it, so it draws from the daily budget too.
	// (Re-chunking an already-parsed IR via the JSON path above is free.)
	if !s.enforceDailyLimit(w, r) {
		return
	}
	doc, err := s.manager.ProcessWith(ocr.WithLanguages(r.Context(), langs), data, popts)
	if err != nil {
		writeError(w, err)
		return
	}
	s.recordParse(r, doc, filename, langs, len(data), start)
	s.recordUsage(r)
	writeChunks(w, doc, opts)
}

// handleStoreDocument parses an upload and stores the IR for later
// retrieval, export and chunking.
func (s *Server) handleStoreDocument(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	data, filename, _, err := s.readDocument(r)
	if err != nil {
		writeError(w, err)
		return
	}
	langs, err := requestLanguages(r)
	if err != nil {
		writeError(w, err)
		return
	}
	popts, err := parseOptions(r, langs)
	if err != nil {
		writeError(w, err)
		return
	}
	// Storing parses the upload, so it draws from the daily budget too.
	if !s.enforceDailyLimit(w, r) {
		return
	}
	doc, err := s.manager.ProcessWith(ocr.WithLanguages(r.Context(), langs), data, popts)
	if err != nil {
		writeError(w, err)
		return
	}
	s.recordParse(r, doc, filename, langs, len(data), start)
	s.recordUsage(r)
	sum, err := s.store.Put(s.docOwner(r), doc, filename)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sum)
}

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"documents": s.store.List(s.docOwner(r))})
}

// docOwner returns the account that owns documents for this request: the
// session user, or the API key's owner, or "" (the shared namespace used when
// authentication is disabled). Documents are visible only to their owner.
func (s *Server) docOwner(r *http.Request) string {
	if id := userIDFromContext(r.Context()); id != "" {
		return id
	}
	if s.account != nil {
		if key := apiKeyFromContext(r.Context()); key != "" {
			if id, err := s.account.UserForKey(r.Context(), key); err == nil {
				return id
			}
		}
	}
	return ""
}

// documentResponse augments the stored IR document with its canonical
// projection (schema version + flat elements, relationships, assets), so a GET
// returns the canonical shape without dropping the block-level fields existing
// consumers rely on. Chunks stay on the dedicated /chunks endpoint.
type documentResponse struct {
	SchemaVersion string `json:"schema_version,omitempty"`
	*ir.Document
	Elements      []*canonical.Element     `json:"elements,omitempty"`
	Relationships []canonical.Relationship `json:"relationships,omitempty"`
	Assets        []*canonical.Asset       `json:"assets,omitempty"`
}

func (s *Server) handleGetDocument(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	strip := r.URL.Query().Get("image_data") == "omit"
	if strip {
		doc = doc.StripImageData() // copy - the stored document is untouched
	}
	cdoc := canonical.Assemble(doc)
	resp := documentResponse{
		SchemaVersion: cdoc.SchemaVersion,
		Document:      doc,
		Elements:      cdoc.Elements,
		Relationships: cdoc.Relationships,
		Assets:        cdoc.Assets,
	}
	if strip {
		for _, a := range resp.Assets {
			a.Data = nil
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	s.store.Delete(s.docOwner(r), r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// handleExportDocument re-renders a stored document: GET
// /v1/documents/{id}/export?format=markdown|text|html|json.
func (s *Server) handleExportDocument(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	format := r.URL.Query().Get("format")
	exp, okf := s.exporters[format]
	if !okf {
		writeError(w, badRequestf("unknown export format %q (available: json, markdown, text, html, csv)", format))
		return
	}
	w.Header().Set("Content-Type", exp.ContentType())
	if err := exp.Export(doc, w); err != nil {
		s.log.Error("export failed", "format", format, "error", err)
	}
}

// handleChunkDocument chunks a stored document: GET
// /v1/documents/{id}/chunks?max_chars=&overlap=.
func (s *Server) handleChunkDocument(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	writeChunks(w, doc, chunkOptions(r))
}

// handlePageImage serves one page of a stored document as an image:
// GET /v1/documents/{id}/pages/{page}/image?scale=2. Scans return the
// original raster; born-digital pages are rendered on demand.
func (s *Server) handlePageImage(w http.ResponseWriter, r *http.Request) {
	doc, ok := s.storedDoc(w, r)
	if !ok {
		return
	}
	pageNum, err := strconv.Atoi(r.PathValue("page"))
	if err != nil || pageNum < 1 || pageNum > len(doc.Pages) {
		writeError(w, &apiError{status: http.StatusNotFound,
			message: fmt.Sprintf("page %q not found (document has %d pages)", r.PathValue("page"), len(doc.Pages))})
		return
	}
	opts := render.Options{Fonts: doc.Fonts}
	if v, err := strconv.ParseFloat(r.URL.Query().Get("scale"), 64); err == nil {
		opts.Scale = v
	}
	data, mime, err := render.Page(doc.Pages[pageNum-1], opts).Encode()
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", mime)
	_, _ = w.Write(data)
}

// storedDoc fetches the {id} path document, writing the error response on
// failure.
func (s *Server) storedDoc(w http.ResponseWriter, r *http.Request) (*ir.Document, bool) {
	doc, err := s.store.Get(s.docOwner(r), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, &apiError{status: http.StatusNotFound, message: "document not found"})
		} else {
			writeError(w, err)
		}
		return nil, false
	}
	return doc, true
}

func chunkOptions(r *http.Request) chunk.Options {
	opts := chunk.Options{}
	if v, err := strconv.Atoi(r.URL.Query().Get("max_chars")); err == nil {
		opts.MaxChars = v
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("overlap")); err == nil {
		opts.Overlap = v
	}
	return opts
}

func writeChunks(w http.ResponseWriter, doc *ir.Document, opts chunk.Options) {
	chunks := chunk.Split(doc, opts)
	if chunks == nil {
		chunks = []chunk.Chunk{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"document_id": doc.ID,
		"count":       len(chunks),
		"chunks":      chunks,
	})
}
