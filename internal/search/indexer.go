package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// scanEvery is how often every source is scanned; adding a source, or asking,
// scans at once.
const scanEvery = 5 * time.Minute

// saveEvery is how often changed search graphs are written.
const saveEvery = 30 * time.Minute

// maxFiles bounds the files one source indexes.
const maxFiles = 50000

// Indexer keeps an account's index in step with its folders.
type Indexer struct {
	// most is how many files a source indexes; 0 is maxFiles.
	most  int
	store Store
	log   *slog.Logger
	wake  chan struct{}
	// Protected is a folder never indexed: Aether's own data.
	Protected string
	// Allowed, when set, says whether a folder may still be indexed, asked at
	// every scan, such as against what an admin granted a member.
	Allowed func(folder string) error
	// Index, when set, keeps vectors in memory in step, and gives passages
	// their vectors after each scan. Set it before Run.
	Index *Index
	// Extract, when set, gives a document's text (PDF, Word, RTF,
	// OpenDocument); without it documents are not indexed. Set it before Run.
	Extract func(ctx context.Context, path string) (string, error)
}

func NewIndexer(store Store, log *slog.Logger) *Indexer {
	return &Indexer{store: store, log: log, wake: make(chan struct{}, 1)}
}

// Wake asks for a scan now.
func (ix *Indexer) Wake() {
	select {
	case ix.wake <- struct{}{}:
	default:
	}
}

// Run scans the sources until ctx ends.
func (ix *Indexer) Run(ctx context.Context) {
	ticker := time.NewTicker(scanEvery)
	defer ticker.Stop()
	saved := time.Now()
	save := func() {
		if ix.Index != nil {
			if err := ix.Index.Save(); err != nil {
				ix.log.Error("save the search graphs", "error", err)
			}
		}
		saved = time.Now()
	}
	// Graphs are saved at shutdown, so a restart need not build them again.
	defer save()
	for {
		if err := ix.ScanAll(ctx); err != nil && ctx.Err() == nil {
			ix.log.Error("index folders", "error", err)
		}
		if time.Since(saved) > saveEvery {
			save()
		}
		select {
		case <-ctx.Done():
			return
		case <-ix.wake:
		case <-ticker.C:
		}
	}
}

// ScanAll scans every source.
func (ix *Indexer) ScanAll(ctx context.Context) error {
	sources, err := ix.store.ListSources(ctx)
	if err != nil {
		return err
	}
	var failures []error
	folders := map[string]bool{}
	for _, s := range sources {
		folders[s.Folder] = true
	}
	for _, s := range sources {
		if err := ix.scan(ctx, s, folders); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failures = append(failures, fmt.Errorf("%s: %w", s.Folder, err))
		}
	}
	if ix.Index != nil {
		if _, err := ix.Index.EmbedPending(ctx); err != nil {
			failures = append(failures, fmt.Errorf("embed passages: %w", err))
		}
	}
	return errors.Join(failures...)
}

// scan brings one source's files up to date: changed and new files are read
// again, gone ones forgotten. Only size and modified time are compared, so an
// unchanged folder costs a walk. A folder inside it that is searched on its
// own is left to its own scan: a file belongs to one source.
func (ix *Indexer) scan(ctx context.Context, s Source, sources map[string]bool) error {
	problem := ""
	if ix.Allowed != nil {
		if err := ix.Allowed(s.Folder); err != nil {
			problem = "not searched: " + err.Error()
		}
	}
	if info, err := os.Stat(s.Folder); problem == "" && (err != nil || !info.IsDir()) {
		problem = "the folder cannot be read"
	}
	if problem != "" {
		return ix.store.Scanned(ctx, s.ID, time.Now(), problem)
	}
	known, err := ix.store.FileStamps(ctx, s.ID)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	files, most := 0, maxFiles
	if ix.most > 0 {
		most = ix.most
	}
	walkErr := filepath.WalkDir(s.Folder, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // an unreadable folder is passed over
		}
		if d.IsDir() {
			if path != s.Folder && (SkipFolder(d.Name()) || ix.protected(path) || sources[path]) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // links are not followed
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		// Every file that would be indexed counts, changed or not, so that a
		// later scan does not go past the limit.
		if ok, _ := Indexable(path, info.Size()); ok {
			if files++; files > most {
				return errTooMany
			}
		}
		seen[path] = true
		stamp := Stamp{Size: info.Size(), MTime: info.ModTime().UnixNano()}
		if old, ok := known[path]; ok && old == stamp {
			return nil
		}
		return ix.indexFile(ctx, s.ID, path, stamp)
	})
	if errors.Is(walkErr, errTooMany) {
		problem = fmt.Sprintf("only the first %d files are indexed", most)
	} else if walkErr != nil {
		return walkErr
	}
	var gone []string
	for path := range known {
		if !seen[path] {
			gone = append(gone, path)
		}
	}
	if len(gone) > 0 {
		if err := ix.store.RemoveFiles(ctx, s.ID, gone); err != nil {
			return err
		}
		for _, path := range gone {
			ix.forget(path)
		}
	}
	return ix.store.Scanned(ctx, s.ID, time.Now(), problem)
}

var errTooMany = errors.New("too many files")

func (ix *Indexer) protected(path string) bool {
	return ix.Protected != "" && (path == ix.Protected || strings.HasPrefix(path, ix.Protected+string(filepath.Separator)))
}

// forget drops a file's vectors from memory, after its passages changed.
func (ix *Indexer) forget(path string) {
	if ix.Index != nil {
		ix.Index.Forget(path)
	}
}

// indexFile reads, splits and stores one file, or records why it is not.
func (ix *Indexer) indexFile(ctx context.Context, sourceID, path string, stamp Stamp) error {
	defer ix.forget(path)
	f := File{Path: path, Stamp: stamp}
	if ok, why := Indexable(path, stamp.Size); !ok {
		return ix.store.SkipFile(ctx, sourceID, f, why, false)
	}
	var content []byte
	if Document(path) {
		if ix.Extract == nil {
			return ix.store.SkipFile(ctx, sourceID, f, "documents are not read here", false)
		}
		text, err := ix.Extract(ctx, path)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Not tried again until the file changes: a broken document
			// stays broken, and reading one is not cheap.
			return ix.store.SkipFile(ctx, sourceID, f, err.Error(), false)
		}
		if strings.TrimSpace(text) == "" {
			return ix.store.SkipFile(ctx, sourceID, f, "it has no text that can be read, such as a scanned page", false)
		}
		content = []byte(text)
	} else {
		var err error
		if content, err = os.ReadFile(path); err != nil {
			return ix.store.SkipFile(ctx, sourceID, f, "it could not be read", true)
		}
	}
	sum := sha256.Sum256(content)
	f.Hash = hex.EncodeToString(sum[:16])
	passages, err := Split(path, content)
	if err != nil {
		return ix.store.SkipFile(ctx, sourceID, f, err.Error(), false)
	}
	return ix.store.IndexFile(ctx, sourceID, f, passages)
}
