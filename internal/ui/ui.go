// Package ui serves the web dashboard and manages browser sessions. It depends
// on nothing else in Aether.
package ui

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"sync"
	"time"
)

//go:embed static
var static embed.FS

const (
	codeLifetime    = time.Minute
	sessionLifetime = 12 * time.Hour
	maxEntries      = 50
)

// Handler serves the dashboard under /ui/. Its pages hold no data; they call
// the API with a session.
func Handler() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // The directory is embedded at build time.
	}
	server := http.StripPrefix("/ui/", http.FileServerFS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Only the daemon's own files run or load, and nothing may frame them.
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "+
			"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		server.ServeHTTP(w, r)
	})
}

// Sessions exchanges single-use codes for browser sessions. Both live only in
// memory, so restarting the daemon signs every browser out.
type Sessions struct {
	mu       sync.Mutex
	codes    map[string]time.Time
	sessions map[string]time.Time
	now      func() time.Time
}

func NewSessions() *Sessions {
	return &Sessions{codes: map[string]time.Time{}, sessions: map[string]time.Time{}, now: time.Now}
}

func secret() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// add stores a new secret, dropping expired entries and then the oldest.
func (s *Sessions) add(entries map[string]time.Time, lifetime time.Duration) string {
	now := s.now()
	oldest := ""
	for key, expires := range entries {
		if !now.Before(expires) {
			delete(entries, key)
		} else if oldest == "" || expires.Before(entries[oldest]) {
			oldest = key
		}
	}
	if len(entries) >= maxEntries {
		delete(entries, oldest)
	}
	value := secret()
	entries[value] = now.Add(lifetime)
	return value
}

// NewCode returns a code that can be redeemed once, shortly.
func (s *Sessions) NewCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(s.codes, codeLifetime)
}

// Redeem consumes a code and returns a session.
func (s *Sessions) Redeem(code string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	expires, ok := s.codes[code]
	delete(s.codes, code)
	if !ok || !s.now().Before(expires) {
		return "", false
	}
	return s.add(s.sessions, sessionLifetime), true
}

// Valid reports whether a session exists and has not expired.
func (s *Sessions) Valid(session string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	expires, ok := s.sessions[session]
	return ok && s.now().Before(expires)
}
