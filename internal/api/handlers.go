package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"

	"cognita/internal/apikey"
	"cognita/internal/canonical"
	"cognita/internal/chunk"
	"cognita/internal/detector"
	"cognita/internal/document"
	"cognita/internal/ir"
	"cognita/internal/ocr"
	"cognita/internal/parser"
	"cognita/internal/render"
	"cognita/internal/vlm"
	"cognita/web"
)

// langSpec validates an OCR language override against the Tesseract spec:
// language codes (with optional script/ prefix) joined by '+'.
var langSpec = regexp.MustCompile(`^[A-Za-z0-9_/-]+(\+[A-Za-z0-9_/-]+)*$`)

// requestLanguages reads and validates the optional OCR language override from
// the "languages" (or "language") query or form field. Commas are accepted in
// place of '+'. An empty value means "use the server default".
func requestLanguages(r *http.Request) (string, error) {
	v := r.URL.Query().Get("languages")
	if v == "" {
		v = r.URL.Query().Get("language")
	}
	if v == "" {
		v = r.FormValue("languages")
	}
	if v == "" {
		v = r.FormValue("language")
	}
	v = strings.ReplaceAll(strings.TrimSpace(v), ",", "+")
	if v == "" {
		return "", nil
	}
	if len(v) > 64 || !langSpec.MatchString(v) {
		return "", badRequestf("invalid languages %q (expected e.g. \"tha\" or \"tha+eng\")", v)
	}
	return v, nil
}

// requestMode reads the optional parse mode from the "mode" (or
// "parse_mode") query or form field: "code" (default) or "vlm".
func requestMode(r *http.Request) (string, error) {
	v := r.URL.Query().Get("mode")
	if v == "" {
		v = r.URL.Query().Get("parse_mode")
	}
	if v == "" {
		v = r.FormValue("mode")
	}
	if v == "" {
		v = r.FormValue("parse_mode")
	}
	switch v = strings.ToLower(strings.TrimSpace(v)); v {
	case "", document.ModeCode, document.ModeVLM, document.ModeAuto:
		return v, nil
	default:
		return "", badRequestf("invalid mode %q (expected \"code\", \"vlm\" or \"auto\")", v)
	}
}

// requestInstructions reads the optional VLM prompt addendum from the
// "instructions" (or "parsing_instruction") query or form field.
func requestInstructions(r *http.Request) (string, error) {
	v := r.URL.Query().Get("instructions")
	if v == "" {
		v = r.URL.Query().Get("parsing_instruction")
	}
	if v == "" {
		v = r.FormValue("instructions")
	}
	if v == "" {
		v = r.FormValue("parsing_instruction")
	}
	v = strings.TrimSpace(v)
	if len(v) > 4000 {
		return "", badRequestf("instructions too long (%d chars, max 4000)", len(v))
	}
	return v, nil
}

// parseOptions assembles the ProcessOptions for an upload-parsing request
// from its mode, language and instructions fields.
func parseOptions(r *http.Request, langs string) (document.ProcessOptions, error) {
	mode, err := requestMode(r)
	if err != nil {
		return document.ProcessOptions{}, err
	}
	instructions, err := requestInstructions(r)
	if err != nil {
		return document.ProcessOptions{}, err
	}
	return document.ProcessOptions{Mode: mode, LanguageHint: langs, Instructions: instructions}, nil
}

// recordUsage bumps the caller's daily rate-limit counter (per API key for
// programmatic callers, per user for the console). Call once per successful,
// quota-consuming parse. Best-effort: a counter error never fails the request.
func (s *Server) recordUsage(r *http.Request) {
	s.recordUsageFor(apiKeyFromContext(r.Context()), userIDFromContext(r.Context()))
}

func (s *Server) recordUsageFor(apiKey, userID string) {
	if s.account == nil || (apiKey == "" && userID == "") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.account.RecordUsage(ctx, apiKey, userID); err != nil {
		s.log.Error("recording usage", "error", err)
	}
}

