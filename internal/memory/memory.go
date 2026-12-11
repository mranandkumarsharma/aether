// Package memory defines the facts an agent has been allowed to remember. It
// depends only on the standard library; storage implements it.
package memory

import (
	"errors"
	"time"
)

var ErrNotFound = errors.New("memory not found")

type Memory struct {
	ID        string
	Text      string
	CreatedAt time.Time
}
