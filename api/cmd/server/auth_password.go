package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 2
	argonMemKiB  = 64 * 1024
	argonThreads = 4
	argonKeyLen  = 32
	minPassLen   = 10
)

func hashPassword(password string) (string, error) {
	if len(password) < minPassLen {
		return "", fmt.Errorf("password must be at least %d characters", minPassLen)
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemKiB, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemKiB, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

func verifyPassword(password, encoded string) bool {
	if encoded == "" || password == "" {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var mem uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &t, &p); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, t, mem, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// POST /v1/auth/login — password-based sign-in for self-hosted deployments.
func (s *server) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "valid email and password required")
		return
	}
	email, ok := normalizeEmail(body.Email)
	if !ok || body.Password == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "valid email and password required")
		return
	}

	now := time.Now()
	if ok, err := s.store.bumpThrottle(r.Context(), otpThrottleKey("ip-login", clientIP(r)), s.cfg.OTPPerIPWindow, s.cfg.OTPPerIPLimit, now); err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	} else if !ok {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many sign-in attempts; try again later")
		return
	}

	u, err := s.store.getUserAuth(r.Context(), email)
	if err != nil || !verifyPassword(body.Password, u.PasswordHash) {
		writeErr(w, http.StatusUnauthorized, "bad_credentials", "incorrect email or password")
		return
	}

	token, err := s.store.createSession(r.Context(), u.ID, s.cfg.SessionExpiry)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	vault, err := s.store.getVault(r.Context(), u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionToken": token,
		"userId":       u.ID,
		"email":        u.Email,
		"role":         u.Role,
		"hasVault":     vault != nil,
	})
}

// POST /v1/auth/pairing-code — creates a short-lived single-use code for QR/mobile pairing.
func (s *server) handleCreatePairingCode(w http.ResponseWriter, r *http.Request, userID string) {
	code := randomToken(16)
	sum := sha256.Sum256([]byte(code))
	exp := time.Now().Add(10 * time.Minute)
	if err := s.store.createPairingToken(r.Context(), userID, hex.EncodeToString(sum[:]), exp); err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":      code,
		"expiresAt": exp.UTC().Format(time.RFC3339),
	})
}

// POST /v1/auth/pair — exchanges a single-use QR/pairing code for a device session token.
func (s *server) handlePairLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || strings.TrimSpace(body.Code) == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "pairing code required")
		return
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(body.Code)))
	userID, err := s.store.consumePairingToken(r.Context(), hex.EncodeToString(sum[:]), time.Now())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "bad_code", "pairing code invalid or expired")
		return
	}
	email, err := s.store.emailFor(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "unknown account")
		return
	}
	role, _ := s.store.roleFor(r.Context(), userID)
	token, err := s.store.createSession(r.Context(), userID, s.cfg.SessionExpiry)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	vault, err := s.store.getVault(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionToken": token,
		"userId":       userID,
		"email":        email,
		"role":         role,
		"hasVault":     vault != nil,
	})
}
