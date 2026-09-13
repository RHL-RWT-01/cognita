package account

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"
)

// fakeStore is an in-memory Store for exercising the service logic.
type fakeStore struct {
	usersByEmail map[string]struct {
		user User
		hash string
	}
	usersByID map[string]User
	sessions  map[string]sessionRec
	keyOwner  map[string]string // keyHash -> userID
	keysByID  map[string][]Key  // userID -> keys
	parses    map[string][]time.Time
	usage     map[string]int // subject:day -> count
	seq       int
}

type sessionRec struct {
	userID  string
	expires time.Time
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		usersByEmail: map[string]struct {
			user User
			hash string
		}{},
		usersByID: map[string]User{},
		sessions:  map[string]sessionRec{},
		keyOwner:  map[string]string{},
		keysByID:  map[string][]Key{},
		parses:    map[string][]time.Time{},
		usage:     map[string]int{},
	}
}

func (f *fakeStore) UsageCount(_ context.Context, subject, day string) (int, error) {
	return f.usage[subject+":"+day], nil
}

func (f *fakeStore) IncrementUsage(_ context.Context, e UsageEvent) error {
	f.usage[e.Subject+":"+e.Day]++
	return nil
}

func (f *fakeStore) id() string { f.seq++; return "id" + strconv.Itoa(f.seq) }

func (f *fakeStore) CreateUser(_ context.Context, email, hash string) (User, error) {
	if _, ok := f.usersByEmail[email]; ok {
		return User{}, ErrEmailTaken
	}
	u := User{ID: f.id(), Email: email, CreatedAt: time.Now().UTC()}
	f.usersByEmail[email] = struct {
		user User
		hash string
	}{u, hash}
	f.usersByID[u.ID] = u
	return u, nil
}

func (f *fakeStore) CreateOAuthUser(_ context.Context, email, _, _ string) (User, error) {
	if _, ok := f.usersByEmail[email]; ok {
		return User{}, ErrEmailTaken
	}
	u := User{ID: f.id(), Email: email, CreatedAt: time.Now().UTC()}
	f.usersByEmail[email] = struct {
		user User
		hash string
	}{u, ""}
	f.usersByID[u.ID] = u
	return u, nil
}

func (f *fakeStore) UserByEmail(_ context.Context, email string) (User, string, error) {
	rec, ok := f.usersByEmail[email]
	if !ok {
		return User{}, "", ErrNotFound
	}
	return rec.user, rec.hash, nil
}

func (f *fakeStore) UserByID(_ context.Context, id string) (User, error) {
	u, ok := f.usersByID[id]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (f *fakeStore) CreateSession(_ context.Context, tokenHash, userID string, expires time.Time) error {
	f.sessions[tokenHash] = sessionRec{userID, expires}
	return nil
}

func (f *fakeStore) UserIDBySession(_ context.Context, tokenHash string) (string, error) {
	rec, ok := f.sessions[tokenHash]
	if !ok || time.Now().After(rec.expires) {
		return "", ErrNotFound
	}
	return rec.userID, nil
}

func (f *fakeStore) DeleteSession(_ context.Context, tokenHash string) error {
	if _, ok := f.sessions[tokenHash]; !ok {
		return ErrNotFound
	}
	delete(f.sessions, tokenHash)
	return nil
}

func (f *fakeStore) CreateKey(_ context.Context, k Key, keyHash string) (Key, error) {
	k.ID = f.id()
	f.keyOwner[keyHash] = k.UserID
	f.keysByID[k.UserID] = append(f.keysByID[k.UserID], k)
	return k, nil
}

func (f *fakeStore) ListKeys(_ context.Context, userID string) ([]Key, error) {
	return f.keysByID[userID], nil
}

func (f *fakeStore) RevokeKey(_ context.Context, userID, keyID string) error {
	for i, k := range f.keysByID[userID] {
		if k.ID == keyID {
			f.keysByID[userID][i].Revoked = true
			return nil
		}
	}
	return ErrNotFound
}

func (f *fakeStore) UserIDByKeyHash(_ context.Context, keyHash string) (string, error) {
	uid, ok := f.keyOwner[keyHash]
	if !ok {
		return "", ErrNotFound
	}
	return uid, nil
}

func (f *fakeStore) CountUserParsesSince(_ context.Context, userID string, since time.Time) (int, error) {
	n := 0
	for _, t := range f.parses[userID] {
		if !t.Before(since) {
			n++
		}
	}
	return n, nil
}

func TestSignupLoginAndSession(t *testing.T) {
	svc := New(newFakeStore())
	ctx := context.Background()

	u, token, err := svc.Signup(ctx, " Alice@Example.com ", "hunter2pass")
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if u.Email != "alice@example.com" {
		t.Fatalf("email not normalized: %q", u.Email)
	}
	got, err := svc.Authenticate(ctx, token)
	if err != nil || got.ID != u.ID {
		t.Fatalf("authenticate: %v got=%+v", err, got)
	}

	// Login with correct and wrong passwords.
	if _, _, err := svc.Login(ctx, "alice@example.com", "hunter2pass"); err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, _, err := svc.Login(ctx, "alice@example.com", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	if _, _, err := svc.Login(ctx, "nobody@example.com", "whatever"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown email should be ErrInvalidCredentials, got %v", err)
	}

	// Logout invalidates the session.
	if err := svc.Logout(ctx, token); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session should be gone, got %v", err)
	}
}

func TestSignupValidation(t *testing.T) {
	svc := New(newFakeStore())
	ctx := context.Background()
	if _, _, err := svc.Signup(ctx, "not-an-email", "longenough"); !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("expected ErrInvalidEmail, got %v", err)
	}
	if _, _, err := svc.Signup(ctx, "a@b.com", "short"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword, got %v", err)
	}
	if _, _, err := svc.Signup(ctx, "a@b.com", "goodpassword"); err != nil {
		t.Fatalf("valid signup: %v", err)
	}
	if _, _, err := svc.Signup(ctx, "a@b.com", "goodpassword"); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("expected ErrEmailTaken, got %v", err)
	}
}

