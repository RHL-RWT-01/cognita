// Package mongostore is the MongoDB-backed implementation of
// apikey.Validator. A key is authorized when a document with a matching
// "key" field exists in the configured collection (default: api_keys).
package mongostore

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/cognita/cognita/internal/apikey"
)

// Store validates and issues API keys against a MongoDB collection, and
// records per-key parse metadata in a companion collection.
type Store struct {
	client    *mongo.Client
	coll      *mongo.Collection
	parseColl *mongo.Collection
}

// Config configures a Store.
type Config struct {
	URI        string
	Database   string
	Collection string
	// ParseCollection stores parse audit events (default: parse_events).
	ParseCollection string
}

func (c Config) withDefaults() Config {
	if c.URI == "" {
		c.URI = "mongodb://localhost:27017"
	}
	if c.Database == "" {
		c.Database = "cognita"
	}
	if c.Collection == "" {
		c.Collection = "api_keys"
	}
	if c.ParseCollection == "" {
		c.ParseCollection = "parse_events"
	}
	return c
}

// Open connects to MongoDB and verifies the connection with a ping. The
// caller must Close the returned Store.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	cfg = cfg.withDefaults()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(cfg.URI))
	if err != nil {
		return nil, fmt.Errorf("mongostore: connect: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx, nil); err != nil {
		_ = client.Disconnect(ctx)
		return nil, fmt.Errorf("mongostore: ping %s: %w", cfg.URI, err)
	}
	db := client.Database(cfg.Database)
	return &Store{
		client:    client,
		coll:      db.Collection(cfg.Collection),
		parseColl: db.Collection(cfg.ParseCollection),
	}, nil
}

// Valid reports whether the key exists in the collection.
func (s *Store) Valid(ctx context.Context, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	n, err := s.coll.CountDocuments(ctx, bson.M{"key": key}, options.Count().SetLimit(1))
	if err != nil {
		return false, fmt.Errorf("mongostore: lookup: %w", err)
	}
	return n > 0, nil
}

// Insert stores a new API key with an optional label and a creation
// timestamp. It is used by the key-generation command, not by the server.
func (s *Store) Insert(ctx context.Context, key, label string) error {
	_, err := s.coll.InsertOne(ctx, bson.M{
		"key":        key,
		"label":      label,
		"created_at": time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("mongostore: insert: %w", err)
	}
	return nil
}

// RecordParse writes a parse audit event to the parse-events collection,
// denormalizing the key's label (best effort) so events are readable without
// a join back to the keys collection.
func (s *Store) RecordParse(ctx context.Context, ev apikey.ParseEvent) error {
	doc := bson.M{
		"key":         ev.Key,
		"filename":    ev.Filename,
		"format":      ev.Format,
		"size_bytes":  ev.SizeBytes,
		"pages":       ev.Pages,
		"ocr_engine":  ev.OCREngine,
		"mode":        ev.Mode,
		"languages":   ev.Languages,
		"document_id": ev.DocumentID,
		"duration_ms": ev.DurationMS,
		"at":          ev.At,
	}
	var keyDoc struct {
		Label string `bson:"label"`
	}
	if err := s.coll.FindOne(ctx, bson.M{"key": ev.Key},
		options.FindOne().SetProjection(bson.M{"label": 1})).Decode(&keyDoc); err == nil {
		doc["label"] = keyDoc.Label
	}
	if _, err := s.parseColl.InsertOne(ctx, doc); err != nil {
		return fmt.Errorf("mongostore: record parse: %w", err)
	}
	return nil
}

// Close disconnects from MongoDB.
func (s *Store) Close(ctx context.Context) error {
	return s.client.Disconnect(ctx)
}
