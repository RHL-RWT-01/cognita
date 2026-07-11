// Package gemini implements the vlm.Engine interface on top of the Google
// Gemini API (generativelanguage.googleapis.com).
//
// Gemini consumes PDFs and images natively - every page is processed
// visually - so no local rasterization is needed. Small files travel inline
// (base64 in the generateContent request); files above the inline limit go
// through the resumable File API first. The model is prompted to transcribe
// the document page by page into GitHub-flavored Markdown separated by an
// explicit page-break marker, which the vlm package converts back into IR.
package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/vlm"
)

// pageBreak is the marker the model is instructed to emit between pages.
// It must be distinctive enough never to occur in real documents.
const pageBreak = "<<<COGNITA:PAGE>>>"

// inlineLimit is the maximum payload sent as inline base64. The API caps
// whole requests at 20 MB; base64 inflates by 4/3, so 14 MB of raw bytes
// keeps the request comfortably under the cap.
const inlineLimit = 14 << 20

// Config configures the Gemini engine.
type Config struct {
	// APIKey is the Google AI Studio API key (required).
	APIKey string
	// Model is the model id (default "gemini-2.5-flash").
	Model string
	// BaseURL overrides the API endpoint (tests). Default is the public API.
	BaseURL string
	// Timeout bounds one whole Parse call including uploads (default 4 min).
	Timeout time.Duration
	// HTTPClient overrides the transport (tests). Default http.DefaultClient
	// with Timeout applied per request context.
	HTTPClient *http.Client
}

// Engine is a Gemini-backed vlm.Engine.
type Engine struct {
	cfg Config
}

// New returns a Gemini engine.
func New(cfg Config) (*Engine, error) {
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("gemini: missing API key")
	}
	if cfg.Model == "" {
		cfg.Model = "gemini-2.5-flash"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://generativelanguage.googleapis.com"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 4 * time.Minute
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	return &Engine{cfg: cfg}, nil
}

func (e *Engine) Name() string  { return "gemini" }
func (e *Engine) Model() string { return e.cfg.Model }

// Supports reports the formats Gemini accepts as visual documents.
func (e *Engine) Supports(f ir.Format) bool {
	return f == ir.FormatPDF || f == ir.FormatImage
}

// transcribePrompt instructs the model to act as a page-by-page
// transcription engine. The rules mirror what vlm.BlocksFromMarkdown can
// convert back into IR.
const transcribePrompt = `You are a precise document transcription engine. Convert the attached document into clean GitHub-Flavored Markdown, preserving reading order, structure and ALL textual content.

Rules:
- Transcribe every page in order. After each page's content (including the last page) output a line containing exactly: ` + pageBreak + `
- Use #/##/### headings that mirror the document's visual heading hierarchy.
- Reproduce tables as GFM pipe tables (| cell | cell |) with a header separator row; flatten multi-line cells with spaces. Keep every row and column, including merged and empty cells.
- Preserve bullet and numbered lists, using 4-space indentation for nesting.
- Use **bold** and *italic* where the document visibly uses them.
- For multi-column layouts, transcribe column by column in natural reading order (finish the left column before starting the right).
- For every figure, chart, diagram or photo, output a line: ![concise description of the visual, including key data points of charts](#)
- Render form checkboxes as ☐ (unchecked) or ☑ (checked); transcribe filled-in form fields as "label: value".
- Transcribe headers, footers, page numbers and footnotes as plain lines where they appear.
- Render mathematical formulas in LaTeX between $ delimiters.
- Transcribe rotated or vertical text where it logically belongs on the page.
- Reconstruct hyphenated line-break words. Do not invent content that is not in the document; transcribe illegible text as [illegible].
- Output ONLY the transcription. No commentary, no code fence around the output.`

// continuePrompt asks the model to resume after a max-token cutoff.
const continuePrompt = `Continue the transcription from exactly where the previous message stopped. Do not repeat any content already transcribed, do not add commentary, keep following all the original rules including the ` + pageBreak + ` page markers.`

// maxContinuations bounds how many follow-up turns are issued when the
// model runs out of output tokens mid-document.
const maxContinuations = 4

