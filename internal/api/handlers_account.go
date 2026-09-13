// Account, session, and self-service API-key HTTP handlers, plus the
// per-user daily parse-limit helpers. These routes authenticate with a
// session token (X-Session-Token or Authorization: Bearer <token>), not an
// API key, and are exempt from the API-key middleware.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cognita/cognita/internal/account"
)

// --- request/response shapes ---

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type authResponse struct {
	User         account.User `json:"user"`
	SessionToken string       `json:"session_token"`
}

type createKeyRequest struct {
	Name string `json:"name"`
}

type createKeyResponse struct {
	account.Key
	Secret string `json:"secret"` // the raw key, shown only once
}

type usageResponse struct {
	Used  int   `json:"used"`
	Limit int   `json:"limit"`
	Reset int64 `json:"reset"` // unix seconds of the next UTC midnight
}

type keysResponse struct {
	Keys  []account.Key `json:"keys"`
	Usage usageResponse `json:"usage"`
}

// --- handlers ---

func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	if !s.accountsEnabled(w) {
		return
	}
	var c credentials
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeError(w, badRequestf("invalid JSON body"))
		return
	}
	user, token, err := s.account.Signup(r.Context(), c.Email, c.Password)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, authResponse{User: user, SessionToken: token})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.accountsEnabled(w) {
		return
	}
	var c credentials
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeError(w, badRequestf("invalid JSON body"))
		return
	}
	user, token, err := s.account.Login(r.Context(), c.Email, c.Password)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, authResponse{User: user, SessionToken: token})
}

type googleAuthRequest struct {
	Email string `json:"email"`
	Sub   string `json:"sub"`
	Name  string `json:"name"`
}

// handleGoogleAuth logs in (or creates) a user for a Google identity that the
// trusted frontend has already verified. It is authorized by a shared bridge
// secret, not a session or API key.
func (s *Server) handleGoogleAuth(w http.ResponseWriter, r *http.Request) {
	if !s.accountsEnabled(w) {
		return
	}
	if s.oauthBridge == "" {
		writeError(w, &apiError{status: http.StatusNotFound, message: "google sign-in is not enabled on this server"})
		return
	}
	provided := r.Header.Get("X-OAuth-Bridge")
	if subtle.ConstantTimeCompare([]byte(provided), []byte(s.oauthBridge)) != 1 {
		writeError(w, &apiError{status: http.StatusUnauthorized, message: "unauthorized"})
		return
	}
	var req googleAuthRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, badRequestf("invalid JSON body"))
		return
	}
	user, token, err := s.account.UpsertOAuthUser(r.Context(), req.Email, "google", req.Sub)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, authResponse{User: user, SessionToken: token})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !s.accountsEnabled(w) {
		return
	}
	if err := s.account.Logout(r.Context(), sessionTokenFromRequest(r)); err != nil {
		writeAccountError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req createKeyRequest
	// Body is optional; ignore decode errors for an empty body.
	_ = json.NewDecoder(r.Body).Decode(&req)
	// Single active key per account: (re)issuing rotates — any existing active
	// key is revoked and replaced. The daily limit is per account, so one
	// rotatable key is the whole model.
	key, secret, err := s.account.RotateKey(r.Context(), user.ID, req.Name)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, createKeyResponse{Key: key, Secret: secret})
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	keys, err := s.account.ListKeys(r.Context(), user.ID)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	used, limit, err := s.account.UsageToday(r.Context(), "", user.ID)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, keysResponse{
		Keys:  keys,
		Usage: usageResponse{Used: used, Limit: limit, Reset: nextUTCMidnight().Unix()},
	})
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.account.RevokeKey(r.Context(), user.ID, r.PathValue("id")); err != nil {
		writeAccountError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	used, limit, err := s.account.UsageToday(r.Context(), "", user.ID)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usageResponse{Used: used, Limit: limit, Reset: nextUTCMidnight().Unix()})
}

// --- helpers ---

