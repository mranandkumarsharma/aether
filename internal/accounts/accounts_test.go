package accounts

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// fast is an account store with cheap hashing, for tests.
func fast(t *testing.T) *Store {
	t.Helper()
	s, err := open(context.Background(), filepath.Join(t.TempDir(), "accounts.db"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAccountsSignInAndManage(t *testing.T) {
	ctx := context.Background()
	s := fast(t)

	// The owner is there from the start, an admin, with no password yet.
	all, err := s.List(ctx)
	if err != nil || len(all) != 1 || all[0].Name != Owner || !all[0].Admin() || all[0].HasPassword {
		t.Fatalf("accounts = %+v, %v", all, err)
	}
	if _, err := s.Verify(ctx, Owner, ""); !errors.Is(err, ErrBadLogin) {
		t.Fatalf("the owner signed in with no password: %v", err)
	}

	ana, err := s.Add(ctx, "ana", "correct horse battery", RoleMember)
	if err != nil || ana.Admin() || !ana.HasPassword {
		t.Fatalf("ana = %+v, %v", ana, err)
	}
	if _, err := s.Add(ctx, "ana", "another long password", RoleAdmin); !errors.Is(err, ErrExists) {
		t.Fatalf("added a second ana: %v", err)
	}
	for why, add := range map[string]func() error{
		"short password": func() error { _, err := s.Add(ctx, "bo", "short", RoleMember); return err },
		"bad name":       func() error { _, err := s.Add(ctx, "Bo Jones", "a long enough password", RoleMember); return err },
		"bad role":       func() error { _, err := s.Add(ctx, "bo", "a long enough password", "boss"); return err },
		"long password":  func() error { _, err := s.Add(ctx, "bo", strings.Repeat("x", 300), RoleMember); return err },
	} {
		if err := add(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", why, err)
		}
	}

	// Signing in: only the right password, and every refusal looks the same.
	if u, err := s.Verify(ctx, "ana", "correct horse battery"); err != nil || u.Name != "ana" {
		t.Fatalf("ana could not sign in: %+v, %v", u, err)
	}
	for _, c := range [][2]string{{"ana", "wrong horse battery"}, {"nobody", "correct horse battery"}, {"ana", ""}} {
		if _, err := s.Verify(ctx, c[0], c[1]); !errors.Is(err, ErrBadLogin) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if err := s.SetPassword(ctx, "ana", "a brand new password"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx, "ana", "correct horse battery"); !errors.Is(err, ErrBadLogin) {
		t.Error("the old password still works")
	}
	if err := s.SetDisabled(ctx, "ana", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx, "ana", "a brand new password"); !errors.Is(err, ErrBadLogin) {
		t.Error("a disabled account signed in")
	}

	// The owner stays: an admin, enabled, present.
	if err := s.SetRole(ctx, Owner, RoleMember); !errors.Is(err, ErrInvalid) {
		t.Errorf("the owner became a member: %v", err)
	}
	if err := s.SetDisabled(ctx, Owner, true); !errors.Is(err, ErrInvalid) {
		t.Errorf("the owner was disabled: %v", err)
	}
	if err := s.Remove(ctx, Owner); !errors.Is(err, ErrInvalid) {
		t.Errorf("the owner was removed: %v", err)
	}
	if err := s.SetPassword(ctx, Owner, "the owner's password"); err != nil {
		t.Fatal(err)
	}
	if u, err := s.Verify(ctx, Owner, "the owner's password"); err != nil || !u.Admin() {
		t.Fatalf("the owner could not sign in: %+v, %v", u, err)
	}

	if err := s.SetRole(ctx, "ana", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.Get(ctx, "ana"); !u.Admin() || !u.Disabled {
		t.Errorf("ana = %+v", u)
	}
	if err := s.Remove(ctx, "ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "ana"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ana is still there: %v", err)
	}
	if err := s.SetPassword(ctx, "ana", "whatever password"); !errors.Is(err, ErrNotFound) {
		t.Errorf("changed a removed account: %v", err)
	}
}

func TestPasswordsAreStoredHashedAndSalted(t *testing.T) {
	a, err := hash("the same password", 1000)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := hash("the same password", 1000)
	if a == b || strings.Contains(a, "the same password") || !strings.HasPrefix(a, "pbkdf2-sha256$1000$") {
		t.Fatalf("hashes %q and %q", a, b)
	}
	if !matches(a, "the same password") || matches(a, "the same passworD") || matches("garbage", "x") {
		t.Error("matching is wrong")
	}
	// Real accounts use the advised work factor.
	if iterations < 600_000 {
		t.Errorf("iterations = %d", iterations)
	}
}
