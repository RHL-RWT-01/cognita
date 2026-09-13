package api

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// keyCtxKey carries the authenticated API key down to handlers so parse
// events can be attributed to it.
type keyCtxKey struct{}

func apiKeyFromContext(ctx context.Context) string {
	k, _ := ctx.Value(keyCtxKey{}).(string)
	return k
}

// userCtxKey carries the authenticated user id (session auth) down to
// handlers for per-user rate limiting and audit attribution.
type userCtxKey struct{}

func userIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(userCtxKey{}).(string)
	return id
}

// statusRecorder captures the response status for logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Flush forwards to the underlying writer so streaming handlers (SSE) can push
// events through the logging/metrics wrappers. Without this the wrapper hides
// the ResponseWriter's http.Flusher and streaming falls back to a 500.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the wrapped writer to http.ResponseController and to any outer
// wrapper probing for optional interfaces.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// withLogging logs one line per request: method, path, status, duration.
func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.log.Info("request",
			"request_id", requestIDFromContext(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration", time.Since(start).Round(time.Microsecond).String(),
		)
	})
}

// withCORS allows browser pages served from other origins (including the
// test console opened from disk) to call the API.
func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-API-Key, api-key, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// authExempt lists the paths reachable without an API key: the health
// check, the browser test console served at the root, and its logo (the
// browser fetches the favicon without custom headers).
func authExempt(r *http.Request) bool {
	p := r.URL.Path
	// Account/session/key routes authenticate with a session token in their
	// own handlers, so they bypass the API-key middleware.
	if strings.HasPrefix(p, "/v1/auth/") || p == "/v1/me" || p == "/v1/usage" ||
		p == "/v1/keys" || strings.HasPrefix(p, "/v1/keys/") {
		return true
	}
	return r.Method == http.MethodGet &&
		(p == "/health" || p == "/metrics" || p == "/" || p == "/logo.png" || p == "/v1/ocr/languages" || p == "/v1/schema")
}

// withAuth enforces API-key authentication on every route except the
// exempt paths. It is a no-op when no validator is configured, so
// deployments without an auth backend (and the test suite) stay open.
func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authExempt(r) {
			next.ServeHTTP(w, r)
			return
		}
		if s.auth == nil {
			// Authentication disabled entirely; all routes are open.
			next.ServeHTTP(w, r)
			return
		}

		// 1) API key (external callers and the console).
		if key := apiKeyFromRequest(r); key != "" {
			ok, err := s.auth.Valid(r.Context(), key)
			if err != nil {
				s.log.Error("api key validation failed", "error", err)
				writeError(w, &apiError{status: http.StatusServiceUnavailable, message: "authentication backend unavailable"})
				return
			}
			if !ok {
				writeError(w, &apiError{status: http.StatusUnauthorized, message: "invalid API key"})
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyCtxKey{}, key)))
			return
		}

		// 2) Session token (signed-in UI users, e.g. the playground). The
		// request is attributed to the user for rate limiting and auditing.
		if s.account != nil {
			if tok := sessionTokenFromRequest(r); tok != "" {
				if user, err := s.account.Authenticate(r.Context(), tok); err == nil {
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userCtxKey{}, user.ID)))
					return
				}
			}
		}

		writeError(w, &apiError{status: http.StatusUnauthorized, message: "missing API key"})
	})
}

// apiKeyFromRequest reads the key from the X-API-Key or api-key header, or a
// Bearer Authorization header.
func apiKeyFromRequest(r *http.Request) string {
	if k := r.Header.Get("X-API-Key"); k != "" {
		return k
	}
	if k := r.Header.Get("api-key"); k != "" {
		return k
	}
	if a := r.Header.Get("Authorization"); a != "" {
		if rest, ok := strings.CutPrefix(a, "Bearer "); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// withRecovery converts panics into 500s so one bad document cannot take
// the server down.
func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic recovered", "path", r.URL.Path, "panic", rec)
				writeJSON(w, http.StatusInternalServerError,
					errorBody{Error: errorDetail{Code: http.StatusInternalServerError, Message: "internal error"}})
			}
		}()
		next.ServeHTTP(w, r)
	})
}
