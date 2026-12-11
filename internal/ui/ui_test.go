package ui

import (
	"testing"
	"time"
)

func TestExpiryAndBounds(t *testing.T) {
	s := NewSessions()
	now := time.Now()
	s.now = func() time.Time { return now }

	code := s.NewCode()
	now = now.Add(codeLifetime)
	if _, ok := s.Redeem(code); ok {
		t.Fatal("redeemed an expired code")
	}
	session, ok := s.Redeem(s.NewCode())
	if !ok || !s.Valid(session) {
		t.Fatal("could not sign in")
	}
	now = now.Add(sessionLifetime)
	if s.Valid(session) {
		t.Fatal("session did not expire")
	}
	for range maxEntries * 2 {
		now = now.Add(time.Millisecond)
		s.NewCode()
	}
	if len(s.codes) > maxEntries {
		t.Fatalf("%d codes kept", len(s.codes))
	}
}
