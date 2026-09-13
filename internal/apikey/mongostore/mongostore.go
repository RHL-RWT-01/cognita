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

// Store validates and issues API keys against a MongoDB collection, records
// per-key parse metadata in a companion collection, and backs user accounts,
// sessions and self-service key issuance (see account.go).
type Store struct {
	client      *mongo.Client
	coll        *mongo.Collection
	parseColl   *mongo.Collection
	userColl    *mongo.Collection
	sessionColl *mongo.Collection
	limitsColl  *mongo.Collection
}

// Config configures a Store.
type Config struct {
	URI        string
	Database   string
	Collection string
	// ParseCollection stores parse audit events (default: parse_events).
	ParseCollection string
	// UserCollection stores account documents (default: users).
	UserCollection string
	// SessionCollection stores session tokens (default: sessions).
	SessionCollection string
	// LimitCollection stores per-subject daily usage counters (default: limits).
	LimitCollection string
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
	if c.UserCollection == "" {
		c.UserCollection = "users"
	}
	if c.SessionCollection == "" {
		c.SessionCollection = "sessions"
	}
	if c.LimitCollection == "" {
		c.LimitCollection = "limits"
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
		client:      client,
		coll:        db.Collection(cfg.Collection),
		parseColl:   db.Collection(cfg.ParseCollection),
		userColl:    db.Collection(cfg.UserCollection),
		sessionColl: db.Collection(cfg.SessionCollection),
		limitsColl:  db.Collection(cfg.LimitCollection),
	}, nil
}

// Valid reports whether the key is authorized: a live key matching either a
// legacy plaintext "key" (operator keys) or a hashed user key ("key_hash"),
// excluding revoked keys.
func (s *Store) Valid(ctx context.Context, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	filter := bson.M{
		"$or": bson.A{
			bson.M{"key": key},
			bson.M{"key_hash": hashSecret(key)},
		},
		"revoked": bson.M{"$ne": true},
	}
	n, err := s.coll.CountDocuments(ctx, filter, options.Count().SetLimit(1))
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
	if ev.UserID != "" {
		doc["user_id"] = ev.UserID
	}
	if ev.Key != "" {
		var keyDoc struct {
			Label  string `bson:"label"`
			UserID string `bson:"user_id"`
		}
		keyFilter := bson.M{"$or": bson.A{bson.M{"key": ev.Key}, bson.M{"key_hash": hashSecret(ev.Key)}}}
		if err := s.coll.FindOne(ctx, keyFilter,
			options.FindOne().SetProjection(bson.M{"label": 1, "user_id": 1})).Decode(&keyDoc); err == nil {
			doc["label"] = keyDoc.Label
			if keyDoc.UserID != "" && ev.UserID == "" {
				doc["user_id"] = keyDoc.UserID
			}
		}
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
