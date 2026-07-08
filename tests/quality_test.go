package tests

import (
	"net/http"
	"strings"
	"testing"
)

// TestTextNormalizationEndToEnd proves the manager normalizes text across
// formats: ligatures expand and non-breaking spaces fold to regular spaces
// in the parsed output.
func TestTextNormalizationEndToEnd(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	// U+FB03 (ﬃ) ligature and a non-breaking space (U+00A0) in HTML.
	html := "<html><body><p>The oﬃce is open.</p></body></html>"
	resp, pr := postFile(t, ts.URL, "doc.html", []byte(html))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	para := pr.Document.Pages[0].Blocks[0]
	if para.Text != "The office is open." {
		t.Errorf("normalized text = %q, want %q", para.Text, "The office is open.")
	}
	if strings.ContainsRune(pr.Text, 'ﬃ') || strings.ContainsRune(pr.Text, ' ') {
		t.Errorf("text export still contains ligature/nbsp: %q", pr.Text)
	}
	if !strings.Contains(pr.Markdown, "The office is open.") {
		t.Errorf("markdown not normalized: %q", pr.Markdown)
	}
}
