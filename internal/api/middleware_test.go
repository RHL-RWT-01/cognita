package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestStatusRecorderIsFlusher guards the SSE path: the logging/metrics wrapper
// must expose http.Flusher (and forward Flush to the real writer), or
// /v1/parse/stream falls back to a 500 "streaming unsupported".
func TestStatusRecorderIsFlusher(t *testing.T) {
	rr := httptest.NewRecorder() // implements http.Flusher (sets Flushed)
	rec := &statusRecorder{ResponseWriter: rr, status: http.StatusOK}

	fl, ok := any(rec).(http.Flusher)
	if !ok {
		t.Fatal("statusRecorder must implement http.Flusher")
	}
	fl.Flush()
	if !rr.Flushed {
		t.Error("Flush was not forwarded to the underlying writer")
	}

	// Nested wrappers (withLogging around withMetrics) must still flush through.
	rr.Flushed = false
	outer := &statusRecorder{ResponseWriter: rec, status: http.StatusOK}
	fl2, ok := any(outer).(http.Flusher)
	if !ok {
		t.Fatal("nested statusRecorder must implement http.Flusher")
	}
	fl2.Flush()
	if !rr.Flushed {
		t.Error("nested Flush was not forwarded to the underlying writer")
	}

	if outer.Unwrap() != rec {
		t.Error("Unwrap must return the wrapped writer")
	}
}
