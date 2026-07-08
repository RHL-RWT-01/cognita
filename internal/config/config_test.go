package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsWhenFileMissing(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":8080" || cfg.MaxUploadMB != 64 {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadFileAndEnvPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"addr": ":9000", "max_upload_mb": 8}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COGNITA_ADDR", ":7777")

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":7777" {
		t.Errorf("env must override file, got addr %q", cfg.Addr)
	}
	if cfg.MaxUploadMB != 8 {
		t.Errorf("file value lost, got %d", cfg.MaxUploadMB)
	}
	if cfg.MaxUploadBytes() != 8<<20 {
		t.Errorf("MaxUploadBytes = %d", cfg.MaxUploadBytes())
	}
}

func TestLoadInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("want error for invalid JSON config")
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "# a comment\n" +
		"export COGNITA_MONGO_DB=fromfile\n" +
		"COGNITA_MONGO_URI=mongodb://localhost:27017 # inline comment\n" +
		"COGNITA_OCR_LANGUAGES=\"eng+deu\"\n" +
		"COGNITA_ADDR_PRESET=shouldnotwin\n" +
		"\n" +
		"MALFORMED LINE WITHOUT EQUALS\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// A var already in the environment must win over the file.
	t.Setenv("COGNITA_ADDR_PRESET", "realenv")

	if err := LoadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, k := range []string{"COGNITA_MONGO_DB", "COGNITA_MONGO_URI", "COGNITA_OCR_LANGUAGES"} {
			os.Unsetenv(k)
		}
	}()

	if got := os.Getenv("COGNITA_MONGO_DB"); got != "fromfile" {
		t.Errorf("export-prefixed value = %q", got)
	}
	if got := os.Getenv("COGNITA_MONGO_URI"); got != "mongodb://localhost:27017" {
		t.Errorf("inline comment not stripped: %q", got)
	}
	if got := os.Getenv("COGNITA_OCR_LANGUAGES"); got != "eng+deu" {
		t.Errorf("quoted value = %q", got)
	}
	if got := os.Getenv("COGNITA_ADDR_PRESET"); got != "realenv" {
		t.Errorf("real environment should win over .env, got %q", got)
	}
}

func TestLoadDotEnvMissingFileIsOK(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "nope.env")); err != nil {
		t.Errorf("missing .env should not error, got %v", err)
	}
}
