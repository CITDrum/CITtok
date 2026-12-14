package admin

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/CITDrum/CITtok/internal/db"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return &Store{DB: d, TTL: time.Hour}
}

func TestPasscode(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	if err := s.CheckPasscode(ctx, "anything"); !errors.Is(err, ErrNoPasscode) {
		t.Fatalf("before init: got %v, want ErrNoPasscode", err)
	}
	if err := s.SetPasscode(ctx, "short"); !errors.Is(err, ErrShortPasscode) {
		t.Fatalf("short passcode: got %v", err)
	}
	if err := s.SetPasscode(ctx, "correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPasscode(ctx, "correct horse"); err != nil {
		t.Fatalf("right passcode rejected: %v", err)
	}
	if err := s.CheckPasscode(ctx, "wrong horse"); !errors.Is(err, ErrWrongPasscode) {
		t.Fatalf("wrong passcode: got %v", err)
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return now }

	tok, _, err := s.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.ValidSession(ctx, tok); !ok {
		t.Fatal("new session not valid")
	}
	if ok, _ := s.ValidSession(ctx, "nope"); ok {
		t.Fatal("unknown token valid")
	}

	now = now.Add(2 * time.Hour)
	if ok, _ := s.ValidSession(ctx, tok); ok {
		t.Fatal("expired session still valid")
	}

	tok2, _, _ := s.NewSession(ctx)
	if err := s.SetPasscode(ctx, "a new passcode"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.ValidSession(ctx, tok2); ok {
		t.Fatal("changing the passcode must sign out existing sessions")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := &Limiter{Max: 2, Window: time.Minute, Now: func() time.Time { return now }}
	if !l.Allow("a") || !l.Allow("a") {
		t.Fatal("first two attempts should pass")
	}
	if l.Allow("a") {
		t.Fatal("third attempt should be blocked")
	}
	if !l.Allow("b") {
		t.Fatal("other clients are independent")
	}
	now = now.Add(2 * time.Minute)
	if !l.Allow("a") {
		t.Fatal("window should reset")
	}
}
