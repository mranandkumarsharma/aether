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

// MailItem is the Keychain item that holds the owner's mail address, as its
// account, and the app password to read it with.
const MailItem = "aether-gmail"

// noMail says how to set up reading mail.
const noMail = `reading mail is not set up. Make an app password at https://myaccount.google.com/apppasswords ` +
	`(2-Step Verification must be on), then run: security add-generic-password -s ` + MailItem + ` -a YOU@gmail.com -w`

// MailLogin is the address and app password to read the owner's mail with: from
// AETHER_MAIL_ADDRESS and AETHER_MAIL_PASSWORD if both are set, else from the
// Keychain. Errors never include the password.
func MailLogin(ctx context.Context) (address, password string, err error) {
	address, password = os.Getenv("AETHER_MAIL_ADDRESS"), os.Getenv("AETHER_MAIL_PASSWORD")
	if address == "" || password == "" {
		if runtime.GOOS != "darwin" {
			return "", "", errors.New("set AETHER_MAIL_ADDRESS and AETHER_MAIL_PASSWORD")
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		about, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", MailItem).Output()
		if err != nil {
			return "", "", errors.New(noMail)
		}
		address = keychainAccount(string(about))
		if !strings.Contains(address, "@") {
			return "", "", fmt.Errorf("the Keychain item %s is not named after a mail address; add it again with yours: "+
				"security delete-generic-password -s %s; security add-generic-password -s %s -a YOU@gmail.com -w", MailItem, MailItem, MailItem)
		}
		secret, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", MailItem, "-a", address, "-w").Output()
		if err != nil {
			return "", "", errors.New("the Keychain did not give the app password of " + MailItem)
		}
		password = string(secret)
	}
	// Google shows an app password in four groups; the spaces are not in it.
	password = strings.Join(strings.Fields(password), "")
	if password == "" {
		return "", "", errors.New("the app password is empty: " + noMail)
	}
	return strings.TrimSpace(address), password, nil
}

// keychainAccount finds the account in what security says of an item.
func keychainAccount(about string) string {
	for _, line := range strings.Split(about, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), `"acct"<blob>="`); ok {
			return strings.TrimSuffix(rest, `"`)
		}
	}
	return ""
}