// accountsEnabled writes a 404 and returns false when accounts are disabled.
func (s *Server) accountsEnabled(w http.ResponseWriter) bool {
	if s.account == nil {
		writeError(w, &apiError{status: http.StatusNotFound, message: "accounts are not enabled on this server"})
		return false
	}
	return true
}

// requireUser resolves the session token to a user or writes a 401.
func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (account.User, bool) {
	if !s.accountsEnabled(w) {
		return account.User{}, false
	}
	user, err := s.account.Authenticate(r.Context(), sessionTokenFromRequest(r))
	if err != nil {
		writeError(w, &apiError{status: http.StatusUnauthorized, message: "sign in required"})
		return account.User{}, false
	}
	return user, true
}

func sessionTokenFromRequest(r *http.Request) string {
	if t := r.Header.Get("X-Session-Token"); t != "" {
		return t
	}
	if a := r.Header.Get("Authorization"); a != "" {
		if rest, ok := strings.CutPrefix(a, "Bearer "); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

func writeAccountError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, account.ErrEmailTaken):
		writeError(w, &apiError{status: http.StatusConflict, message: "that email is already registered"})
	case errors.Is(err, account.ErrInvalidEmail):
		writeError(w, &apiError{status: http.StatusBadRequest, message: "enter a valid email address"})
	case errors.Is(err, account.ErrWeakPassword):
		writeError(w, &apiError{status: http.StatusBadRequest, message: "password must be at least 8 characters"})
	case errors.Is(err, account.ErrInvalidCredentials):
		writeError(w, &apiError{status: http.StatusUnauthorized, message: "invalid email or password"})
	case errors.Is(err, account.ErrNotFound):
		writeError(w, &apiError{status: http.StatusNotFound, message: "not found"})
	default:
		writeError(w, err)
	}
}

// dailyLimitStatus reports the calling key's owner usage against the daily
// limit. It is a no-op (limit 0) when accounts are disabled, no key is
// present, or the key is not a user key (e.g. a legacy operator key).
func (s *Server) dailyLimitStatus(r *http.Request) (used, limit int, limited bool) {
	if s.account == nil {
		return 0, 0, false
	}
	// The limit is per API key for programmatic callers (SDKs), and per user
	// for console/session use. resolveSubject (in account) picks the bucket.
	apiKey := apiKeyFromContext(r.Context())
	userID := userIDFromContext(r.Context())
	if apiKey == "" && userID == "" {
		return 0, 0, false
	}
	used, limit, err := s.account.UsageToday(r.Context(), apiKey, userID)
	if err != nil || limit <= 0 {
		// Fail open on a counting error rather than blocking a paid request.
		return 0, 0, false
	}
	return used, limit, used >= limit
}

// enforceDailyLimit applies the caller's per-user daily parse budget on any
// endpoint that will consume a parse. It sets the X-RateLimit-* headers so
// every parse-consuming response advertises the budget, and when the budget is
// exhausted it writes a 429 and returns false (the caller must stop). It is a
// no-op returning true when accounts are disabled or the caller is not a user
// (limit == 0), so operator keys and unauthenticated deployments are unaffected.
//
// The budget is per account: a user's session (e.g. the playground) and all of
// their API keys draw from the same counter, so it cannot be bypassed by
// switching access method or minting more keys.
func (s *Server) enforceDailyLimit(w http.ResponseWriter, r *http.Request) bool {
	used, limit, limited := s.dailyLimitStatus(r)
	if limit <= 0 {
		return true
	}
	setRateLimitHeaders(w, used, limit)
	if limited {
		writeError(w, rateLimitError(limit))
		return false
	}
	return true
}

func setRateLimitHeaders(w http.ResponseWriter, used, limit int) {
	remaining := limit - used
	if remaining < 0 {
		remaining = 0
	}
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(nextUTCMidnight().Unix(), 10))
}

func rateLimitError(limit int) *apiError {
	return &apiError{
		status:  http.StatusTooManyRequests,
		message: fmt.Sprintf("daily parse limit reached (%d/day). Resets at 00:00 UTC.", limit),
	}
}

func nextUTCMidnight() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
}
