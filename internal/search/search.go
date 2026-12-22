// Package search indexes text files in folders a person chose, so that agents
// can find passages by words (and, later, by meaning). It decides which files
// are indexed, splits them into passages, scans folders for changes, and builds
// safe full-text queries. It holds no data: a Store, which the daemon chooses,
// keeps the index.
package search

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Source is a folder chosen for indexing.
type Source struct {
	ID        string    `json:"id"`
	Folder    string    `json:"folder"`
	CreatedAt time.Time `json:"created_at"`
	ScannedAt time.Time `json:"scanned_at,omitzero"`
	// Counts, filled in when sources are listed.
	Files    int    `json:"files"`
	Passages int    `json:"passages"`
	Skipped  int    `json:"skipped"`
	Failed   int    `json:"failed"`
	Problem  string `json:"problem,omitempty"`
}

// Stamp is what tells whether a file changed: its size and modified time.
type Stamp struct {
	Size  int64
	MTime int64 // Unix nanoseconds
}

// File is one file seen in a source.
type File struct {
	Path  string
	Stamp Stamp
	Hash  string
}

// Passage is a piece of a file: what is indexed and what a search returns.
type Passage struct {
	Ord       int
	StartLine int
	EndLine   int
	// StartByte is where it begins in the file, for read_file's offset.
	StartByte int
	// Heading is where it sits, such as "Packing > Shoes".
	Heading string
	Text    string
	Hash    string
}

// Query is a search.
type Query struct {
	Text string
	// Within are the folders the searcher may read: only files under one of
	// them are found. Empty means none.
	Within []string
	// Under, when set, keeps files under this folder.
	Under string
	// Since, when set, keeps files changed after it.
	Since time.Time
	Limit int
}

// Hit is a passage a search found.
type Hit struct {
	Path      string    `json:"path"`
	StartLine int       `json:"start_line"`
	EndLine   int       `json:"end_line"`
	StartByte int       `json:"start_byte"`
	Heading   string    `json:"heading,omitempty"`
	Text      string    `json:"text"`
	Modified  time.Time `json:"modified"`
	// Score is from 0 to 1, the best hit 1.
	Score float64 `json:"score"`
	// Ord is the passage's place in its file.
	Ord int `json:"-"`
}

// Store keeps the index.
type Store interface {
	ListSources(ctx context.Context) ([]Source, error)
	// FileStamps gives the stamp of every file a source has seen, by path.
	FileStamps(ctx context.Context, sourceID string) (map[string]Stamp, error)
	// IndexFile replaces a file's passages, in one transaction.
	IndexFile(ctx context.Context, sourceID string, f File, passages []Passage) error
	// SkipFile records a file that is not indexed, and why, dropping any
	// passages it had.
	SkipFile(ctx context.Context, sourceID string, f File, reason string, failed bool) error
	// RemoveFiles forgets files that are gone.
	RemoveFiles(ctx context.Context, sourceID string, paths []string) error
	// Scanned records when a source was last scanned, and any problem.
	Scanned(ctx context.Context, sourceID string, at time.Time, problem string) error
	// Keyword returns up to limit passages that match an FTS5 query, best
	// first, under the query's folders.
	Keyword(ctx context.Context, match string, q Query, limit int) ([]Hit, error)
}

// Errors of sources.
var (
	ErrNotFound = errors.New("no such folder is searched")
	ErrExists   = errors.New("that folder is searched already")
	ErrInvalid  = errors.New("invalid")
)

// NewSource checks a folder and makes a source of it: an absolute, clean path
// to a folder that exists.
func NewSource(folder string) (Source, error) {
	if !filepath.IsAbs(folder) {
		return Source{}, fmt.Errorf("%w: give the folder's full path", ErrInvalid)
	}
	folder = filepath.Clean(folder)
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return Source{}, fmt.Errorf("%w: %s is not a folder that can be read", ErrInvalid, folder)
	}
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		folder = real
	}
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Source{}, err
	}
	return Source{ID: "src_" + hex.EncodeToString(b[:]), Folder: folder, CreatedAt: time.Now().UTC()}, nil
}