// recordParse writes a best-effort per-key parse audit event. It runs off the
// request path and never affects the response.
func (s *Server) recordParse(r *http.Request, doc *ir.Document, filename, langs string, size int, start time.Time) {
	s.recordParseFor(apiKeyFromContext(r.Context()), userIDFromContext(r.Context()), doc, filename, langs, size, start)
}

// recordParseFor is the identity-explicit form of recordParse, used off the
// request path (e.g. by async job workers) where there is no *http.Request.
func (s *Server) recordParseFor(key, userID string, doc *ir.Document, filename, langs string, size int, start time.Time) {
	if s.recorder == nil {
		return
	}
	if key == "" && userID == "" {
		return
	}
	effLangs := langs
	if effLangs == "" {
		effLangs = s.ocrLanguages
	}
	engine, _ := doc.Metadata.Custom["ocr_engine"].(string)
	mode, _ := doc.Metadata.Custom["parse_mode"].(string)
	ev := apikey.ParseEvent{
		Key:        key,
		UserID:     userID,
		Filename:   filename,
		Format:     string(doc.SourceFormat),
		SizeBytes:  size,
		Pages:      len(doc.Pages),
		OCREngine:  engine,
		Mode:       mode,
		Languages:  effLangs,
		DocumentID: doc.ID,
		DurationMS: time.Since(start).Milliseconds(),
		At:         time.Now().UTC(),
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.recorder.RecordParse(ctx, ev); err != nil {
			s.log.Error("recording parse event", "error", err)
		}
	}()
}

// parseResponse is the body of POST /v1/parse.
type parseResponse struct {
	// SchemaVersion is the canonical output schema version.
	SchemaVersion string       `json:"schema_version,omitempty"`
	Document      *ir.Document `json:"document,omitempty"`
	Metadata      *ir.Metadata `json:"metadata,omitempty"`
	// Elements/Relationships/Assets are the canonical projection: a flat,
	// typed, grounded element model (sections, tables, figures, ...), explicit
	// relationships, and deduplicated binary assets. Derived from Document.
	Elements      []*canonical.Element     `json:"elements,omitempty"`
	Relationships []canonical.Relationship `json:"relationships,omitempty"`
	Assets        []*canonical.Asset       `json:"assets,omitempty"`
	// Chunks are the retrieval projection, derived from the same canonical IR.
	Chunks   []chunk.Chunk `json:"chunks,omitempty"`
	Markdown string        `json:"markdown,omitempty"`
	Text     string        `json:"text,omitempty"`
	// PageImages holds one actual raster per page: the original scan for
	// scanned/image sources, a rendered preview for born-digital pages.
	PageImages []pageImage `json:"page_images,omitempty"`
}

// pageImage is one page's raster in a parse response (Data is base64 in
// JSON).
type pageImage struct {
	Page   int    `json:"page"`
	MIME   string `json:"mime"`
	Data   []byte `json:"data"`
	Source string `json:"source"` // "original" (scan) or "rendered"
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleConsole serves the embedded browser test console.
func (s *Server) handleConsole(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(web.Index)
}

// handleLogo serves the embedded logo (console favicon and header mark).
func (s *Server) handleLogo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(web.Logo)
}

// handleLanguages reports the OCR languages installed on the server and the
// server's default set, so clients can present a language picker.
func (s *Server) handleLanguages(w http.ResponseWriter, _ *http.Request) {
	langs := s.ocrAvailable
	if langs == nil {
		langs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"languages": langs,
		"default":   s.ocrLanguages,
	})
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	vlmInfo := map[string]any{"enabled": false}
	if e := s.manager.VLM(); e != nil {
		vlmInfo = map[string]any{
			"enabled":  true,
			"provider": e.Name(),
			"model":    e.Model(),
			"formats":  []string{"pdf", "image"},
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":    "cognita",
		"version": s.version,
		"formats": parser.Formats(),
		"modes":   parseModes(s.manager.VLM() != nil),
		"vlm":     vlmInfo,
	})
}

