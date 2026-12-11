package mcptool

import (
	"sync"
	"time"

	"aether/internal/mcp"
)

const (
	// idleTime is how long a server is kept after its last call.
	idleTime = time.Minute
	// maxIdle bounds the servers kept waiting, whoever they belong to.
	maxIdle = 5
)

// Sessions keeps a started server for the run that used it, so that its next
// call does not start the program again. A server is never shared between runs:
// whatever it remembers belongs to one.
//
// A server is used by one call at a time: taking it removes it, and giving it
// back puts it on the shelf. The zero value is ready to use, and a nil
// *Sessions keeps nothing.
type Sessions struct {
	mu     sync.Mutex
	shelf  []*kept
	closed bool
	// idle is how long a server waits; tests shorten it.
	idle time.Duration
}

type kept struct {
	key    string
	client *mcp.Client
	timer  *time.Timer
}

func (s *Sessions) wait() time.Duration {
	if s.idle > 0 {
		return s.idle
	}
	return idleTime
}

// take returns the server kept under key, if any.
func (s *Sessions) take(key string) *mcp.Client {
	if s == nil || key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, k := range s.shelf {
		if k.key == key {
			k.timer.Stop()
			s.shelf = append(s.shelf[:i], s.shelf[i+1:]...)
			return k.client
		}
	}
	return nil
}

// give puts a healthy server back, or stops it if nothing can keep it.
func (s *Sessions) give(key string, client *mcp.Client) {
	if s == nil || key == "" {
		client.Close()
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		client.Close()
		return
	}
	// The oldest makes room, and so does an earlier one of this run.
	for i := 0; i < len(s.shelf); {
		if k := s.shelf[i]; k.key == key || len(s.shelf) >= maxIdle {
			k.timer.Stop()
			k.client.Close()
			s.shelf = append(s.shelf[:i], s.shelf[i+1:]...)
			continue
		}
		i++
	}
	k := &kept{key: key, client: client}
	k.timer = time.AfterFunc(s.wait(), func() { s.expire(k) })
	s.shelf = append(s.shelf, k)
}

func (s *Sessions) expire(k *kept) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, other := range s.shelf {
		if other == k {
			s.shelf = append(s.shelf[:i], s.shelf[i+1:]...)
			k.client.Close()
			return
		}
	}
}

// Close stops every kept server, and any given back afterwards.
func (s *Sessions) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, k := range s.shelf {
		k.timer.Stop()
		k.client.Close()
	}
	s.shelf = nil
}
