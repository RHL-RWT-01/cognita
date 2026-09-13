// Package api implements the REST layer of Cognita.
//
// Handlers are deliberately thin: they decode the request, call the
// document manager and exporters, and encode the response. All business
// logic lives in internal/document and below. The API is versioned under
// /v1 from day one.
package api

import (
	"log/slog"
	"net/http"

	"github.com/cognita/cognita/internal/account"
	"github.com/cognita/cognita/internal/apikey"
	"github.com/cognita/cognita/internal/document"
	"github.com/cognita/cognita/internal/exporter"
	csvexp "github.com/cognita/cognita/internal/exporter/csv"
	htmlexp "github.com/cognita/cognita/internal/exporter/html"
	jsonexp "github.com/cognita/cognita/internal/exporter/json"
	"github.com/cognita/cognita/internal/exporter/markdown"
	"github.com/cognita/cognita/internal/exporter/text"
	"github.com/cognita/cognita/internal/jobs"
	"github.com/cognita/cognita/internal/storage"
	"github.com/cognita/cognita/internal/storage/memory"
)

// Server wires the document manager, exporters and the document store to
// HTTP routes.
type Server struct {
	manager      *document.Manager
	exporters    map[string]exporter.Exporter
	store        storage.Store
	jobs         jobs.Store
	auth         apikey.Validator
	recorder     apikey.EventRecorder
	account      *account.Service
	oauthBridge  string
	ocrLanguages string
	ocrAvailable []string
	maxUpload    int64
	version      string
	log          *slog.Logger
	metrics      *apiMetrics
}

// Options configures a Server.
type Options struct {
	// MaxUploadBytes caps request payload size (0 means 64 MiB).
	MaxUploadBytes int64
	// Version is reported by GET /version.
	Version string
	Logger  *slog.Logger
	// Store backs the /v1/documents endpoints (default: bounded in-memory).
	Store storage.Store
	// JobStore backs the async /v1/jobs endpoints. When nil, those routes
	// report 404 (async parsing disabled).
	JobStore jobs.Store
	// KeyValidator enables API-key authentication when non-nil. Every route
	// except GET /health and GET / then requires a valid key.
	KeyValidator apikey.Validator
	// ParseRecorder, when non-nil, records per-key parse metadata for each
	// parse/store request. Recording is best-effort and never fails a request.
	ParseRecorder apikey.EventRecorder
	// Accounts, when non-nil, enables user accounts, self-service API keys,
	// and the per-user daily parse limit.
	Accounts *account.Service
	// OAuthBridgeSecret, when set, enables POST /v1/auth/google for the
	// trusted frontend to log in verified Google identities.
	OAuthBridgeSecret string
	// OCRLanguages is the server's default OCR language set, recorded on parse
	// events when a request does not override it.
	OCRLanguages string
	// AvailableLanguages lists the OCR language codes installed on the server,
	// surfaced at GET /v1/ocr/languages so clients can offer them.
	AvailableLanguages []string
}

// NewServer builds the API server around a document manager.
func NewServer(m *document.Manager, opts Options) *Server {
	if opts.MaxUploadBytes <= 0 {
		opts.MaxUploadBytes = 64 << 20
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.Store == nil {
		opts.Store = memory.New(0)
	}
	s := &Server{
		manager:      m,
		exporters:    map[string]exporter.Exporter{},
		store:        opts.Store,
		jobs:         opts.JobStore,
		auth:         opts.KeyValidator,
		recorder:     opts.ParseRecorder,
		account:      opts.Accounts,
		oauthBridge:  opts.OAuthBridgeSecret,
		ocrLanguages: opts.OCRLanguages,
		ocrAvailable: opts.AvailableLanguages,
		maxUpload:    opts.MaxUploadBytes,
		version:      opts.Version,
		log:          opts.Logger,
		metrics:      newAPIMetrics(),
	}
	for _, e := range []exporter.Exporter{jsonexp.New(), markdown.New(), text.New(), htmlexp.New(), csvexp.New()} {
		s.exporters[e.Name()] = e
	}
	return s
}

// Handler returns the fully routed HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("GET /version", s.handleVersion)
	mux.HandleFunc("GET /v1/ocr/languages", s.handleLanguages)
	mux.HandleFunc("GET /v1/schema", s.handleSchema)
	mux.HandleFunc("POST /v1/parse", s.handleParse)
	mux.HandleFunc("POST /v1/parse/stream", s.handleParseStream)
	mux.HandleFunc("POST /v1/export", s.handleExport)
	mux.HandleFunc("POST /v1/chunk", s.handleChunk)
	mux.HandleFunc("POST /v1/documents", s.handleStoreDocument)
	mux.HandleFunc("GET /v1/documents", s.handleListDocuments)
	mux.HandleFunc("GET /v1/search", s.handleSearch)
	mux.HandleFunc("GET /v1/documents/{id}", s.handleGetDocument)
	mux.HandleFunc("DELETE /v1/documents/{id}", s.handleDeleteDocument)
	mux.HandleFunc("GET /v1/documents/{id}/export", s.handleExportDocument)
	mux.HandleFunc("GET /v1/documents/{id}/chunks", s.handleChunkDocument)
	mux.HandleFunc("GET /v1/documents/{id}/pages/{page}/image", s.handlePageImage)
	mux.HandleFunc("GET /v1/documents/{id}/sourcemap", s.handleSourceMap)
	mux.HandleFunc("GET /v1/documents/{id}/locate", s.handleLocate)
	mux.HandleFunc("POST /v1/documents/{id}/query", s.handleQuery)
	mux.HandleFunc("GET /v1/documents/{id}/context", s.handleContext)
	mux.HandleFunc("POST /v1/documents/{id}/transform", s.handleTransform)
	mux.HandleFunc("GET /v1/documents/{id}/fidelity", s.handleFidelity)
	// Asynchronous parse jobs (submit, poll, fetch result).
	mux.HandleFunc("POST /v1/jobs", s.handleCreateJob)
	mux.HandleFunc("GET /v1/jobs", s.handleListJobs)
	mux.HandleFunc("GET /v1/jobs/{id}", s.handleGetJob)
	mux.HandleFunc("GET /v1/jobs/{id}/result", s.handleJobResult)
	// Account, session and self-service key routes (session-authenticated;
	// exempt from the API-key middleware — see authExempt).
	mux.HandleFunc("POST /v1/auth/signup", s.handleSignup)
	mux.HandleFunc("POST /v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /v1/auth/google", s.handleGoogleAuth)
	mux.HandleFunc("POST /v1/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /v1/me", s.handleMe)
	mux.HandleFunc("POST /v1/keys", s.handleCreateKey)
	mux.HandleFunc("GET /v1/keys", s.handleListKeys)
	mux.HandleFunc("DELETE /v1/keys/{id}", s.handleRevokeKey)
	mux.HandleFunc("GET /v1/usage", s.handleUsage)
	mux.HandleFunc("GET /{$}", s.handleConsole)
	mux.HandleFunc("GET /logo.png", s.handleLogo)
	// Order: recover → request-id → log → CORS (answers preflight) → auth →
	// metrics (sees the matched route pattern) → routes.
	return s.withRecovery(s.withRequestID(s.withLogging(s.withCORS(s.withAuth(s.withMetrics(mux))))))
}
