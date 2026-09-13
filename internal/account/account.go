// Package account provides user accounts, session auth, self-service API-key
// issuance, and per-user daily parse limits for the Cognita server. Business
// logic lives here; persistence is delegated to a Store implementation (the
// MongoDB one is in internal/apikey/mongostore) so this package stays
// storage-agnostic.
//
// Security notes:
//   - Passwords are hashed with bcrypt; plaintext never leaves the request.
//   - Session tokens and API keys are stored as SHA-256 hashes, so a database
//     leak does not expose usable credentials. The raw value is returned to
//     the client exactly once, at creation.
package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Sentinel errors the API layer maps to HTTP statuses.
var (
	ErrEmailTaken         = errors.New("email already registered")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrInvalidEmail       = errors.New("invalid email address")
	ErrWeakPassword       = errors.New("password must be at least 8 characters")
	ErrNotFound           = errors.New("not found")
)

const (
	emailMax    = 254
	passwordMin = 8
	// DefaultDailyLimit is the number of successful parses allowed per user
	// per UTC day.
	DefaultDailyLimit = 4
)

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// User is a registered account. It never carries the password hash.
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

// Key is a user-owned API key. The raw secret is only ever returned from
// CreateKey; listings expose the masked Prefix.
type Key struct {
	ID        string    `json:"id"`
	UserID    string    `json:"-"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	CreatedAt time.Time `json:"created_at"`
	Revoked   bool      `json:"revoked"`
}

// Store is the persistence contract backing the account service.
type Store interface {
	CreateUser(ctx context.Context, email, passwordHash string) (User, error)       // ErrEmailTaken on duplicate
	CreateOAuthUser(ctx context.Context, email, provider, sub string) (User, error) // passwordless account; ErrEmailTaken on duplicate
	UserByEmail(ctx context.Context, email string) (User, string, error)            // returns user + password hash; ErrNotFound
	UserByID(ctx context.Context, id string) (User, error)                          // ErrNotFound

	CreateSession(ctx context.Context, tokenHash, userID string, expires time.Time) error
	UserIDBySession(ctx context.Context, tokenHash string) (string, error) // ErrNotFound if missing/expired
	DeleteSession(ctx context.Context, tokenHash string) error

	CreateKey(ctx context.Context, k Key, keyHash string) (Key, error)
	ListKeys(ctx context.Context, userID string) ([]Key, error)
	RevokeKey(ctx context.Context, userID, keyID string) error
	UserIDByKeyHash(ctx context.Context, keyHash string) (string, error) // ErrNotFound if not a live user key

	CountUserParsesSince(ctx context.Context, userID string, since time.Time) (int, error)

	// Daily rate-limit counters, keyed by an opaque subject ("key:<hash>" or
	// "user:<id>") and a UTC day ("2006-01-02"), stored in the limits
	// collection.
	UsageCount(ctx context.Context, subject, day string) (int, error)
	IncrementUsage(ctx context.Context, e UsageEvent) error
}

// UsageEvent records one unit of daily usage for a rate-limit subject.
type UsageEvent struct {
	// Subject is the bucket id: "key:<hash>" for API-key usage, "user:<id>"
	// for console/session usage.
	Subject string
	// UserID is the owning account (the key's owner, or the session user).
	UserID string
	// KeyHash is set for key subjects so the store can denormalize the key's
	// masked prefix onto the counter row.
	KeyHash string
	// Day is the UTC day the usage falls in ("2006-01-02").
	Day string
}

// Service wires the storage layer to the account operations.
type Service struct {
	store      Store
	sessionTTL time.Duration
	dailyLimit int
}

// New builds a Service with sensible defaults (30-day sessions, 4 parses/day).
func New(store Store) *Service {
	return &Service{store: store, sessionTTL: 30 * 24 * time.Hour, dailyLimit: DefaultDailyLimit}
}

// DailyLimit reports the per-user daily parse cap.
func (s *Service) DailyLimit() int { return s.dailyLimit }

// Signup creates an account and starts a session, returning the user and a
// raw session token.
func (s *Service) Signup(ctx context.Context, email, password string) (User, string, error) {
	email = normalizeEmail(email)
	if !validEmail(email) {
		return User{}, "", ErrInvalidEmail
	}
	if len(password) < passwordMin {
		return User{}, "", ErrWeakPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, "", fmt.Errorf("account: hash password: %w", err)
	}
	u, err := s.store.CreateUser(ctx, email, string(hash))
	if err != nil {
		return User{}, "", err
	}
	token, err := s.startSession(ctx, u.ID)
	return u, token, err
}

// Login verifies credentials and starts a session. It returns
// ErrInvalidCredentials for both unknown emails and bad passwords so callers
// cannot enumerate accounts.
func (s *Service) Login(ctx context.Context, email, password string) (User, string, error) {
	email = normalizeEmail(email)
	u, hash, err := s.store.UserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Spend a comparison anyway to blunt timing enumeration.
			_ = bcrypt.CompareHashAndPassword([]byte("$2a$10$invalidinvalidinvalidinvalidinvalidinvalidinvalidinv"), []byte(password))
			return User{}, "", ErrInvalidCredentials
		}
		return User{}, "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return User{}, "", ErrInvalidCredentials
	}
	token, err := s.startSession(ctx, u.ID)
	return u, token, err
}

// UpsertOAuthUser logs in (or creates) a passwordless account for a verified
// third-party identity (e.g. Google) and starts a session. The caller is
// responsible for verifying the identity before calling this.
func (s *Service) UpsertOAuthUser(ctx context.Context, email, provider, sub string) (User, string, error) {
	email = normalizeEmail(email)
	if !validEmail(email) {
		return User{}, "", ErrInvalidEmail
	}
	u, _, err := s.store.UserByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		u, err = s.store.CreateOAuthUser(ctx, email, provider, sub)
		if err != nil {
			return User{}, "", err
		}
	} else if err != nil {
		return User{}, "", err
	}
	token, err := s.startSession(ctx, u.ID)
	return u, token, err
}

// Logout invalidates a session token (best effort; empty token is a no-op).
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	err := s.store.DeleteSession(ctx, hashSecret(token))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Authenticate resolves a raw session token to its user. Returns ErrNotFound
// for missing/expired sessions.
func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrNotFound
	}
	uid, err := s.store.UserIDBySession(ctx, hashSecret(token))
	if err != nil {
		return User{}, err
	}
	return s.store.UserByID(ctx, uid)
}

// CreateKey mints a new API key for a user, storing only its hash. The raw
// key is returned exactly once.
func (s *Service) CreateKey(ctx context.Context, userID, name string) (Key, string, error) {
	raw := "cog_" + randomToken(24)
	k := Key{
		UserID:    userID,
		Name:      strings.TrimSpace(name),
		Prefix:    raw[:8] + "…" + raw[len(raw)-4:],
		CreatedAt: time.Now().UTC(),
	}
	stored, err := s.store.CreateKey(ctx, k, hashSecret(raw))
	if err != nil {
		return Key{}, "", err
	}
	return stored, raw, nil
}

// RotateKey enforces a single active API key per account: it revokes every
// currently-active key the user holds, then issues a fresh one. The raw key is
// returned exactly once. Because the daily parse limit is per account (shared
// across a user's keys), one rotatable key is the whole model — there is no
// value in juggling several.
func (s *Service) RotateKey(ctx context.Context, userID, name string) (Key, string, error) {
	existing, err := s.store.ListKeys(ctx, userID)
	if err != nil {
		return Key{}, "", err
	}
	for _, k := range existing {
		if !k.Revoked {
			if err := s.store.RevokeKey(ctx, userID, k.ID); err != nil {
				return Key{}, "", err
			}
		}
	}
	if strings.TrimSpace(name) == "" {
		name = "Default"
	}
	return s.CreateKey(ctx, userID, name)
}

// ListKeys returns a user's live and revoked keys (masked).
func (s *Service) ListKeys(ctx context.Context, userID string) ([]Key, error) {
	return s.store.ListKeys(ctx, userID)
}

// RevokeKey marks one of the user's keys revoked.
func (s *Service) RevokeKey(ctx context.Context, userID, keyID string) error {
	return s.store.RevokeKey(ctx, userID, keyID)
}

// UserForKey resolves the owning user id for a presented API key. An empty
// id (with nil error) means the key is not a user key — e.g. a legacy
// operator key — and is therefore not subject to the per-user daily limit.
func (s *Service) UserForKey(ctx context.Context, apiKey string) (string, error) {
	uid, err := s.store.UserIDByKeyHash(ctx, hashSecret(apiKey))
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return uid, err
}

// resolveOwner determines the account the daily quota is charged to. Both an
// API key and a session resolve to the owning user, so the ENFORCED bucket is
// per account: it cannot be reset by rotating the key or minting new keys, and
// the console (session) and the account's key(s) draw from the same daily cap.
// Operator/legacy keys with no owner are unlimited (ok=false).
func (s *Service) resolveOwner(ctx context.Context, apiKey, userID string) (owner string, ok bool) {
	if apiKey != "" {
		owner, _ = s.UserForKey(ctx, apiKey)
		if owner == "" {
			return "", false // operator/legacy key — not rate-limited
		}
		return owner, true
	}
	if userID != "" {
		return userID, true
	}
	return "", false
}

// UsageToday reports today's usage and the configured limit for the account
// behind the request (the API key's owner, or the session user). A zero limit
// means "not limited" (no subject, or accounts disabled).
func (s *Service) UsageToday(ctx context.Context, apiKey, userID string) (used, limit int, err error) {
	owner, ok := s.resolveOwner(ctx, apiKey, userID)
	if !ok {
		return 0, 0, nil
	}
	used, err = s.store.UsageCount(ctx, "user:"+owner, utcDay())
	return used, s.dailyLimit, err
}

// RecordUsage charges one parse to the account's daily quota. The enforced
// counter is per account ("user:<owner>") so rotating keys can't earn a fresh
// allowance; a per-key row ("key:<hash>") is also kept for visibility.
func (s *Service) RecordUsage(ctx context.Context, apiKey, userID string) error {
	owner, ok := s.resolveOwner(ctx, apiKey, userID)
	if !ok {
		return nil
	}
	day := utcDay()
	if err := s.store.IncrementUsage(ctx, UsageEvent{Subject: "user:" + owner, UserID: owner, Day: day}); err != nil {
		return err
	}
	if apiKey != "" {
		// Best-effort per-key breakdown; never blocks the request.
		_ = s.store.IncrementUsage(ctx, UsageEvent{Subject: "key:" + hashSecret(apiKey), UserID: owner, KeyHash: hashSecret(apiKey), Day: day})
	}
	return nil
}

func (s *Service) startSession(ctx context.Context, userID string) (string, error) {
	token := randomToken(32)
	if err := s.store.CreateSession(ctx, hashSecret(token), userID, time.Now().Add(s.sessionTTL)); err != nil {
		return "", err
	}
	return token, nil
}

// --- helpers ---

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validEmail(email string) bool {
	return len(email) > 0 && len(email) <= emailMax && emailRe.MatchString(email)
}

func randomToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic("account: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func utcMidnight() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// utcDay is the current UTC calendar day, the window key for rate limits.
func utcDay() string {
	return time.Now().UTC().Format("2006-01-02")
}
