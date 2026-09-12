// Account persistence for the MongoDB store: users, sessions, user-owned API
// keys, and per-user parse counts. Implements account.Store.
package mongostore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/cognita/cognita/internal/account"
)

func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// EnsureIndexes creates the uniqueness/TTL/lookup indexes the account layer
// relies on. Best-effort: callers may ignore the error on startup since the
// store still functions (just without the DB-enforced guarantees).
func (s *Store) EnsureIndexes(ctx context.Context) error {
	_, err := s.userColl.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "email", Value: 1}},
		Options: options.Index().SetUnique(true),
	})
	if err != nil {
		return fmt.Errorf("mongostore: user index: %w", err)
	}
	if _, err := s.coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "key_hash", Value: 1}},
		Options: options.Index().SetUnique(true).SetSparse(true),
	}); err != nil {
		return fmt.Errorf("mongostore: key_hash index: %w", err)
	}
	if _, err := s.sessionColl.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "token_hash", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
	}); err != nil {
		return fmt.Errorf("mongostore: session index: %w", err)
	}
	if _, err := s.parseColl.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "user_id", Value: 1}, {Key: "at", Value: 1}},
	}); err != nil {
		return fmt.Errorf("mongostore: parse index: %w", err)
	}
	return nil
}

// --- users ---

type userDoc struct {
	ID           primitive.ObjectID `bson:"_id"`
	Email        string             `bson:"email"`
	PasswordHash string             `bson:"password_hash"`
	CreatedAt    time.Time          `bson:"created_at"`
}

func (d userDoc) toUser() account.User {
	return account.User{ID: d.ID.Hex(), Email: d.Email, CreatedAt: d.CreatedAt}
}

func (s *Store) CreateUser(ctx context.Context, email, passwordHash string) (account.User, error) {
	now := time.Now().UTC()
	res, err := s.userColl.InsertOne(ctx, bson.M{
		"email":         email,
		"password_hash": passwordHash,
		"created_at":    now,
	})
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return account.User{}, account.ErrEmailTaken
		}
		return account.User{}, fmt.Errorf("mongostore: create user: %w", err)
	}
	id, _ := res.InsertedID.(primitive.ObjectID)
	return account.User{ID: id.Hex(), Email: email, CreatedAt: now}, nil
}

func (s *Store) CreateOAuthUser(ctx context.Context, email, provider, sub string) (account.User, error) {
	now := time.Now().UTC()
	res, err := s.userColl.InsertOne(ctx, bson.M{
		"email":          email,
		"password_hash":  "",
		"oauth_provider": provider,
		"oauth_sub":      sub,
		"created_at":     now,
	})
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return account.User{}, account.ErrEmailTaken
		}
		return account.User{}, fmt.Errorf("mongostore: create oauth user: %w", err)
	}
	id, _ := res.InsertedID.(primitive.ObjectID)
	return account.User{ID: id.Hex(), Email: email, CreatedAt: now}, nil
}

func (s *Store) UserByEmail(ctx context.Context, email string) (account.User, string, error) {
	var d userDoc
	err := s.userColl.FindOne(ctx, bson.M{"email": email}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return account.User{}, "", account.ErrNotFound
	}
	if err != nil {
		return account.User{}, "", fmt.Errorf("mongostore: user by email: %w", err)
	}
	return d.toUser(), d.PasswordHash, nil
}

func (s *Store) UserByID(ctx context.Context, id string) (account.User, error) {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return account.User{}, account.ErrNotFound
	}
	var d userDoc
	err = s.userColl.FindOne(ctx, bson.M{"_id": oid}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return account.User{}, account.ErrNotFound
	}
	if err != nil {
		return account.User{}, fmt.Errorf("mongostore: user by id: %w", err)
	}
	return d.toUser(), nil
}

// --- sessions ---

