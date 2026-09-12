// Package config loads server configuration from an optional JSON file with
// environment-variable overrides. Precedence: defaults < file < env.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all server settings.
type Config struct {
	// Addr is the listen address, e.g. ":8080".
	Addr string `json:"addr"`
	// MaxUploadMB caps the size of an uploaded document in mebibytes.
	MaxUploadMB int64 `json:"max_upload_mb"`
	// ReadTimeoutSec / WriteTimeoutSec are HTTP server timeouts in seconds.
	ReadTimeoutSec  int `json:"read_timeout_sec"`
	WriteTimeoutSec int `json:"write_timeout_sec"`
	// ShutdownGraceSec is how long to wait for in-flight requests on shutdown.
	ShutdownGraceSec int `json:"shutdown_grace_sec"`
	// ParseCacheSize caps the number of deterministic parse results cached in
	// memory. 0 disables the cache. Env: COGNITA_PARSE_CACHE_SIZE.
	ParseCacheSize int `json:"parse_cache_size"`
	// JobWorkers is the number of concurrent async-parse workers draining the
	// job queue. 0 disables the async /v1/jobs endpoints. Env: COGNITA_JOB_WORKERS.
	JobWorkers int `json:"job_workers"`
	// OCR configures text recognition for scanned pages and images.
	OCR OCRConfig `json:"ocr"`
	// VLM configures the optional vision-model parse mode (mode=vlm).
	VLM VLMConfig `json:"vlm"`
	// Storage configures the document store.
	Storage StorageConfig `json:"storage"`
	// Auth configures API-key authentication.
	Auth AuthConfig `json:"auth"`
}

// AuthConfig configures API-key authentication against MongoDB.
type AuthConfig struct {
	// Enabled turns on key enforcement. When on, every route except
	// GET /health and GET / requires a valid key.
	Enabled bool `json:"enabled"`
	// MongoURI is the MongoDB connection string.
	MongoURI string `json:"mongo_uri"`
	// MongoDB is the database name; Collection holds the keys.
	MongoDB    string `json:"mongo_db"`
	Collection string `json:"collection"`
	// ParseCollection stores per-key parse audit events (default: parse_events).
	ParseCollection string `json:"parse_collection"`
	// OAuthBridgeSecret authorizes the trusted frontend to mint sessions for
	// verified third-party (e.g. Google) identities via POST /v1/auth/google.
	// Empty disables that endpoint. Set with COGNITA_OAUTH_BRIDGE_SECRET.
	OAuthBridgeSecret string `json:"oauth_bridge_secret"`
}

// OCRConfig selects and tunes the OCR engine.
type OCRConfig struct {
	// Engine is "auto" (tesseract when installed, else builtin), "builtin",
	// "tesseract" or "off".
	Engine string `json:"engine"`
	// TesseractPath overrides $PATH discovery of the tesseract binary.
	TesseractPath string `json:"tesseract_path"`
	// Languages is the tesseract language spec, e.g. "eng" or "eng+deu".
	Languages string `json:"languages"`
}

// VLMConfig configures vision-model (VLM) document parsing. VLM mode is
// enabled when an API key is present and is always opt-in per request
// (POST /v1/parse?mode=vlm); the deterministic pipeline stays the default.
type VLMConfig struct {
	// APIKey is the Google Gemini API key. Empty disables VLM mode.
	APIKey string `json:"api_key"`
	// Model is the Gemini model id (default "gemini-2.5-flash").
	Model string `json:"model"`
	// BaseURL overrides the Gemini API endpoint (proxies, regional
	// endpoints, tests). Empty means the public API.
	BaseURL string `json:"base_url"`
	// TimeoutSec bounds one VLM parse call, uploads included (default 240).
	TimeoutSec int `json:"timeout_sec"`
}

// Enabled reports whether VLM parsing is configured.
func (v VLMConfig) Enabled() bool { return v.APIKey != "" }

// Timeout returns the VLM call timeout as a duration.
func (v VLMConfig) Timeout() time.Duration { return time.Duration(v.TimeoutSec) * time.Second }

// StorageConfig tunes the document store.
type StorageConfig struct {
	// MaxDocuments bounds the in-memory store (oldest evicted first).
	MaxDocuments int `json:"max_documents"`
}

