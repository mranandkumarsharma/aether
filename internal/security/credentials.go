package security

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Keychain returns the secret stored in the macOS Keychain item named service.
// Errors never include the secret.
func Keychain(ctx context.Context, service string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-w").Output()
	if err != nil {
		return "", fmt.Errorf(`not found; run: security add-generic-password -a "$USER" -s %s -w`, service)
	}
	return strings.TrimSpace(string(out)), nil
}

// ProviderKey returns a lookup for a model provider's API key. The environment
// variable takes precedence; on macOS the Keychain item named service is used
// otherwise. Errors never include the key.
func ProviderKey(envVar, service string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		key := os.Getenv(envVar)
		if key == "" && runtime.GOOS == "darwin" {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "/usr/bin/security",
				"find-generic-password", "-s", service, "-w").Output()
			if err == nil {
				key = string(out)
			}
		}
		key = strings.TrimSpace(key)
		switch {
		case key == "" && runtime.GOOS == "darwin":
			return "", fmt.Errorf(`no API key; run: security add-generic-password -a "$USER" -s %s -w`, service)
		case key == "":
			return "", fmt.Errorf("no API key; set %s", envVar)
		case strings.ContainsAny(key, " \r\n\t"):
			return "", errors.New("the stored API key contains spaces or line breaks")
		}
		return key, nil
	}
}
