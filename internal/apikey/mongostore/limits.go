package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/cognita/cognita/internal/account"
)

// UsageCount returns the current daily count for a rate-limit subject (an API
// key or a user), 0 when none has been recorded yet.
func (s *Store) UsageCount(ctx context.Context, subject, day string) (int, error) {
	var d struct {
		Count int `bson:"count"`
	}
	err := s.limitsColl.FindOne(ctx, bson.M{"_id": subject + ":" + day}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("mongostore: usage count: %w", err)
	}
	return d.Count, nil
}

// IncrementUsage atomically bumps the subject's daily counter in the limits
// collection, upserting the document with identifying info (owner user id and,
// for API keys, the masked prefix) so the row is self-describing.
func (s *Store) IncrementUsage(ctx context.Context, e account.UsageEvent) error {
	id := e.Subject + ":" + e.Day
	set := bson.M{
		"subject":    e.Subject,
		"day":        e.Day,
		"user_id":    e.UserID,
		"updated_at": time.Now().UTC(),
	}
	if e.KeyHash != "" {
		set["subject_type"] = "key"
		var kd struct {
			Prefix string `bson:"prefix"`
		}
		if err := s.coll.FindOne(ctx, bson.M{"key_hash": e.KeyHash},
			options.FindOne().SetProjection(bson.M{"prefix": 1})).Decode(&kd); err == nil {
			set["api_key"] = kd.Prefix
		}
	} else {
		set["subject_type"] = "user"
	}
	_, err := s.limitsColl.UpdateOne(ctx,
		bson.M{"_id": id},
		bson.M{"$set": set, "$inc": bson.M{"count": 1}, "$setOnInsert": bson.M{"created_at": time.Now().UTC()}},
		options.Update().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("mongostore: increment usage: %w", err)
	}
	return nil
}
