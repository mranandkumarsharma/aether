// Package security holds the local API's client authentication and network
// exposure rules.
package security

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const tokenBytes = 32

// CheckLoopback rejects any address that is not a literal loopback IP and port.
func CheckLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("address %q is not a loopback IP such as 127.0.0.1", addr)
	}
	return nil
}

// CheckPrivate rejects a data directory that another user could write to, and
// so could place a fake daemon socket in.
func CheckPrivate(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("read data directory: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s must belong to you and not be writable by others", dir)
	}
	return nil
}

// ReadToken reads the installation token. It never includes the token in errors.
func ReadToken(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("read token: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("token file %s is accessible to other users; run: chmod 600 %s", path, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read token: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if b, err := hex.DecodeString(token); err != nil || len(b) != tokenBytes {
		return "", fmt.Errorf("token file %s is malformed; delete it and restart the daemon", path)
	}
	return token, nil
}

// LoadOrCreateToken returns the installation token, creating it on first use.
func LoadOrCreateToken(path string) (string, error) {
	token, err := ReadToken(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return token, err
	}

	var b [tokenBytes]byte
	rand.Read(b[:])
	token = hex.EncodeToString(b[:])

	// Write then rename so a crash cannot leave a partial token. CreateTemp
	// creates the file with mode 0600.
	tmp, err := os.CreateTemp(filepath.Dir(path), "token-*")
	if err != nil {
		return "", fmt.Errorf("create token: %w", err)
	}
	defer os.Remove(tmp.Name()) // Fails harmlessly after the rename.
	_, err = tmp.WriteString(token + "\n")
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", fmt.Errorf("write token: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("store token: %w", err)
	}
	return token, nil
}