// Parse implements vlm.Engine.
func (e *Engine) Parse(ctx context.Context, req vlm.Request) (*ir.Document, error) {
	ctx, cancel := context.WithTimeout(ctx, e.cfg.Timeout)
	defer cancel()

	filePart, err := e.filePart(ctx, req)
	if err != nil {
		return nil, err
	}
	prompt := transcribePrompt
	if req.LanguageHint != "" {
		prompt += "\n- Document language hint (ISO 639 codes): " + req.LanguageHint
	}
	if req.Instructions != "" {
		prompt += "\n\nAdditional instructions from the user (follow them as long as they do not conflict with the rules above, especially the page markers):\n" + req.Instructions
	}

	text, truncated, err := e.generate(ctx, filePart, prompt)
	if err != nil {
		return nil, err
	}
	pages := splitPages(text)
	if len(pages) == 0 {
		return nil, &vlm.RemoteError{Err: fmt.Errorf("gemini: model returned an empty transcription")}
	}
	doc := vlm.PagesToIR(pages)
	if truncated {
		// The output budget ran out even after continuations; flag it so
		// clients know the tail of the document may be missing.
		doc.Metadata.Custom = map[string]any{"vlm_truncated": true}
	}
	return doc, nil
}

// part is one entry of a generateContent "parts" array.
type part struct {
	Text       string      `json:"text,omitempty"`
	InlineData *inlineData `json:"inline_data,omitempty"`
	FileData   *fileData   `json:"file_data,omitempty"`
}

type inlineData struct {
	MIMEType string `json:"mime_type"`
	Data     string `json:"data"`
}

type fileData struct {
	MIMEType string `json:"mime_type"`
	FileURI  string `json:"file_uri"`
}

// filePart chooses inline vs File API delivery for the document bytes.
func (e *Engine) filePart(ctx context.Context, req vlm.Request) (part, error) {
	if len(req.Data) <= inlineLimit {
		return part{InlineData: &inlineData{
			MIMEType: req.MIME,
			Data:     base64.StdEncoding.EncodeToString(req.Data),
		}}, nil
	}
	uri, err := e.uploadFile(ctx, req.Data, req.MIME)
	if err != nil {
		return part{}, err
	}
	return part{FileData: &fileData{MIMEType: req.MIME, FileURI: uri}}, nil
}

// generate calls models/{model}:generateContent, following up with
// continuation turns while the model stops on its output-token budget.
// It returns the stitched text and whether it is still truncated after
// exhausting the continuation budget.
func (e *Engine) generate(ctx context.Context, doc part, prompt string) (string, bool, error) {
	url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", e.cfg.BaseURL, e.cfg.Model)
	contents := []map[string]any{{
		"role":  "user",
		"parts": []part{doc, {Text: prompt}},
	}}

	var sb strings.Builder
	for turn := 0; ; turn++ {
		body := map[string]any{
			"contents": contents,
			"generationConfig": map[string]any{
				"temperature":     0,
				"maxOutputTokens": 65536,
			},
		}
		var resp struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
				FinishReason string `json:"finishReason"`
			} `json:"candidates"`
		}
		if err := e.postJSON(ctx, url, body, &resp); err != nil {
			return "", false, err
		}
		if len(resp.Candidates) == 0 {
			return "", false, &vlm.RemoteError{Err: fmt.Errorf("gemini: response has no candidates")}
		}
		cand := resp.Candidates[0]
		var chunk strings.Builder
		for _, p := range cand.Content.Parts {
			chunk.WriteString(p.Text)
		}
		sb.WriteString(chunk.String())

		if cand.FinishReason != "MAX_TOKENS" {
			return sb.String(), false, nil
		}
		if turn >= maxContinuations {
			return sb.String(), true, nil
		}
		// Extend the conversation: model turn so far, then ask to resume.
		contents = append(contents,
			map[string]any{"role": "model", "parts": []part{{Text: chunk.String()}}},
			map[string]any{"role": "user", "parts": []part{{Text: continuePrompt}}},
		)
	}
}

