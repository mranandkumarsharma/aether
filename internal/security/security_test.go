package security

import (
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