// Default returns the built-in defaults.
func Default() Config {
	return Config{
		Addr:             ":8080",
		MaxUploadMB:      64,
		ReadTimeoutSec:   60,
		WriteTimeoutSec:  120,
		ShutdownGraceSec: 10,
		ParseCacheSize:   256,
		JobWorkers:       2,
		OCR:              OCRConfig{Engine: "auto", Languages: "eng"},
		VLM:              VLMConfig{Model: "gemini-2.5-flash", TimeoutSec: 240},
		Storage:          StorageConfig{MaxDocuments: 100},
		Auth: AuthConfig{
			ParseCollection: "parse_events",
			Enabled:         true,
			MongoURI:        "mongodb://localhost:27017",
			MongoDB:         "cognita",
			Collection:      "api_keys",
		},
	}
}

// Load builds the config: defaults, then the JSON file at path (skipped if
// path is empty; an error only if the file exists but is invalid), then env.
func Load(path string) (Config, error) {
	cfg := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case os.IsNotExist(err):
			// optional file; keep defaults
		case err != nil:
			return cfg, fmt.Errorf("config: reading %s: %w", path, err)
		default:
			if err := json.Unmarshal(data, &cfg); err != nil {
				return cfg, fmt.Errorf("config: parsing %s: %w", path, err)
			}
		}
	}
	applyEnv(&cfg)
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("COGNITA_ADDR"); v != "" {
		cfg.Addr = v
	}
	if v := os.Getenv("COGNITA_PARSE_CACHE_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.ParseCacheSize = n
		}
	}
	if v := os.Getenv("COGNITA_JOB_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.JobWorkers = n
		}
	}
	if v := os.Getenv("COGNITA_MAX_UPLOAD_MB"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			cfg.MaxUploadMB = n
		}
	}
	if v := os.Getenv("COGNITA_OCR_ENGINE"); v != "" {
		cfg.OCR.Engine = v
	}
	if v := os.Getenv("COGNITA_TESSERACT_PATH"); v != "" {
		cfg.OCR.TesseractPath = v
	}
	if v := os.Getenv("COGNITA_OCR_LANGUAGES"); v != "" {
		cfg.OCR.Languages = v
	}
	// GEMINI_API_KEY is the conventional name; the COGNITA_-prefixed
	// variant wins when both are set.
	if v := os.Getenv("GEMINI_API_KEY"); v != "" {
		cfg.VLM.APIKey = v
	}
	if v := os.Getenv("COGNITA_GEMINI_API_KEY"); v != "" {
		cfg.VLM.APIKey = v
	}
	if v := os.Getenv("COGNITA_VLM_MODEL"); v != "" {
		cfg.VLM.Model = v
	}
	if v := os.Getenv("COGNITA_VLM_BASE_URL"); v != "" {
		cfg.VLM.BaseURL = v
	}
	if v := os.Getenv("COGNITA_VLM_TIMEOUT_SEC"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.VLM.TimeoutSec = n
		}
	}
	if v := os.Getenv("COGNITA_AUTH_ENABLED"); v != "" {
		cfg.Auth.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("COGNITA_MONGO_URI"); v != "" {
		cfg.Auth.MongoURI = v
	}
	if v := os.Getenv("COGNITA_MONGO_DB"); v != "" {
		cfg.Auth.MongoDB = v
	}
	if v := os.Getenv("COGNITA_MONGO_COLLECTION"); v != "" {
		cfg.Auth.Collection = v
	}
	if v := os.Getenv("COGNITA_MONGO_PARSE_COLLECTION"); v != "" {
		cfg.Auth.ParseCollection = v
	}
	if v := os.Getenv("COGNITA_OAUTH_BRIDGE_SECRET"); v != "" {
		cfg.Auth.OAuthBridgeSecret = v
	}
}

// MaxUploadBytes returns the upload cap in bytes.
func (c Config) MaxUploadBytes() int64 { return c.MaxUploadMB << 20 }

// ReadTimeout returns the read timeout as a duration.
func (c Config) ReadTimeout() time.Duration {
	return time.Duration(c.ReadTimeoutSec) * time.Second
}

// WriteTimeout returns the write timeout as a duration.
func (c Config) WriteTimeout() time.Duration {
	return time.Duration(c.WriteTimeoutSec) * time.Second
}

// ShutdownGrace returns the shutdown grace period as a duration.
func (c Config) ShutdownGrace() time.Duration {
	return time.Duration(c.ShutdownGraceSec) * time.Second
}
