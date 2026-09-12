package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/cognita/cognita/internal/metrics"
)

// requestIDCtxKey carries the per-request correlation id down to handlers
// and logs.
type requestIDCtxKey struct{}

func requestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDCtxKey{}).(string)
	return id
}

// apiMetrics is the server's fixed set of HTTP and parse metrics. It is
// dependency-free (see internal/metrics) and exposed at GET /metrics.
type apiMetrics struct {
	registry     *metrics.Registry
	httpRequests *metrics.Counter
	httpDuration *metrics.Histogram
	parseSeconds *metrics.Histogram
	parseCache   *metrics.Counter
	jobs         *metrics.Counter
}

// newAPIMetrics registers the metric vectors on a fresh registry.
func newAPIMetrics() *apiMetrics {
	reg := metrics.New()
	return &apiMetrics{
		registry: reg,
		httpRequests: reg.NewCounter(
			"cognita_http_requests_total",
			"Total HTTP requests handled, by method, route and status.",
			"method", "route", "status",
		),
		httpDuration: reg.NewHistogram(
			"cognita_http_request_duration_seconds",
			"HTTP request latency in seconds, by route.",
			[]float64{0.005, 0.025, 0.1, 0.5, 1, 2.5, 5, 10, 30},
			"route",
		),
		parseSeconds: reg.NewHistogram(
			"cognita_parse_duration_seconds",
			"Document parse latency in seconds, by format and mode.",
			[]float64{0.01, 0.05, 0.25, 1, 2.5, 5, 10, 30, 60, 120},
			"format", "mode",
		),
		parseCache: reg.NewCounter(
			"cognita_parse_cache_total",
			"Parse cache lookups, by result (hit or miss).",
			"result",
		),
		jobs: reg.NewCounter(
			"cognita_jobs_total",
			"Async parse jobs, by lifecycle event (enqueued, succeeded, failed).",
			"event",
		),
	}
}

// newRequestID returns a random 16-hex-character correlation id. On the
// vanishingly rare read failure it falls back to a timestamp so the field is
// never empty.
func newRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "t" + time.Now().UTC().Format("20060102150405.000000")
	}
	return hex.EncodeToString(b[:])
}

// withRequestID attaches a correlation id to every request: it honours an
// inbound X-Request-ID when present (trusting the trusted frontend/proxy),
// otherwise mints one, stores it in the context and echoes it back in the
// response header.
func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 128 {
			id = newRequestID()
		}
		w.Header().Set("X-Request-ID", id)
		ctx := context.WithValue(r.Context(), requestIDCtxKey{}, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// withMetrics records the HTTP request counter and latency histogram. The
// route label uses the matched pattern (available after routing) so cardinality
// stays bounded; unmatched requests bucket as "other".
func (s *Server) withMetrics(next http.Handler) http.Handler {
	if s.metrics == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := routeLabel(r)
		s.metrics.httpRequests.Inc(r.Method, route, statusText(rec.status))
		s.metrics.httpDuration.Observe(time.Since(start).Seconds(), route)
	})
}

// routeLabel returns the matched route pattern for metric labelling, falling
// back to "other" for unrouted requests so the label set stays bounded.
func routeLabel(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	return "other"
}

func statusText(code int) string {
	if code == 0 {
		code = http.StatusOK
	}
	return itoa(code)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// handleMetrics serves the process metrics in Prometheus text format.
func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	if s.metrics == nil {
		writeError(w, &apiError{status: http.StatusNotFound, message: "metrics not enabled"})
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	s.metrics.registry.WriteProm(w)
}
