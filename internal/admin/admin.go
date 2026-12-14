// Package admin handles the single admin passcode and admin sessions.
// CITtok has no user accounts: the passcode is the only credential.
package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/CITDrum/CITtok/internal/db"
)

const passcodeKey = "admin_passcode_hash"

// MinPasscodeLen is the shortest passcode accepted.
const MinPasscodeLen = 8

var (
	// ErrNoPasscode means `cittok init` has not been run yet.
	ErrNoPasscode = errors.New("admin passcode is not set; run `cittok init`")
	// ErrWrongPasscode means the passcode did not match.
	ErrWrongPasscode = errors.New("wrong passcode")
	// ErrShortPasscode means the new passcode is too short.
	ErrShortPasscode = errors.New("passcode must be at least 8 characters")
)

// Store wraps the database for passcode and session operations.
type Store struct {
	DB  *sql.DB
	TTL time.Duration
	Now func() time.Time
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// HasPasscode reports whether a passcode has been set.
func (s *Store) HasPasscode(ctx context.Context) (bool, error) {
	_, ok, err := db.GetSetting(ctx, s.DB, passcodeKey)
	return ok, err
}

// SetPasscode hashes and stores a new passcode, and signs out every session.
func (s *Store) SetPasscode(ctx context.Context, passcode string) error {
	if len(passcode) < MinPasscodeLen {
		return ErrShortPasscode
	}
	h, err := bcrypt.GenerateFromPassword([]byte(passcode), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if err := db.SetSetting(ctx, s.DB, passcodeKey, string(h)); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM admin_sessions`); err != nil {
		return err
	}
	return db.Audit(ctx, s.DB, "passcode_changed", "", "")
}

// CheckPasscode compares passcode with the stored hash.
func (s *Store) CheckPasscode(ctx context.Context, passcode string) error {
	h, ok, err := db.GetSetting(ctx, s.DB, passcodeKey)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoPasscode
	}
	if bcrypt.CompareHashAndPassword([]byte(h), []byte(passcode)) != nil {
		return ErrWrongPasscode
	}
	return nil
}

// NewSession creates a session and returns the raw token for the cookie.
// Only a hash of the token is stored.
func (s *Store) NewSession(ctx context.Context) (token string, expires time.Time, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	now := s.now()
	expires = now.Add(s.TTL)
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO admin_sessions (token_hash, created_at, expires_at) VALUES (?, ?, ?)`,
		hashToken(token), now.Unix(), expires.Unix())
	if err != nil {
		return "", time.Time{}, err
	}
	// Opportunistically clear expired sessions.
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM admin_sessions WHERE expires_at < ?`, now.Unix())
	return token, expires, nil
}

// ValidSession reports whether token belongs to an unexpired session.
func (s *Store) ValidSession(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	var n int
	err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM admin_sessions WHERE token_hash = ? AND expires_at > ?`,
		hashToken(token), s.now().Unix()).Scan(&n)
	return n > 0, err
}

// EndSession deletes the session for token.
func (s *Store) EndSession(ctx context.Context, token string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = ?`, hashToken(token))
	return err
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// Limiter is a small fixed-window rate limiter keyed by client address,
// used to slow down passcode guessing.
type Limiter struct {
	Max    int
	Window time.Duration
	Now    func() time.Time

	mu   sync.Mutex
	hits map[string]window
}

type window struct {
	start time.Time
	count int
}

// Allow records an attempt for key and reports whether it is within the limit.
func (l *Limiter) Allow(key string) bool {
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = map[string]window{}
	}
	w := l.hits[key]
	if now.Sub(w.start) > l.Window {
		w = window{start: now}
	}
	w.count++
	l.hits[key] = w
	if len(l.hits) > 10000 { // keep memory bounded
		for k, v := range l.hits {
			if now.Sub(v.start) > l.Window {
				delete(l.hits, k)
			}
		}
	}
	return w.count <= l.Max
}
