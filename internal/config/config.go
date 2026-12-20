// Package config resolves the settings shared by the daemon and the CLI.
package config

import (
	"fmt"
	"os"
	"path/filepath"
)

const DefaultAddr = "127.0.0.1:7878"

type Config struct {
	// Home holds the database, token, and lock file.
	Home string
	Addr string
}

// Load reads AETHER_HOME and AETHER_ADDR, applying defaults.
func Load() (Config, error) {
	c := Config{Home: os.Getenv("AETHER_HOME"), Addr: os.Getenv("AETHER_ADDR")}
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
	return c, nil
}

// Socket is where the CLI and SDK reach the daemon. Only the user can open it,
// so nothing else can pose as the daemon and receive the token.
func (c Config) Socket() string { return filepath.Join(c.Home, "aether.sock") }

// MaxSocketPath is the longest socket path macOS accepts.
const MaxSocketPath = 103

func (c Config) Database() string { return filepath.Join(c.Home, "aether.db") }

// Accounts is the database of the people who may sign in.
func (c Config) Accounts() string  { return filepath.Join(c.Home, "accounts.db") }
func (c Config) TokenFile() string { return filepath.Join(c.Home, "token") }
func (c Config) LockFile() string  { return filepath.Join(c.Home, "aetherd.lock") }
