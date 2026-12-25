package security

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:7878", "[::1]:7878"} {
		if err := CheckLoopback(addr); err != nil {
			t.Errorf("%s: %v", addr, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:7878", ":7878", "192.168.1.2:80", "example.com:80", "localhost:80", "127.0.0.1"} {
		if CheckLoopback(addr) == nil {
			t.Errorf("%s was accepted", addr)
		}
	}
}

func TestToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	first, err := LoadOrCreateToken(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreateToken(path)
	if err != nil || second != first {
		t.Fatalf("token was not reused: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, err = %v", info.Mode(), err)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateToken(path); err == nil {
		t.Error("accepted a world-readable token")
	}

	bad := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(bad, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateToken(bad); err == nil {
		t.Error("accepted an empty token")
	}
}

func TestTheMailLoginComesFromTheKeychainItem(t *testing.T) {
	about := "keychain: \"/Users/me/Library/Keychains/login.keychain-db\"\nclass: \"genp\"\nattributes:\n    0x00000007 <blob>=\"aether-gmail\"\n    \"acct\"<blob>=\"me@example.com\"\n    \"svce\"<blob>=\"aether-gmail\"\n"
	if got := keychainAccount(about); got != "me@example.com" {
		t.Errorf("account %q", got)
	}
	if got := keychainAccount("nothing here"); got != "" {
		t.Errorf("account %q", got)
	}
	// Google shows an app password in groups; the spaces are left out.
	t.Setenv("AETHER_MAIL_ADDRESS", "me@example.com")
	t.Setenv("AETHER_MAIL_PASSWORD", "abcd efgh ijkl mnop\n")
	if a, p, err := MailLogin(context.Background()); err != nil || a != "me@example.com" || p != "abcdefghijklmnop" {
		t.Errorf("%q %q %v", a, p, err)
	}
}