func parseModes(vlmEnabled bool) []string {
	if vlmEnabled {
		return []string{document.ModeCode, document.ModeVLM, document.ModeAuto}
	}
	return []string{document.ModeCode}
}

// handleParse accepts a document via multipart/form-data (field "file") or
// as a raw request body, parses it into IR and returns the requested
// renderings. The optional "include" parameter (query or form field) is a
// comma-separated subset of "document,markdown,text,metadata"; default all.
func (s *Server) handleParse(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	data, filename, include, err := s.readDocument(r)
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

	// Content-addressed cache: an identical document parsed with the same
	// options returns instantly, without consuming compute or the daily
	// quota (the code pipeline is deterministic).
	doc, cacheHit := s.manager.Cached(data, popts)
	if cacheHit {
		w.Header().Set("X-Cache", "HIT")
		if s.metrics != nil {
			s.metrics.parseCache.Inc("hit")
		}
	} else {
		w.Header().Set("X-Cache", "MISS")
		if s.metrics != nil {
			s.metrics.parseCache.Inc("miss")
		}
		// Per-user daily parse limit, checked before the expensive parse.
		if !s.enforceDailyLimit(w, r) {
			return
		}
		var perr error
		doc, perr = s.manager.ProcessWith(ocr.WithLanguages(r.Context(), langs), data, popts)
		if perr != nil {
			writeError(w, perr)
			return
		}
		if s.metrics != nil {
			mode, _ := doc.Metadata.Custom["parse_mode"].(string)
			if mode == "" {
				mode = document.ModeCode
			}
			s.metrics.parseSeconds.Observe(time.Since(start).Seconds(), string(doc.SourceFormat), mode)
		}
		s.recordParse(r, doc, filename, langs, len(data), start)
		s.recordUsage(r)
	}

	resp, err := s.buildParseResponse(doc, include, r.URL.Query().Get("image_data") == "omit")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// buildParseResponse assembles the parse response body for a document from the
// requested include-set. stripImageData drops embedded binary payloads from
// the returned IR (page images and exporters still see the full document).
func (s *Server) buildParseResponse(doc *ir.Document, include map[string]bool, stripImageData bool) (parseResponse, error) {
	resp := parseResponse{}
	if include["document"] {
		resp.Document = doc
		if stripImageData {
			resp.Document = doc.StripImageData()
		}
	}
	if include["metadata"] {
		resp.Metadata = &doc.Metadata
	}
	// Canonical projection (elements/relationships/assets) and the chunk
	// projection both derive from a single assembly of the document.
	if include["canonical"] || include["chunks"] {
		cdoc := canonical.Assemble(doc)
		if include["canonical"] {
			resp.SchemaVersion = cdoc.SchemaVersion
			resp.Elements = cdoc.Elements
			resp.Relationships = cdoc.Relationships
			resp.Assets = cdoc.Assets
			if stripImageData {
				for _, a := range resp.Assets {
					a.Data = nil
				}
			}
		}
		if include["chunks"] {
			resp.Chunks = chunk.SplitCanonical(cdoc, chunk.Options{})
		}
	}
	if include["markdown"] {
		var buf bytes.Buffer
		if err := s.exporters["markdown"].Export(doc, &buf); err != nil {
			return parseResponse{}, err
		}
		resp.Markdown = buf.String()
	}
	if include["text"] {
		var buf bytes.Buffer
		if err := s.exporters["text"].Export(doc, &buf); err != nil {
			return parseResponse{}, err
		}
		resp.Text = buf.String()
	}
	if include["page_images"] {
		for _, page := range doc.Pages {
			source := "rendered"
			if page.Preview != nil && len(page.Preview.Data) > 0 {
				source = "original"
			}
			data, mime, err := render.Page(page, render.Options{Fonts: doc.Fonts}).Encode()
			if err != nil {
				s.log.Error("page render failed", "page", page.Number, "error", err)
				continue
			}
			resp.PageImages = append(resp.PageImages, pageImage{
				Page: page.Number, MIME: mime, Data: data, Source: source,
			})
		}
	}
	return resp, nil
}

// handleExport re-renders a previously produced IR document (sent as the
// JSON request body) into the format given by the "format" query parameter.
// It exists so clients can keep only the IR and derive other views later.
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	exp, ok := s.exporters[format]
	if !ok {
		writeError(w, badRequestf("unknown export format %q (available: json, markdown, text, html, csv)", format))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxUpload))
	if err != nil {
		writeError(w, err)
		return
	}
	var doc ir.Document
	if err := json.Unmarshal(body, &doc); err != nil {
		writeError(w, badRequestf("invalid IR document JSON: %v", err))
		return
	}
	w.Header().Set("Content-Type", exp.ContentType())
	if err := exp.Export(&doc, w); err != nil {
		s.log.Error("export failed", "format", format, "error", err)
	}
}