func (s *Store) CreateSession(ctx context.Context, tokenHash, userID string, expires time.Time) error {
	_, err := s.sessionColl.InsertOne(ctx, bson.M{
		"token_hash": tokenHash,
		"user_id":    userID,
		"expires_at": expires,
		"created_at": time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("mongostore: create session: %w", err)
	}
	return nil
}

func (s *Store) UserIDBySession(ctx context.Context, tokenHash string) (string, error) {
	var d struct {
		UserID    string    `bson:"user_id"`
		ExpiresAt time.Time `bson:"expires_at"`
	}
	err := s.sessionColl.FindOne(ctx, bson.M{"token_hash": tokenHash}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", account.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("mongostore: session lookup: %w", err)
	}
	if time.Now().After(d.ExpiresAt) {
		return "", account.ErrNotFound
	}
	return d.UserID, nil
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	res, err := s.sessionColl.DeleteOne(ctx, bson.M{"token_hash": tokenHash})
	if err != nil {
		return fmt.Errorf("mongostore: delete session: %w", err)
	}
	if res.DeletedCount == 0 {
		return account.ErrNotFound
	}
	return nil
}

// --- keys ---

type keyDoc struct {
	ID        primitive.ObjectID `bson:"_id"`
	Name      string             `bson:"name"`
	Prefix    string             `bson:"prefix"`
	CreatedAt time.Time          `bson:"created_at"`
	Revoked   bool               `bson:"revoked"`
}

func (s *Store) CreateKey(ctx context.Context, k account.Key, keyHash string) (account.Key, error) {
	res, err := s.coll.InsertOne(ctx, bson.M{
		"user_id":    k.UserID,
		"name":       k.Name,
		"prefix":     k.Prefix,
		"key_hash":   keyHash,
		"created_at": k.CreatedAt,
		"revoked":    false,
	})
	if err != nil {
		return account.Key{}, fmt.Errorf("mongostore: create key: %w", err)
	}
	id, _ := res.InsertedID.(primitive.ObjectID)
	k.ID = id.Hex()
	return k, nil
}

func (s *Store) ListKeys(ctx context.Context, userID string) ([]account.Key, error) {
	cur, err := s.coll.Find(ctx, bson.M{"user_id": userID},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("mongostore: list keys: %w", err)
	}
	defer cur.Close(ctx)
	keys := []account.Key{}
	for cur.Next(ctx) {
		var d keyDoc
		if err := cur.Decode(&d); err != nil {
			return nil, fmt.Errorf("mongostore: decode key: %w", err)
		}
		keys = append(keys, account.Key{
			ID:        d.ID.Hex(),
			UserID:    userID,
			Name:      d.Name,
			Prefix:    d.Prefix,
			CreatedAt: d.CreatedAt,
			Revoked:   d.Revoked,
		})
	}
	return keys, cur.Err()
}

func (s *Store) RevokeKey(ctx context.Context, userID, keyID string) error {
	oid, err := primitive.ObjectIDFromHex(keyID)
	if err != nil {
		return account.ErrNotFound
	}
	res, err := s.coll.UpdateOne(ctx,
		bson.M{"_id": oid, "user_id": userID},
		bson.M{"$set": bson.M{"revoked": true}})
	if err != nil {
		return fmt.Errorf("mongostore: revoke key: %w", err)
	}
	if res.MatchedCount == 0 {
		return account.ErrNotFound
	}
	return nil
}

func (s *Store) UserIDByKeyHash(ctx context.Context, keyHash string) (string, error) {
	var d struct {
		UserID string `bson:"user_id"`
	}
	err := s.coll.FindOne(ctx,
		bson.M{"key_hash": keyHash, "revoked": bson.M{"$ne": true}},
		options.FindOne().SetProjection(bson.M{"user_id": 1})).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) || d.UserID == "" {
		return "", account.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("mongostore: user by key hash: %w", err)
	}
	return d.UserID, nil
}

// --- usage ---

func (s *Store) CountUserParsesSince(ctx context.Context, userID string, since time.Time) (int, error) {
	n, err := s.parseColl.CountDocuments(ctx, bson.M{
		"user_id": userID,
		"at":      bson.M{"$gte": since},
	})
	if err != nil {
		return 0, fmt.Errorf("mongostore: count parses: %w", err)
	}
	return int(n), nil
}
