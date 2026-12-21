package accounts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTOTPMatchesTheRFC(t *testing.T) {
	// RFC 6238, appendix B, SHA-1: at 59 s the 8-digit code is 94287082.
	key := []byte("12345678901234567890")
	if got := totp(key, 59/30); got != "287082" {
		t.Errorf("code = %s", got)
	}
	if got := totp(key, 1111111109/30); got != "081804" {
		t.Errorf("code = %s", got)
	}
}

func TestTwoStepSignIn(t *testing.T) {
	ctx := context.Background()
	s := fast(t)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	if _, err := s.Add(ctx, "ana", "ana has a long password", RoleMember); err != nil {
		t.Fatal(err)
	}
	codeAt := func(secret string, at time.Time) string {
		key, err := b32.DecodeString(secret)
		if err != nil {
			t.Fatal(err)
		}
		return totp(key, at.Unix()/30)
	}

	setup, err := s.BeginTwoStep(ctx, "ana")
	if err != nil || len(setup.Secret) != 32 || !strings.HasPrefix(setup.URI, "otpauth://totp/Aether:ana?") {
		t.Fatalf("setup = %+v, %v", setup, err)
	}
	// Until a code confirms it, the password alone still signs in.
	if u, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", ""); err != nil || u.TwoStep {
		t.Fatalf("before enabling: %+v, %v", u, err)
	}
	if _, err := s.EnableTwoStep(ctx, "ana", "000000"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("a wrong code enabled it: %v", err)
	}
	codes, err := s.EnableTwoStep(ctx, "ana", codeAt(setup.Secret, now))
	if err != nil || len(codes) != 10 {
		t.Fatalf("enable: %v, %v", codes, err)
	}

	// Now the password needs a code, and a wrong password says nothing of it.
	if _, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", ""); !errors.Is(err, ErrCodeNeeded) {
		t.Errorf("no code: %v", err)
	}
	if _, err := s.VerifyWithCode(ctx, "ana", "wrong password here", ""); !errors.Is(err, ErrBadLogin) {
		t.Errorf("wrong password: %v", err)
	}
	// The code used to enable it is not taken again; the next one is.
	if _, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", codeAt(setup.Secret, now)); !errors.Is(err, ErrBadCode) {
		t.Errorf("a code taken twice: %v", err)
	}
	now = now.Add(30 * time.Second)
	if u, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", codeAt(setup.Secret, now)); err != nil || !u.TwoStep {
		t.Errorf("the next code: %+v, %v", u, err)
	}
	// A code from a clock 30 s behind is taken; 90 s behind is not.
	now = now.Add(2 * time.Minute)
	if _, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", codeAt(setup.Secret, now.Add(-30*time.Second))); err != nil {
		t.Errorf("a code one step behind: %v", err)
	}
	now = now.Add(5 * time.Minute)
	if _, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", codeAt(setup.Secret, now.Add(-90*time.Second))); !errors.Is(err, ErrBadCode) {
		t.Errorf("a stale code: %v", err)
	}

	// A recovery code works once, written in capitals or not.
	if _, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", strings.ToUpper(codes[3])); err != nil {
		t.Errorf("a recovery code: %v", err)
	}
	if _, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", codes[3]); !errors.Is(err, ErrBadCode) {
		t.Errorf("a recovery code used twice: %v", err)
	}
	if left, err := s.RecoveryLeft(ctx, "ana"); err != nil || left != 9 {
		t.Errorf("recovery codes left = %d, %v", left, err)
	}

	if err := s.DisableTwoStep(ctx, "ana"); err != nil {
		t.Fatal(err)
	}
	if u, err := s.VerifyWithCode(ctx, "ana", "ana has a long password", ""); err != nil || u.TwoStep {
		t.Errorf("after disabling: %+v, %v", u, err)
	}
}
