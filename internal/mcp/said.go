package mcp

import (
	"strings"
	"sync"
	"unicode"
)

const (
	// keptSaid is how much of what a server prints on standard error is kept.
	keptSaid = 8 << 10
	// shownSaid is how much of it an error shows.
	shownSaid = 400
)

// tail keeps the last of what is written to it: what a server printed on
// standard error before it stopped says why.
type tail struct {
	mu   sync.Mutex
	data []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if over := len(t.data) - keptSaid; over > 0 {
		t.data = append(t.data[:0], t.data[over:]...)
	}
	return len(p), nil
}

// said is the end of what a server printed, on one line, with no control
// characters and none of its secrets.
func (t *tail) said(secrets map[string]string) string {
	t.mu.Lock()
	text := string(t.data)
	t.mu.Unlock()
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > shownSaid {
		text = "…" + string(r[len(r)-shownSaid:])
	}
	return text
}
