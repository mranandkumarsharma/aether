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
	maxEntries      = 500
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

// Sessions exchanges single-use codes, and checked passwords, for browser
// sessions. Each session knows whose it is. All live only in memory, so
// restarting the daemon signs every browser out.
type Sessions struct {
	mu       sync.Mutex
	codes    map[string]entry
	sessions map[string]entry
	now      func() time.Time
}

// Session is who a browser signed in as, and whether they may manage Aether.
type Session struct {
	User  string
	Admin bool
}

type entry struct {
	Session
	expires time.Time
}

func NewSessions() *Sessions {
	return &Sessions{codes: map[string]entry{}, sessions: map[string]entry{}, now: time.Now}
}

func secret() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// add stores a new secret, after dropping expired ones and, when full, the
// one that expires first.
func (s *Sessions) add(entries map[string]entry, who Session, lifetime time.Duration) string {
	now := s.now()
	oldest := ""
	for key, e := range entries {
		if !now.Before(e.expires) {
			delete(entries, key)
		} else if oldest == "" || e.expires.Before(entries[oldest].expires) {
			oldest = key
		}
	}
	if len(entries) >= maxEntries {
		delete(entries, oldest)
	}
	value := secret()
	entries[value] = entry{Session: who, expires: now.Add(lifetime)}
	return value
}

// NewCode makes a single-use code that signs a browser in as user.
func (s *Sessions) NewCode(user string, admin bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(s.codes, Session{User: user, Admin: admin}, codeLifetime)
}

// Redeem exchanges a code, once, for a session.
func (s *Sessions) Redeem(code string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.codes[code]
	delete(s.codes, code)
	if !ok || !s.now().Before(e.expires) {
		return "", false
	}
	return s.add(s.sessions, e.Session, sessionLifetime), true
}

// Start makes a session for someone whose password was checked.
func (s *Sessions) Start(user string, admin bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(s.sessions, Session{User: user, Admin: admin}, sessionLifetime)
}

// Check returns whose a session is, if it is current.
func (s *Sessions) Check(session string) (Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, found := s.sessions[session]
	if !found || !s.now().Before(e.expires) {
		return Session{}, false
	}
	return e.Session, true
}

// End signs one session out.
func (s *Sessions) End(session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, session)
}

// EndFor signs out every session of a user, as when the account is disabled,
// removed, changes role, or changes password.
func (s *Sessions) EndFor(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, e := range s.sessions {
		if e.User == user {
			delete(s.sessions, key)
		}
	}
	for key, e := range s.codes {
		if e.User == user {
			delete(s.codes, key)
		}
	}
}
