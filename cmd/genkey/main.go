// Command genkey generates a Cognita API key and stores it in the MongoDB
// api_keys collection. There is deliberately no HTTP endpoint for issuing
// keys; provisioning is an operator action run from a trusted host.
//
// Usage:
//
//	genkey [-label "team name"] [-uri mongodb://...] [-db cognita] [-collection api_keys]
//
// The connection defaults come from the same environment variables as the
// server: COGNITA_MONGO_URI, COGNITA_MONGO_DB, COGNITA_MONGO_COLLECTION.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/cognita/cognita/internal/apikey/mongostore"
)

func main() {
	var (
		label      = flag.String("label", "", "human-readable label for the key")
		uri        = flag.String("uri", env("COGNITA_MONGO_URI", "mongodb://localhost:27017"), "MongoDB connection URI")
		db         = flag.String("db", env("COGNITA_MONGO_DB", "cognita"), "MongoDB database name")
		collection = flag.String("collection", env("COGNITA_MONGO_COLLECTION", "api_keys"), "collection name")
	)
	flag.Parse()

	key, err := generateKey()
	if err != nil {
		fatal("generating key: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	store, err := mongostore.Open(ctx, mongostore.Config{URI: *uri, Database: *db, Collection: *collection})
	if err != nil {
		fatal("%v", err)
	}
	defer store.Close(context.Background())

	if err := store.Insert(ctx, key, *label); err != nil {
		fatal("%v", err)
	}

	fmt.Println(key)
	fmt.Fprintf(os.Stderr, "stored in %s.%s%s\n", *db, *collection, labelSuffix(*label))
}

// generateKey returns a "cog_" prefixed key with 256 bits of entropy.
func generateKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "cog_" + hex.EncodeToString(buf), nil
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func labelSuffix(label string) string {
	if label == "" {
		return ""
	}
	return fmt.Sprintf(" (label: %q)", label)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "genkey: "+format+"\n", args...)
	os.Exit(1)
}
