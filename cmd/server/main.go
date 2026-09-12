// Command server runs the Cognita HTTP API.
//
// Usage:
//
//	server [-addr :8080] [-config configs/config.json]
//
// Environment overrides: COGNITA_ADDR, COGNITA_MAX_UPLOAD_MB.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cognita/cognita/internal/account"
	"github.com/cognita/cognita/internal/api"
	"github.com/cognita/cognita/internal/apikey"
	"github.com/cognita/cognita/internal/apikey/mongostore"
	"github.com/cognita/cognita/internal/config"
	"github.com/cognita/cognita/internal/document"
	"github.com/cognita/cognita/internal/jobs"
	"github.com/cognita/cognita/internal/ocr"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/parser/docx"
	"github.com/cognita/cognita/internal/parser/email"
	"github.com/cognita/cognita/internal/parser/html"
	imageparser "github.com/cognita/cognita/internal/parser/image"
	"github.com/cognita/cognita/internal/parser/pdf"
	"github.com/cognita/cognita/internal/parser/pptx"
	"github.com/cognita/cognita/internal/parser/xlsx"
	"github.com/cognita/cognita/internal/storage"
	"github.com/cognita/cognita/internal/storage/memory"
	storagemongo "github.com/cognita/cognita/internal/storage/mongo"
	"github.com/cognita/cognita/internal/vlm/gemini"
)

const version = "0.1.0"

