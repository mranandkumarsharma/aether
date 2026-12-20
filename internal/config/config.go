// Package config resolves the settings shared by the daemon and the CLI.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const DefaultAddr = "127.0.0.1:7878"

type Config struct {
	// Home holds the database, token, and lock file.
	Home string
	Addr string
	// PublicURL is the address people use from other computers, such as
	// https://my-mac.example.ts.net: either an HTTPS proxy on this Mac in
	// front of Addr, or Aether itself serving HTTPS on Addr. Empty when the
	// page is used only on this Mac.
	PublicURL string
	// TLSCert and TLSKey, when set, make Aether serve HTTPS itself.
	TLSCert, TLSKey string
}

// Load reads AETHER_HOME, AETHER_ADDR, AETHER_PUBLIC_URL, AETHER_TLS_CERT,
// and AETHER_TLS_KEY, applying defaults and the rules for reaching the page
// from other computers.
func Load() (Config, error) {
	c := Config{Home: os.Getenv("AETHER_HOME"), Addr: os.Getenv("AETHER_ADDR"),
		PublicURL: strings.TrimSuffix(os.Getenv("AETHER_PUBLIC_URL"), "/"),
		TLSCert:   os.Getenv("AETHER_TLS_CERT"), TLSKey: os.Getenv("AETHER_TLS_KEY")}
	if c.Addr == "" {
		c.Addr = DefaultAddr
	}
	if c.Home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return Config{}, fmt.Errorf("find home directory: %w", err)
		}
		c.Home = filepath.Join(user, ".aether")
	}
	if !filepath.IsAbs(c.Home) {
		return Config{}, fmt.Errorf("AETHER_HOME must be an absolute path")
	}
	if err := c.Check(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Check holds the rules for reaching the page from other computers: only over
// HTTPS, and only by the one name it is given.
func (c Config) Check() error {
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
			return fmt.Errorf("AETHER_PUBLIC_URL must be an https address with no path, such as https://my-mac.example.ts.net")
		}
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return fmt.Errorf("give both AETHER_TLS_CERT and AETHER_TLS_KEY, or neither")
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return fmt.Errorf("AETHER_ADDR %q must be host:port", c.Addr)
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	// Listening beyond this Mac: only over HTTPS, and by a name, so that the
	// certificate and the page's checks agree on what it is called.
	if c.TLSCert == "" || c.PublicURL == "" {
		return fmt.Errorf("AETHER_ADDR %s is reachable from other computers: it needs AETHER_TLS_CERT, AETHER_TLS_KEY, and AETHER_PUBLIC_URL", c.Addr)
	}
	return nil
}

// PublicHost is the host (and port, if any) of PublicURL, or empty.
func (c Config) PublicHost() string {
	if c.PublicURL == "" {
		return ""
	}
	u, err := url.Parse(c.PublicURL)
	if err != nil {
		return ""
	}
	return u.Host
}

// Socket is where the CLI and SDK reach the daemon. Only the user can open it,
// so nothing else can pose as the daemon and receive the token.
func (c Config) Socket() string { return filepath.Join(c.Home, "aether.sock") }

// MaxSocketPath is the longest socket path macOS accepts.
const MaxSocketPath = 103

func (c Config) Database() string { return filepath.Join(c.Home, "aether.db") }

// Accounts is the database of the people who may sign in.
func (c Config) Accounts() string  { return filepath.Join(c.Home, "accounts.db") }
func (c Config) Audit() string     { return filepath.Join(c.Home, "audit.db") }
func (c Config) TokenFile() string { return filepath.Join(c.Home, "token") }
func (c Config) LockFile() string  { return filepath.Join(c.Home, "aetherd.lock") }
