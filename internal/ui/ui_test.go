package ui

import (
	"testing"
	"time"
)

func TestExpiryAndBounds(t *testing.T) {
	s := NewSessions()
	now := time.Now()
	s.now = func() time.Time { return now }

	code := s.NewCode(false)
	now = now.Add(codeLifetime)
	if _, ok := s.Redeem(code); ok {
		t.Fatal("redeemed an expired code")
	}
	session, ok := s.Redeem(s.NewCode(false))
	if _, valid := s.Check(session); !ok || !valid {
		t.Fatal("could not sign in")
	}
	now = now.Add(sessionLifetime)
	if _, valid := s.Check(session); valid {
		t.Fatal("session did not expire")
	}
	if admin, _ := s.Check(session); admin {
		t.Fatal("an ordinary session is not an admin")
	}
	privileged, _ := s.Redeem(s.NewCode(true))
	if admin, ok := s.Check(privileged); !admin || !ok {
		t.Fatal("admin session")
	}
	for range maxEntries * 2 {
		now = now.Add(time.Millisecond)
		s.NewCode(false)
	}
	if len(s.codes) > maxEntries {
		t.Fatalf("%d codes kept", len(s.codes))
	}
}