func main() {
	var (
		addrFlag   = flag.String("addr", "", "listen address (overrides config)")
		configPath = flag.String("config", "configs/config.json", "path to JSON config file (optional)")
		envPath    = flag.String("env", ".env", "path to a .env file (optional; real environment wins)")
	)
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)

	// Load .env into the environment before reading config, so variables
	// defined there are picked up. Values already set in the real
	// environment take precedence.
	if err := config.LoadDotEnv(*envPath); err != nil {
		log.Error("loading .env", "error", err)
		os.Exit(1)
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Error("configuration error", "error", err)
		os.Exit(1)
	}
	if *addrFlag != "" {
		cfg.Addr = *addrFlag
	}

	// Wire the parsers. Adding a format later is one Register line.
	parser.Register(pdf.New())
	parser.Register(docx.New())
	parser.Register(xlsx.New())
	parser.Register(pptx.New())
	parser.Register(html.New())
	parser.Register(email.New())
	parser.Register(imageparser.New())

	// OCR: a pipeline stage over primitives; scanned PDFs and uploaded
	// images flow through it before layout analysis.
	engine, err := ocr.Select(ocr.Config{
		Engine:        cfg.OCR.Engine,
		TesseractPath: cfg.OCR.TesseractPath,
		Languages:     cfg.OCR.Languages,
	})
	if err != nil {
		log.Error("ocr configuration error", "error", err)
		os.Exit(1)
	}
	var opts []document.Option
	if cache := document.NewLRUCache(cfg.ParseCacheSize); cache != nil {
		opts = append(opts, document.WithCache(cache))
		log.Info("parse cache enabled", "capacity", cfg.ParseCacheSize)
	}
	var ocrLanguages []string
	if engine != nil {
		log.Info("ocr enabled", "engine", engine.Name())
		opts = append(opts, document.WithStages(ocr.NewStage(engine)))
		if lister, ok := engine.(ocr.Lister); ok {
			lctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if langs, err := lister.Languages(lctx); err == nil {
				ocrLanguages = langs
				log.Info("ocr languages available", "languages", langs)
			}
			cancel()
		}
	}

	// VLM parse mode: enabled when a Gemini API key is configured. The
	// deterministic pipeline stays the default; clients opt in per request
	// with POST /v1/parse?mode=vlm.
	if cfg.VLM.Enabled() {
		engine, err := gemini.New(gemini.Config{
			APIKey:  cfg.VLM.APIKey,
			Model:   cfg.VLM.Model,
			BaseURL: cfg.VLM.BaseURL,
			Timeout: cfg.VLM.Timeout(),
		})
		if err != nil {
			log.Error("vlm configuration error", "error", err)
			os.Exit(1)
		}
		opts = append(opts, document.WithVLM(engine))
		log.Info("vlm parse mode enabled", "provider", engine.Name(), "model", engine.Model())
		// A VLM parse can legitimately outlive the default write timeout;
		// give responses room to finish.
		if minWrite := cfg.VLM.TimeoutSec + 30; cfg.WriteTimeoutSec < minWrite {
			cfg.WriteTimeoutSec = minWrite
			log.Info("write timeout raised for vlm parses", "write_timeout_sec", cfg.WriteTimeoutSec)
		}
	} else {
		log.Info("vlm parse mode disabled (set GEMINI_API_KEY to enable)")
	}

	// API-key authentication: when enabled, every route except GET /health
	// and GET / requires a key present in the MongoDB api_keys collection.
	var keyValidator apikey.Validator
	var parseRecorder apikey.EventRecorder
	var accounts *account.Service
	var docStore storage.Store = memory.New(cfg.Storage.MaxDocuments)
	var jobStore jobs.Store
	if cfg.Auth.Enabled {
		startupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		store, err := mongostore.Open(startupCtx, mongostore.Config{
			URI:             cfg.Auth.MongoURI,
			Database:        cfg.Auth.MongoDB,
			Collection:      cfg.Auth.Collection,
			ParseCollection: cfg.Auth.ParseCollection,
		})
		cancel()
		if err != nil {
			log.Error("cannot reach the API-key store; refusing to start unauthenticated (set COGNITA_AUTH_ENABLED=false to disable auth)", "error", err)
			os.Exit(1)
		}
		defer store.Close(context.Background())
		keyValidator = store
		parseRecorder = store // records per-key parse metadata in parse_events
		accounts = account.New(store)
		idxCtx, idxCancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := store.EnsureIndexes(idxCtx); err != nil {
			log.Warn("could not ensure account indexes (continuing)", "error", err)
		}
		idxCancel()

		// Persistent, per-user document library (in-memory otherwise).
		docCtx, docCancel := context.WithTimeout(context.Background(), 10*time.Second)
		mdocs, derr := storagemongo.Open(docCtx, storagemongo.Config{URI: cfg.Auth.MongoURI, Database: cfg.Auth.MongoDB})
		docCancel()
		if derr != nil {
			log.Error("cannot reach the document store", "error", derr)
			os.Exit(1)
		}
		defer mdocs.Close(context.Background())
		docStore = mdocs
		log.Info("document store: mongodb (per-user, persistent)")

		// Durable, multi-instance async job queue.
		if cfg.JobWorkers > 0 {
			jobCtx, jobCancel := context.WithTimeout(context.Background(), 10*time.Second)
			mjobs, jerr := jobs.OpenMongo(jobCtx, jobs.MongoConfig{URI: cfg.Auth.MongoURI, Database: cfg.Auth.MongoDB})
			jobCancel()
			if jerr != nil {
				log.Error("cannot reach the job store", "error", jerr)
				os.Exit(1)
			}
			defer mjobs.Close(context.Background())
			jobStore = mjobs
			log.Info("job store: mongodb (durable, multi-instance)")
		}
		log.Info("api-key authentication enabled", "mongo_db", cfg.Auth.MongoDB, "collection", cfg.Auth.Collection, "parse_collection", cfg.Auth.ParseCollection)
	} else {
		log.Warn("api-key authentication is DISABLED; all routes are open")
		if cfg.JobWorkers > 0 {
			jobStore = jobs.NewMemoryStore()
			log.Info("job store: in-memory (single-instance, non-durable)")
		}
	}

	server := api.NewServer(document.NewManager(opts...), api.Options{
		MaxUploadBytes:     cfg.MaxUploadBytes(),
		Version:            version,
		Logger:             log,
		Store:              docStore,
		JobStore:           jobStore,
		KeyValidator:       keyValidator,
		ParseRecorder:      parseRecorder,
		Accounts:           accounts,
		OAuthBridgeSecret:  cfg.Auth.OAuthBridgeSecret,
		OCRLanguages:       cfg.OCR.Languages,
		AvailableLanguages: ocrLanguages,
	})

	// Async parse workers drain the job queue in the background.
	if jobStore != nil && cfg.JobWorkers > 0 {
		pool := jobs.NewPool(jobStore, server.RunJob, jobs.Options{
			Workers: cfg.JobWorkers,
			Hook:    server.JobHook,
			Logger:  log,
		})
		pool.Start()
		defer pool.Stop()
	}

	httpServer := &http.Server{
		Addr:         cfg.Addr,
		Handler:      server.Handler(),
		ReadTimeout:  cfg.ReadTimeout(),
		WriteTimeout: cfg.WriteTimeout(),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Info("cognita listening", "addr", cfg.Addr, "version", version)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownGrace())
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}
