// Package mongo is a MongoDB-backed, per-owner implementation of
// storage.Store. Documents persist across restarts and are shared across
// server instances, and every operation is scoped to the owning account so a
// user only ever sees their own documents.
//
// The full IR is stored as an opaque JSON payload alongside denormalized
// summary fields used for listing. Mongo's 16 MB document limit applies, so
// extremely image-heavy documents may be rejected by the driver.
package mongo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/storage"
)

// Store persists parsed documents in MongoDB, scoped by owner.
type Store struct {
	client *mongo.Client
	coll   *mongo.Collection
}

// Config configures the document store.
type Config struct {
	URI        string
	Database   string
	Collection string // default: documents
}

func (c Config) withDefaults() Config {
	if c.URI == "" {
		c.URI = "mongodb://localhost:27017"
	}
	if c.Database == "" {
		c.Database = "cognita"
	}
	if c.Collection == "" {
		c.Collection = "documents"
	}
	return c
}

// Open connects to MongoDB and ensures the lookup indexes.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	cfg = cfg.withDefaults()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(cfg.URI))
	if err != nil {
		return nil, fmt.Errorf("storage/mongo: connect: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx, nil); err != nil {
		_ = client.Disconnect(ctx)
		return nil, fmt.Errorf("storage/mongo: ping: %w", err)
	}
	s := &Store{client: client, coll: client.Database(cfg.Database).Collection(cfg.Collection)}
	_, _ = s.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "owner_id", Value: 1}, {Key: "doc_id", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "owner_id", Value: 1}, {Key: "stored_at", Value: -1}}},
	})
	return s, nil
}

// Close disconnects from MongoDB.
func (s *Store) Close(ctx context.Context) error { return s.client.Disconnect(ctx) }

func opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}

func (s *Store) Put(ownerID string, doc *ir.Document, name string) (storage.Summary, error) {
	irJSON, err := json.Marshal(doc)
	if err != nil {
		return storage.Summary{}, fmt.Errorf("storage/mongo: marshal IR: %w", err)
	}
	sum := storage.Summary{
		ID:           doc.ID,
		Name:         name,
		SourceFormat: doc.SourceFormat,
		Title:        doc.Metadata.Title,
		PageCount:    doc.Metadata.PageCount,
		StoredAt:     time.Now().UTC(),
	}
	ctx, cancel := opCtx()
	defer cancel()
	_, err = s.coll.UpdateOne(ctx,
		bson.M{"owner_id": ownerID, "doc_id": doc.ID},
		bson.M{"$set": bson.M{
			"owner_id":      ownerID,
			"doc_id":        doc.ID,
			"name":          name,
			"source_format": string(doc.SourceFormat),
			"title":         sum.Title,
			"page_count":    sum.PageCount,
			"stored_at":     sum.StoredAt,
			"ir_json":       irJSON,
		}},
		options.Update().SetUpsert(true))
	if err != nil {
		return storage.Summary{}, fmt.Errorf("storage/mongo: put: %w", err)
	}
	return sum, nil
}

func (s *Store) Get(ownerID, id string) (*ir.Document, error) {
	ctx, cancel := opCtx()
	defer cancel()
	var row struct {
		IRJSON []byte `bson:"ir_json"`
	}
	err := s.coll.FindOne(ctx, bson.M{"owner_id": ownerID, "doc_id": id}).Decode(&row)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, storage.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage/mongo: get: %w", err)
	}
	var doc ir.Document
	if err := json.Unmarshal(row.IRJSON, &doc); err != nil {
		return nil, fmt.Errorf("storage/mongo: unmarshal IR: %w", err)
	}
	return &doc, nil
}

func (s *Store) List(ownerID string) []storage.Summary {
	ctx, cancel := opCtx()
	defer cancel()
	cur, err := s.coll.Find(ctx,
		bson.M{"owner_id": ownerID},
		options.Find().
			SetSort(bson.D{{Key: "stored_at", Value: -1}}).
			SetProjection(bson.M{"ir_json": 0}))
	if err != nil {
		return []storage.Summary{}
	}
	defer cur.Close(ctx)
	out := []storage.Summary{}
	for cur.Next(ctx) {
		var r struct {
			DocID        string    `bson:"doc_id"`
			Name         string    `bson:"name"`
			SourceFormat string    `bson:"source_format"`
			Title        string    `bson:"title"`
			PageCount    int       `bson:"page_count"`
			StoredAt     time.Time `bson:"stored_at"`
		}
		if err := cur.Decode(&r); err != nil {
			continue
		}
		out = append(out, storage.Summary{
			ID:           r.DocID,
			Name:         r.Name,
			SourceFormat: ir.Format(r.SourceFormat),
			Title:        r.Title,
			PageCount:    r.PageCount,
			StoredAt:     r.StoredAt,
		})
	}
	return out
}

func (s *Store) Delete(ownerID, id string) {
	ctx, cancel := opCtx()
	defer cancel()
	_, _ = s.coll.DeleteOne(ctx, bson.M{"owner_id": ownerID, "doc_id": id})
}
