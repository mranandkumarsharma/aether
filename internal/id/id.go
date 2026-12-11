// Package id generates random identifiers for runtime records.
package id

import (
	"crypto/rand"
	"encoding/hex"
)

// New returns a random identifier such as "exec_9f2c...".
func New(prefix string) string {
	var b [16]byte
	// crypto/rand.Read never returns an error; it aborts the process instead.
	rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}