// uploadFile pushes large documents through the resumable File API and
// waits for the file to become ACTIVE. Returns the file URI.
func (e *Engine) uploadFile(ctx context.Context, data []byte, mime string) (string, error) {
	// Start a resumable upload session.
	startURL := e.cfg.BaseURL + "/upload/v1beta/files"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, startURL,
		strings.NewReader(`{"file":{"display_name":"cognita-upload"}}`))
	if err != nil {
		return "", err
	}
	req.Header.Set("x-goog-api-key", e.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Upload-Protocol", "resumable")
	req.Header.Set("X-Goog-Upload-Command", "start")
	req.Header.Set("X-Goog-Upload-Header-Content-Length", strconv.Itoa(len(data)))
	req.Header.Set("X-Goog-Upload-Header-Content-Type", mime)
	res, err := e.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", &vlm.RemoteError{Err: fmt.Errorf("gemini: starting upload: %w", err)}
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", &vlm.RemoteError{Err: fmt.Errorf("gemini: upload start failed with status %d", res.StatusCode)}
	}
	uploadURL := res.Header.Get("X-Goog-Upload-URL")
	if uploadURL == "" {
		return "", &vlm.RemoteError{Err: fmt.Errorf("gemini: upload start returned no upload URL")}
	}

	// Send the bytes in one shot and finalize.
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Goog-Upload-Command", "upload, finalize")
	req.Header.Set("X-Goog-Upload-Offset", "0")
	res, err = e.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", &vlm.RemoteError{Err: fmt.Errorf("gemini: uploading file: %w", err)}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", &vlm.RemoteError{Err: fmt.Errorf("gemini: upload failed with status %d", res.StatusCode)}
	}
	var fileResp struct {
		File struct {
			Name  string `json:"name"`
			URI   string `json:"uri"`
			State string `json:"state"`
		} `json:"file"`
	}
	if err := json.NewDecoder(res.Body).Decode(&fileResp); err != nil {
		return "", &vlm.RemoteError{Err: fmt.Errorf("gemini: decoding upload response: %w", err)}
	}

	// Wait for server-side processing (PDFs need a moment to activate).
	state, name, uri := fileResp.File.State, fileResp.File.Name, fileResp.File.URI
	for state == "PROCESSING" {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
		var f struct {
			State string `json:"state"`
			URI   string `json:"uri"`
		}
		if err := e.getJSON(ctx, e.cfg.BaseURL+"/v1beta/"+name, &f); err != nil {
			return "", err
		}
		state, uri = f.State, f.URI
	}
	if state != "ACTIVE" {
		return "", &vlm.RemoteError{Err: fmt.Errorf("gemini: uploaded file entered state %q", state)}
	}
	return uri, nil
}

// retrySchedule is the backoff before each retry of a transient API
// failure (429, 5xx, network error).
var retrySchedule = []time.Duration{time.Second, 3 * time.Second}

func (e *Engine) postJSON(ctx context.Context, url string, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt <= len(retrySchedule); attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retrySchedule[attempt-1]):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("x-goog-api-key", e.cfg.APIKey)
		req.Header.Set("Content-Type", "application/json")
		var retryable bool
		lastErr, retryable = e.doJSON(req, out)
		if lastErr == nil || !retryable {
			return lastErr
		}
	}
	return lastErr
}

func (e *Engine) getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-goog-api-key", e.cfg.APIKey)
	err, _ = e.doJSON(req, out)
	return err
}

// doJSON performs the request and decodes the JSON response. The second
// return reports whether the failure is transient and worth retrying.
func (e *Engine) doJSON(req *http.Request, out any) (error, bool) {
	res, err := e.cfg.HTTPClient.Do(req)
	if err != nil {
		return &vlm.RemoteError{Err: fmt.Errorf("gemini: %w", err)}, true
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return &vlm.RemoteError{Err: fmt.Errorf("gemini: reading response: %w", err)}, true
	}
	if res.StatusCode != http.StatusOK {
		retryable := res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
		return &vlm.RemoteError{Err: fmt.Errorf("gemini: API returned status %d: %s", res.StatusCode, apiErrorMessage(raw))}, retryable
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &vlm.RemoteError{Err: fmt.Errorf("gemini: decoding response: %w", err)}, false
	}
	return nil, false
}

// apiErrorMessage extracts the human-readable message from a Gemini error
// body, falling back to a truncated raw body.
func apiErrorMessage(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	s := strings.TrimSpace(string(raw))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// splitPages splits the model output at page-break markers and trims empty
// trailing segments (the marker also follows the final page).
func splitPages(text string) []string {
	text = stripWrappingFence(text)
	parts := strings.Split(text, pageBreak)
	var pages []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			pages = append(pages, p)
		}
	}
	// A model that ignored the marker still yields one page of content.
	return pages
}

// stripWrappingFence removes a single markdown code fence wrapped around
// the whole output, which some models add despite instructions.
func stripWrappingFence(text string) string {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "```") {
		return text
	}
	nl := strings.IndexByte(t, '\n')
	if nl < 0 || !strings.HasSuffix(t, "```") {
		return text
	}
	inner := strings.TrimSuffix(t[nl+1:], "```")
	// Only unwrap when the fence spans everything (no earlier closing fence).
	if strings.Contains(inner, "```") {
		return text
	}
	return inner
}