func TestKeyIssuanceAndUserResolution(t *testing.T) {
	store := newFakeStore()
	svc := New(store)
	ctx := context.Background()

	u, _, _ := svc.Signup(ctx, "k@example.com", "password1")
	key, secret, err := svc.CreateKey(ctx, u.ID, "prod")
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	if len(secret) < 10 || secret[:4] != "cog_" {
		t.Fatalf("unexpected secret %q", secret)
	}
	if key.Name != "prod" || key.Prefix == "" {
		t.Fatalf("unexpected key %+v", key)
	}

	uid, err := svc.UserForKey(ctx, secret)
	if err != nil || uid != u.ID {
		t.Fatalf("UserForKey: %v uid=%q", err, uid)
	}
	// Unknown key resolves to empty (no user) with no error — not rate-limited.
	if uid, err := svc.UserForKey(ctx, "cog_unknown"); err != nil || uid != "" {
		t.Fatalf("unknown key should be ('',nil), got (%q,%v)", uid, err)
	}
}

func TestRotateKeyKeepsExactlyOneActive(t *testing.T) {
	store := newFakeStore()
	svc := New(store)
	ctx := context.Background()

	u, _, _ := svc.Signup(ctx, "rot@example.com", "password1")

	first, secret1, err := svc.RotateKey(ctx, u.ID, "")
	if err != nil {
		t.Fatalf("rotate 1: %v", err)
	}
	if first.Name != "Default" {
		t.Fatalf("empty name should default to Default, got %q", first.Name)
	}

	second, secret2, err := svc.RotateKey(ctx, u.ID, "prod")
	if err != nil {
		t.Fatalf("rotate 2: %v", err)
	}
	if secret1 == secret2 {
		t.Fatal("rotate must issue a new secret")
	}

	keys, _ := svc.ListKeys(ctx, u.ID)
	active := 0
	for _, k := range keys {
		if !k.Revoked {
			active++
			if k.ID != second.ID {
				t.Fatalf("the only active key should be the newest, got %+v", k)
			}
		}
	}
	if active != 1 {
		t.Fatalf("expected exactly 1 active key after rotate, got %d", active)
	}
}

func TestUsageAndDailyLimit(t *testing.T) {
	store := newFakeStore()
	svc := New(store)
	ctx := context.Background()

	u, _, _ := svc.Signup(ctx, "u@example.com", "password1")
	used, limit, err := svc.UsageToday(ctx, "", u.ID)
	if err != nil || used != 0 || limit != DefaultDailyLimit {
		t.Fatalf("initial usage: used=%d limit=%d err=%v", used, limit, err)
	}

	// Two console parses count against the user bucket.
	_ = svc.RecordUsage(ctx, "", u.ID)
	_ = svc.RecordUsage(ctx, "", u.ID)
	used, _, _ = svc.UsageToday(ctx, "", u.ID)
	if used != 2 {
		t.Fatalf("expected 2 parses today, got %d", used)
	}
}

// Rotating the API key must NOT reset the account's daily quota: the enforced
// counter is per owner, not per key hash.
func TestUsageSurvivesKeyRotation(t *testing.T) {
	store := newFakeStore()
	svc := New(store)
	ctx := context.Background()

	u, _, _ := svc.Signup(ctx, "rot@example.com", "password1")
	_, secret1, _ := svc.RotateKey(ctx, u.ID, "k1")

	// Spend the whole allowance via the API key.
	for i := 0; i < DefaultDailyLimit; i++ {
		if err := svc.RecordUsage(ctx, secret1, ""); err != nil {
			t.Fatalf("record usage: %v", err)
		}
	}
	used, limit, _ := svc.UsageToday(ctx, secret1, "")
	if used < limit {
		t.Fatalf("expected quota spent: used=%d limit=%d", used, limit)
	}

	// Rotate to a brand-new key and re-check under the NEW key: usage must
	// carry over (per-account), not reset to 0.
	_, secret2, _ := svc.RotateKey(ctx, u.ID, "k2")
	if secret1 == secret2 {
		t.Fatal("rotate should produce a new secret")
	}
	used2, _, _ := svc.UsageToday(ctx, secret2, "")
	if used2 != used {
		t.Fatalf("rotating the key must not reset usage: was %d, now %d", used, used2)
	}
	// And the console (user) view sees the same spent quota.
	usedConsole, _, _ := svc.UsageToday(ctx, "", u.ID)
	if usedConsole != used {
		t.Fatalf("console usage should match: %d vs %d", usedConsole, used)
	}
}