// readDocument extracts the uploaded file bytes, the original filename (if
// any) and the include-set from the request. Multipart uploads use the
// "file" field (or the first file field present); any other content type
// is treated as a raw body upload.
func (s *Server) readDocument(r *http.Request) ([]byte, string, map[string]bool, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, s.maxUpload)
	include := includeSet(r.URL.Query().Get("include"))

	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "multipart/form-data" {
		if err := r.ParseMultipartForm(s.maxUpload); err != nil {
			return nil, "", nil, wrapBodyErr(err)
		}
		if v := r.FormValue("include"); v != "" {
			include = includeSet(v)
		}
		filename := ""
		file, header, err := r.FormFile("file")
		if err == nil {
			filename = header.Filename
		} else {
			// Fall back to the first uploaded file under any field name.
			for _, fhs := range r.MultipartForm.File {
				if len(fhs) > 0 {
					f, err := fhs[0].Open()
					if err != nil {
						return nil, "", nil, err
					}
					file = f
					filename = fhs[0].Filename
					break
				}
			}
			if file == nil {
				return nil, "", nil, badRequestf(`multipart request has no file part (expected field "file")`)
			}
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			return nil, "", nil, wrapBodyErr(err)
		}
		return data, filename, include, nil
	}

	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", nil, wrapBodyErr(err)
	}
	if len(data) == 0 {
		return nil, "", nil, badRequestf("empty request body")
	}
	return data, "", include, nil
}

func includeSet(v string) map[string]bool {
	if strings.TrimSpace(v) == "" {
		return map[string]bool{
			"document": true, "markdown": true, "text": true,
			"metadata": true, "page_images": true,
			"canonical": true, "chunks": true,
		}
	}
	out := map[string]bool{}
	for _, part := range strings.Split(v, ",") {
		out[strings.TrimSpace(strings.ToLower(part))] = true
	}
	return out
}

// apiError carries an HTTP status with a message.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

func badRequestf(format string, args ...any) error {
	return &apiError{status: http.StatusBadRequest, message: strings.TrimSpace(sprintf(format, args...))}
}

func wrapBodyErr(err error) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return &apiError{status: http.StatusRequestEntityTooLarge, message: "uploaded document exceeds the size limit"}
	}
	return &apiError{status: http.StatusBadRequest, message: "reading request body: " + err.Error()}
}

func statusFor(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status
	}
	if errors.Is(err, detector.ErrUnknownFormat) {
		return http.StatusUnsupportedMediaType
	}
	// VLM mode requested but not configured on this server.
	if errors.Is(err, vlm.ErrUnavailable) {
		return http.StatusBadRequest
	}
	// The remote vision API failed; that's an upstream problem, not ours.
	var re *vlm.RemoteError
	if errors.As(err, &re) {
		return http.StatusBadGateway
	}
	// Parse failures are the client's document, not our bug.
	if strings.Contains(err.Error(), "parsing") {
		return http.StatusUnprocessableEntity
	}
	return http.StatusInternalServerError
}
