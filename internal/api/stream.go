package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/cognita/cognita/internal/document"
	"github.com/cognita/cognita/internal/ocr"
	"github.com/cognita/cognita/internal/progress"
)

// handleParseStream is the streaming twin of handleParse: it parses a document
// and emits live Server-Sent Events for each pipeline stage as it happens, then
// a final "result" event with the same body as /v1/parse. Progress is real —
// each event is written the moment the pipeline reaches that stage — so the UI
// shows the actual work instead of a canned animation. Pure standard library
// (http.Flusher); no WebSocket dependency.
//
// Event stream:
//
//	event: progress   data: {"stage":"parse","message":"page","page":2,"pages":9}
//	event: result     data: { ...same as POST /v1/parse... }
//	event: done       data: {"ms":812}
//	event: error      data: {"message":"..."}   (on failure, mid-stream)
func (s *Server) handleParseStream(w http.ResponseWriter, r *http.Request) {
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

	// Determine cache/limit BEFORE switching to the event stream, so a 429 or
	// other error is still a normal JSON response the client can read.
	doc, cacheHit := s.manager.Cached(data, popts)
	if !cacheHit {
		if !s.enforceDailyLimit(w, r) {
			return
		}
	}

	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, &apiError{status: http.StatusInternalServerError, message: "streaming unsupported"})
		return
	}
	if cacheHit {
		w.Header().Set("X-Cache", "HIT")
	} else {
		w.Header().Set("X-Cache", "MISS")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // defeat proxy buffering
	w.WriteHeader(http.StatusOK)
	fl.Flush()

	send := func(event string, payload any) bool {
		b, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}

	if cacheHit {
		send("progress", progress.Event{Stage: "cache", Message: "served from cache"})
	} else {
		reporter := func(ev progress.Event) { send("progress", ev) }
		ctx := progress.With(ocr.WithLanguages(r.Context(), langs), reporter)
		var perr error
		doc, perr = s.manager.ProcessWith(ctx, data, popts)
		if perr != nil {
			send("error", map[string]string{"message": perr.Error()})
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

	send("progress", progress.Event{Stage: "render", Message: "building output"})
	resp, err := s.buildParseResponse(doc, include, r.URL.Query().Get("image_data") == "omit")
	if err != nil {
		send("error", map[string]string{"message": err.Error()})
		return
	}
	send("result", resp)
	send("done", map[string]any{"ms": time.Since(start).Milliseconds()})
}
