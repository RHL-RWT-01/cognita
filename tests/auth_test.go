package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cognita/cognita/internal/api"
	"github.com/cognita/cognita/internal/document"
)

// fakeValidator authorizes a fixed set of keys, standing in for the MongoDB
// store so auth can be tested without a database.
type fakeValidator struct{ keys map[string]bool }

func (f fakeValidator) Valid(_ context.Context, key string) (bool, error) {
	return f.keys[key], nil
}

func newAuthedServer() *httptest.Server {
	s := api.NewServer(document.NewManager(), api.Options{
		Version:      "test",
		KeyValidator: fakeValidator{keys: map[string]bool{"good-key": true}},
	})
	return httptest.NewServer(s.Handler())
}

func get(t *testing.T, url, key string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if key != "" {
		req.Header.Set("X-API-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestAuthExemptRoutes(t *testing.T) {
	ts := newAuthedServer()
	defer ts.Close()

	if code := get(t, ts.URL+"/health", ""); code != http.StatusOK {
		t.Errorf("/health without key = %d, want 200", code)
	}
	if code := get(t, ts.URL+"/", ""); code != http.StatusOK {
		t.Errorf("/ console without key = %d, want 200", code)
	}
}

func TestAuthProtectedRoutes(t *testing.T) {
	ts := newAuthedServer()
	defer ts.Close()

	if code := get(t, ts.URL+"/version", ""); code != http.StatusUnauthorized {
		t.Errorf("/version without key = %d, want 401", code)
	}
	if code := get(t, ts.URL+"/version", "wrong-key"); code != http.StatusUnauthorized {
		t.Errorf("/version with bad key = %d, want 401", code)
	}
	if code := get(t, ts.URL+"/version", "good-key"); code != http.StatusOK {
		t.Errorf("/version with good key = %d, want 200", code)
	}
	if code := get(t, ts.URL+"/v1/documents", ""); code != http.StatusUnauthorized {
		t.Errorf("/v1/documents without key = %d, want 401", code)
	}
}

func TestAuthOnParseEndpoint(t *testing.T) {
	ts := newAuthedServer()
	defer ts.Close()

	html := []byte("<html><body><p>hi</p></body></html>")

	// Without a key: rejected before any parsing.
	resp, _ := postFile(t, ts.URL, "doc.html", html)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("parse without key = %d, want 401", resp.StatusCode)
	}

	// With a valid key: processed. postFileKey sets the header.
	resp, pr := postFileKey(t, ts.URL, "doc.html", html, "good-key")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("parse with key = %d, want 200", resp.StatusCode)
	}
	if pr.Document == nil {
		t.Error("no document returned for authorized parse")
	}
}

// postFileKey uploads a file with an API key header set.
func postFileKey(t *testing.T, url, filename string, data []byte, key string) (*http.Response, parseResponse) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(data)
	mw.Close()

	req, _ := http.NewRequest(http.MethodPost, url+"/v1/parse", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-API-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var pr parseResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, &pr); err != nil {
			t.Fatalf("bad response: %v", err)
		}
	}
	return resp, pr
}

func TestOpenServerStaysOpen(t *testing.T) {
	// The default test server has no validator; every route stays open.
	ts := newTestServer()
	defer ts.Close()
	if code := get(t, ts.URL+"/version", ""); code != http.StatusOK {
		t.Errorf("open server /version = %d, want 200", code)
	}
}
