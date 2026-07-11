package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/vlm"
)

func candidateResponse(text string) map[string]any {
	return map[string]any{
		"candidates": []map[string]any{{
			"content": map[string]any{
				"parts": []map[string]any{{"text": text}},
			},
			"finishReason": "STOP",
		}},
	}
}

func TestParseInline(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, ":generateContent") &&
			!strings.HasSuffix(r.URL.Path, "generateContent") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("missing api key header")
		}
		json.NewDecoder(r.Body).Decode(&gotBody)
		json.NewEncoder(w).Encode(candidateResponse(
			"# Page One\n\nHello **world**.\n" + pageBreak + "\nSecond page text.\n" + pageBreak))
	}))
	defer srv.Close()

	e, err := New(Config{APIKey: "test-key", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := e.Parse(context.Background(), vlm.Request{
		Data: []byte("%PDF-1.4 fake"), Format: ir.FormatPDF, MIME: "application/pdf",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Pages) != 2 {
		t.Fatalf("pages: %d", len(doc.Pages))
	}
	if doc.Pages[0].Blocks[0].Type != ir.Heading || doc.Pages[0].Blocks[0].Text != "Page One" {
		t.Errorf("page 1 heading: %+v", doc.Pages[0].Blocks[0])
	}
	if doc.Pages[1].Blocks[0].Text != "Second page text." {
		t.Errorf("page 2: %+v", doc.Pages[1].Blocks[0])
	}
	// The request must carry the document inline plus the prompt.
	contents := gotBody["contents"].([]any)
	parts := contents[0].(map[string]any)["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("parts: %d", len(parts))
	}
	if _, ok := parts[0].(map[string]any)["inline_data"]; !ok {
		t.Error("first part is not inline_data")
	}
}

func TestParseAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"message":"quota exceeded","status":"RESOURCE_EXHAUSTED"}}`))
	}))
	defer srv.Close()

	e, _ := New(Config{APIKey: "k", BaseURL: srv.URL})
	_, err := e.Parse(context.Background(), vlm.Request{Data: []byte("x"), Format: ir.FormatPDF, MIME: "application/pdf"})
	var re *vlm.RemoteError
	if !errors.As(err, &re) {
		t.Fatalf("expected RemoteError, got %v", err)
	}
	if !strings.Contains(err.Error(), "quota exceeded") {
		t.Errorf("error should carry API message: %v", err)
	}
}

func TestUploadFile(t *testing.T) {
	const uploadPath = "/fake-upload-session"
	mux := http.NewServeMux()
	var uploaded []byte
	mux.HandleFunc("/upload/v1beta/files", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Upload-Command") != "start" {
			t.Errorf("expected start command")
		}
		w.Header().Set("X-Goog-Upload-URL", "http://"+r.Host+uploadPath)
	})
	mux.HandleFunc(uploadPath, func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 8)
		n, _ := r.Body.Read(b)
		uploaded = b[:n]
		json.NewEncoder(w).Encode(map[string]any{"file": map[string]any{
			"name": "files/abc", "uri": "https://files/abc", "state": "PROCESSING",
		}})
	})
	mux.HandleFunc("/v1beta/files/abc", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"state": "ACTIVE", "uri": "https://files/abc"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	e, _ := New(Config{APIKey: "k", BaseURL: srv.URL})
	uri, err := e.uploadFile(context.Background(), []byte("PDFDATA"), "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	if uri != "https://files/abc" {
		t.Errorf("uri: %s", uri)
	}
	if string(uploaded) != "PDFDATA" {
		t.Errorf("uploaded bytes: %q", uploaded)
	}
}

// A MAX_TOKENS stop must trigger continuation turns that get stitched into
// one transcription.
func TestParseContinuation(t *testing.T) {
	call := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		var body struct {
			Contents []any `json:"contents"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if call == 1 {
			resp := candidateResponse("# Long Document\n\nFirst half of ")
			resp["candidates"].([]map[string]any)[0]["finishReason"] = "MAX_TOKENS"
			json.NewEncoder(w).Encode(resp)
			return
		}
		// The follow-up must carry the conversation: doc turn, model turn,
		// continue turn.
		if len(body.Contents) != 3 {
			t.Errorf("continuation request has %d content turns, want 3", len(body.Contents))
		}
		json.NewEncoder(w).Encode(candidateResponse("the text.\n" + pageBreak))
	}))
	defer srv.Close()

	e, _ := New(Config{APIKey: "k", BaseURL: srv.URL})
	doc, err := e.Parse(context.Background(), vlm.Request{Data: []byte("x"), Format: ir.FormatPDF, MIME: "application/pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if call != 2 {
		t.Fatalf("expected 2 API calls, got %d", call)
	}
	if got := doc.Pages[0].Blocks[1].Text; got != "First half of the text." {
		t.Errorf("stitched paragraph: %q", got)
	}
	if _, truncated := doc.Metadata.Custom["vlm_truncated"]; truncated {
		t.Error("completed transcription wrongly flagged truncated")
	}
}

// Transient API failures (5xx) must be retried.
func TestGenerateRetriesTransientErrors(t *testing.T) {
	old := retrySchedule
	retrySchedule = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { retrySchedule = old }()

	call := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		if call == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(candidateResponse("recovered content\n" + pageBreak))
	}))
	defer srv.Close()

	e, _ := New(Config{APIKey: "k", BaseURL: srv.URL})
	doc, err := e.Parse(context.Background(), vlm.Request{Data: []byte("x"), Format: ir.FormatPDF, MIME: "application/pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if call != 2 {
		t.Fatalf("expected retry (2 calls), got %d", call)
	}
	if doc.Pages[0].Blocks[0].Text != "recovered content" {
		t.Errorf("content: %+v", doc.Pages[0].Blocks[0])
	}
}

// Client errors (4xx other than 429) must NOT be retried.
func TestGenerateDoesNotRetryBadKey(t *testing.T) {
	call := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call++
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"API key not valid"}}`))
	}))
	defer srv.Close()

	e, _ := New(Config{APIKey: "bad", BaseURL: srv.URL})
	_, err := e.Parse(context.Background(), vlm.Request{Data: []byte("x"), Format: ir.FormatPDF, MIME: "application/pdf"})
	if err == nil || call != 1 {
		t.Fatalf("expected single failing call, got err=%v calls=%d", err, call)
	}
}

func TestStripWrappingFence(t *testing.T) {
	in := "```markdown\n# Hi\n\ntext\n```"
	if got := stripWrappingFence(in); got != "# Hi\n\ntext\n" {
		t.Errorf("unwrapped: %q", got)
	}
	plain := "# Hi\n\n```go\ncode\n```\n\nmore"
	if got := stripWrappingFence(plain); got != plain {
		t.Errorf("non-wrapping fence must be untouched: %q", got)
	}
}

func TestSplitPagesWithoutMarker(t *testing.T) {
	pages := splitPages("just one page of text, marker ignored")
	if len(pages) != 1 {
		t.Fatalf("pages: %d", len(pages))
	}
}

func TestSupports(t *testing.T) {
	e, _ := New(Config{APIKey: "k"})
	if !e.Supports(ir.FormatPDF) || !e.Supports(ir.FormatImage) {
		t.Error("must support pdf and image")
	}
	if e.Supports(ir.FormatDOCX) {
		t.Error("docx is not a visual format for gemini")
	}
}
