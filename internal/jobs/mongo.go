package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// MongoStore is a durable, multi-instance job store. Pending jobs survive
// restarts and are claimed atomically across instances via findOneAndUpdate,
// so exactly one worker runs each job.
//
// A job's input bytes are stored inline; MongoDB's 16 MB document limit
// therefore caps the size of an async upload. Larger uploads should use the
// synchronous parse path (or a future GridFS-backed store).
type MongoStore struct {
	client *mongo.Client
	coll   *mongo.Collection
}

// MongoConfig configures the Mongo-backed job store.
type MongoConfig struct {
	URI        string
	Database   string
	Collection string // default: jobs
}

func (c MongoConfig) withDefaults() MongoConfig {
	if c.URI == "" {
		c.URI = "mongodb://localhost:27017"
	}
	if c.Database == "" {
		c.Database = "cognita"
	}
	if c.Collection == "" {
		c.Collection = "jobs"
	}
	return c
}

// OpenMongo connects to MongoDB and ensures the lookup indexes.
func OpenMongo(ctx context.Context, cfg MongoConfig) (*MongoStore, error) {
	cfg = cfg.withDefaults()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(cfg.URI))
	if err != nil {
		return nil, fmt.Errorf("jobs/mongo: connect: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx, nil); err != nil {
		_ = client.Disconnect(ctx)
		return nil, fmt.Errorf("jobs/mongo: ping: %w", err)
	}
	s := &MongoStore{client: client, coll: client.Database(cfg.Database).Collection(cfg.Collection)}
	_, _ = s.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "job_id", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "owner_id", Value: 1}, {Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "status", Value: 1}, {Key: "created_at", Value: 1}}},
	})
	return s, nil
}

// Close disconnects from MongoDB.
func (s *MongoStore) Close(ctx context.Context) error { return s.client.Disconnect(ctx) }

func jobCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}

type jobDoc struct {
	JobID        string     `bson:"job_id"`
	OwnerID      string     `bson:"owner_id"`
	Status       string     `bson:"status"`
	Filename     string     `bson:"filename,omitempty"`
	Mode         string     `bson:"mode,omitempty"`
	Languages    string     `bson:"languages,omitempty"`
	Instructions string     `bson:"instructions,omitempty"`
	Data         []byte     `bson:"data,omitempty"`
	SizeBytes    int        `bson:"size_bytes"`
	DocumentID   string     `bson:"document_id,omitempty"`
	Error        string     `bson:"error,omitempty"`
	CreatedAt    time.Time  `bson:"created_at"`
	StartedAt    *time.Time `bson:"started_at,omitempty"`
	FinishedAt   *time.Time `bson:"finished_at,omitempty"`
}

func (d *jobDoc) toJob() *Job {
	return &Job{
		ID:           d.JobID,
		OwnerID:      d.OwnerID,
		Status:       Status(d.Status),
		Filename:     d.Filename,
		Mode:         d.Mode,
		Languages:    d.Languages,
		Instructions: d.Instructions,
		Data:         d.Data,
		SizeBytes:    d.SizeBytes,
		DocumentID:   d.DocumentID,
		Error:        d.Error,
		CreatedAt:    d.CreatedAt,
		StartedAt:    d.StartedAt,
		FinishedAt:   d.FinishedAt,
	}
}

func (s *MongoStore) Enqueue(_ context.Context, j *Job) error {
	j.ID = newID()
	j.Status = StatusPending
	j.CreatedAt = time.Now().UTC()
	j.SizeBytes = len(j.Data)
	doc := jobDoc{
		JobID:        j.ID,
		OwnerID:      j.OwnerID,
		Status:       string(j.Status),
		Filename:     j.Filename,
		Mode:         j.Mode,
		Languages:    j.Languages,
		Instructions: j.Instructions,
		Data:         j.Data,
		SizeBytes:    j.SizeBytes,
		CreatedAt:    j.CreatedAt,
	}
	ctx, cancel := jobCtx()
	defer cancel()
	if _, err := s.coll.InsertOne(ctx, doc); err != nil {
		return fmt.Errorf("jobs/mongo: enqueue: %w", err)
	}
	return nil
}

func (s *MongoStore) Claim(_ context.Context) (*Job, error) {
	ctx, cancel := jobCtx()
	defer cancel()
	now := time.Now().UTC()
	var doc jobDoc
	err := s.coll.FindOneAndUpdate(ctx,
		bson.M{"status": string(StatusPending)},
		bson.M{"$set": bson.M{"status": string(StatusRunning), "started_at": now}},
		options.FindOneAndUpdate().
			SetSort(bson.D{{Key: "created_at", Value: 1}}).
			SetReturnDocument(options.After),
	).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNoJobs
	}
	if err != nil {
		return nil, fmt.Errorf("jobs/mongo: claim: %w", err)
	}
	return doc.toJob(), nil
}

func (s *MongoStore) Complete(_ context.Context, id, documentID string) error {
	return s.finish(id, bson.M{
		"status":      string(StatusSucceeded),
		"document_id": documentID,
		"finished_at": time.Now().UTC(),
	})
}

func (s *MongoStore) Fail(_ context.Context, id, message string) error {
	return s.finish(id, bson.M{
		"status":      string(StatusFailed),
		"error":       message,
		"finished_at": time.Now().UTC(),
	})
}

// finish applies a terminal update and clears the input bytes.
func (s *MongoStore) finish(id string, set bson.M) error {
	ctx, cancel := jobCtx()
	defer cancel()
	res, err := s.coll.UpdateOne(ctx,
		bson.M{"job_id": id},
		bson.M{"$set": set, "$unset": bson.M{"data": ""}})
	if err != nil {
		return fmt.Errorf("jobs/mongo: finish: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MongoStore) Get(_ context.Context, ownerID, id string) (*Job, error) {
	ctx, cancel := jobCtx()
	defer cancel()
	var doc jobDoc
	err := s.coll.FindOne(ctx,
		bson.M{"job_id": id, "owner_id": ownerID},
		options.FindOne().SetProjection(bson.M{"data": 0}),
	).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("jobs/mongo: get: %w", err)
	}
	return doc.toJob(), nil
}

func (s *MongoStore) List(_ context.Context, ownerID string) ([]*Job, error) {
	ctx, cancel := jobCtx()
	defer cancel()
	cur, err := s.coll.Find(ctx,
		bson.M{"owner_id": ownerID},
		options.Find().
			SetSort(bson.D{{Key: "created_at", Value: -1}}).
			SetProjection(bson.M{"data": 0}).
			SetLimit(200))
	if err != nil {
		return nil, fmt.Errorf("jobs/mongo: list: %w", err)
	}
	defer cur.Close(ctx)
	out := []*Job{}
	for cur.Next(ctx) {
		var d jobDoc
		if err := cur.Decode(&d); err != nil {
			continue
		}
		out = append(out, d.toJob())
	}
	return out, nil
}
