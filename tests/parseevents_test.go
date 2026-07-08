package tests

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"context"

	"github.com/cognita/cognita/internal/api"
	"github.com/cognita/cognita/internal/apikey"
	"github.com/cognita/cognita/internal/document"
)

// fakeRecorder captures parse events in memory for assertions.
type fakeRecorder struct {
	mu     sync.Mutex
	events []apikey.ParseEvent
}

func (r *fakeRecorder) RecordParse(_ context.Context, ev apikey.ParseEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	return nil
}

func (r *fakeRecorder) snapshot() []apikey.ParseEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]apikey.ParseEvent(nil), r.events...)
}

// tinyHTML is a minimal document the parser handles without OCR, so the test
// needs no Tesseract binary.
var tinyHTML = []byte("<html><body><h1>Hello</h1><p>world</p></body></html>")

func multipartBody(t *testing.T, field, filename string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func TestParseEventRecordedPerKey(t *testing.T) {
	rec := &fakeRecorder{}
	srv := api.NewServer(document.NewManager(), api.Options{
		Version:       "test",
		KeyValidator:  fakeValidator{keys: map[string]bool{"good-key": true}},
		ParseRecorder: rec,
		OCRLanguages:  "eng",
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body, ctype := multipartBody(t, "file", "greeting.html", tinyHTML)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/parse", body)
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("X-API-Key", "good-key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("parse status = %d, want 200", resp.StatusCode)
	}

	// Recording runs off the request path; poll briefly.
	var events []apikey.ParseEvent
	for i := 0; i < 50; i++ {
		if events = rec.snapshot(); len(events) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(events) != 1 {
		t.Fatalf("recorded %d events, want 1", len(events))
	}
	ev := events[0]
	if ev.Key != "good-key" {
		t.Errorf("event key = %q, want good-key", ev.Key)
	}
	if ev.Filename != "greeting.html" {
		t.Errorf("event filename = %q, want greeting.html", ev.Filename)
	}
	if ev.Format != "html" {
		t.Errorf("event format = %q, want html", ev.Format)
	}
	if ev.Pages != 1 {
		t.Errorf("event pages = %d, want 1", ev.Pages)
	}
	if ev.Languages != "eng" {
		t.Errorf("event languages = %q, want eng (server default)", ev.Languages)
	}
	if ev.SizeBytes != len(tinyHTML) {
		t.Errorf("event size = %d, want %d", ev.SizeBytes, len(tinyHTML))
	}
	if ev.DocumentID == "" {
		t.Error("event document id is empty")
	}
}

func TestParseEventLanguageOverrideRecorded(t *testing.T) {
	rec := &fakeRecorder{}
	srv := api.NewServer(document.NewManager(), api.Options{
		Version:       "test",
		KeyValidator:  fakeValidator{keys: map[string]bool{"good-key": true}},
		ParseRecorder: rec,
		OCRLanguages:  "eng",
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body, ctype := multipartBody(t, "file", "doc.html", tinyHTML)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/parse?language=tha%2Beng", body)
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("X-API-Key", "good-key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	var events []apikey.ParseEvent
	for i := 0; i < 50; i++ {
		if events = rec.snapshot(); len(events) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(events) != 1 {
		t.Fatalf("recorded %d events, want 1", len(events))
	}
	if events[0].Languages != "tha+eng" {
		t.Errorf("event languages = %q, want tha+eng (override)", events[0].Languages)
	}
}

func TestParseRejectsInvalidLanguage(t *testing.T) {
	srv := api.NewServer(document.NewManager(), api.Options{Version: "test"})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body, ctype := multipartBody(t, "file", "doc.html", tinyHTML)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/parse?language=tha%3Brm+-rf", body)
	req.Header.Set("Content-Type", ctype)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid language status = %d, want 400", resp.StatusCode)
	}
}
