package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"aether/internal/search"
)

// Files states.
const (
	fileIndexed = "INDEXED"
	fileSkipped = "SKIPPED"
	fileFailed  = "FAILED"
)

// AddSource starts searching a folder.
func (s *Search) AddSource(ctx context.Context, src search.Source) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO search_sources (id, folder, created_at) VALUES (?, ?, ?)`,
		src.ID, src.Folder, src.CreatedAt.UnixNano())
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return search.ErrExists
	}
	if err != nil {
		return fmt.Errorf("add folder: %w", err)
	}
	return nil
}

// RemoveSource stops searching a folder and forgets its files.
func (s *Search) RemoveSource(ctx context.Context, id string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		// Passages go first, one by one, so the keyword index forgets them too.
		if _, err := tx.ExecContext(ctx, `DELETE FROM search_chunks WHERE file_id IN (SELECT id FROM search_files WHERE source_id = ?)`, id); err != nil {
			return fmt.Errorf("forget passages: %w", err)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM search_sources WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("remove folder: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return search.ErrNotFound
		}
		return nil
	})
}

// ListSources returns the folders searched, with their counts.
func (s *Search) ListSources(ctx context.Context) ([]search.Source, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT src.id, src.folder, src.created_at, src.scanned_at, src.problem,
		  (SELECT COUNT(*) FROM search_files f WHERE f.source_id = src.id AND f.state = ?),
		  (SELECT COUNT(*) FROM search_chunks c JOIN search_files f ON f.id = c.file_id WHERE f.source_id = src.id),
		  (SELECT COUNT(*) FROM search_files f WHERE f.source_id = src.id AND f.state = ?),
		  (SELECT COUNT(*) FROM search_files f WHERE f.source_id = src.id AND f.state = ?)
		FROM search_sources src ORDER BY src.created_at`, fileIndexed, fileSkipped, fileFailed)
	if err != nil {
		return nil, fmt.Errorf("list folders: %w", err)
	}
	defer rows.Close()
	var out []search.Source
	for rows.Next() {
		var src search.Source
		var created, scanned int64
		if err := rows.Scan(&src.ID, &src.Folder, &created, &scanned, &src.Problem, &src.Files, &src.Passages, &src.Skipped, &src.Failed); err != nil {
			return nil, fmt.Errorf("read folder: %w", err)
		}
		src.CreatedAt = fromNanos(created)
		if scanned > 0 {
			src.ScannedAt = fromNanos(scanned)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// FileStamps gives the stamp of each file a source has seen.
func (s *Search) FileStamps(ctx context.Context, sourceID string) (map[string]search.Stamp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, size, mtime FROM search_files WHERE source_id = ?`, sourceID)
	if err != nil {
		return nil, fmt.Errorf("read files: %w", err)
	}
	defer rows.Close()
	out := map[string]search.Stamp{}
	for rows.Next() {
		var path string
		var st search.Stamp
		if err := rows.Scan(&path, &st.Size, &st.MTime); err != nil {
			return nil, fmt.Errorf("read file: %w", err)
		}
		out[path] = st
	}
	return out, rows.Err()
}

// putFile writes a file's record and drops its old passages; it returns the
// file's id.
func putFile(ctx context.Context, tx *sql.Tx, sourceID string, f search.File, state, reason string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO search_files (source_id, path, size, mtime, hash, state, reason, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (path) DO UPDATE SET source_id = excluded.source_id, size = excluded.size, mtime = excluded.mtime,
		  hash = excluded.hash, state = excluded.state, reason = excluded.reason, indexed_at = excluded.indexed_at
		RETURNING id`,
		sourceID, f.Path, f.Stamp.Size, f.Stamp.MTime, f.Hash, state, reason, time.Now().UnixNano()).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("write file: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM search_chunks WHERE file_id = ?`, id); err != nil {
		return 0, fmt.Errorf("forget old passages: %w", err)
	}
	return id, nil
}

// IndexFile replaces a file's passages in one transaction, so a search sees
// the file as it was or as it is, never half of it.
func (s *Search) IndexFile(ctx context.Context, sourceID string, f search.File, passages []search.Passage) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		id, err := putFile(ctx, tx, sourceID, f, fileIndexed, "")
		if err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO search_chunks (file_id, ord, start_line, end_line, start_byte, heading, text, hash)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return fmt.Errorf("write passages: %w", err)
		}
		defer stmt.Close()
		for _, p := range passages {
			if _, err := stmt.ExecContext(ctx, id, p.Ord, p.StartLine, p.EndLine, p.StartByte, p.Heading, p.Text, p.Hash); err != nil {
				return fmt.Errorf("write passage: %w", err)
			}
		}
		return nil
	})
}

// SkipFile records a file that is not indexed, and why.
func (s *Search) SkipFile(ctx context.Context, sourceID string, f search.File, reason string, failed bool) error {
	state := fileSkipped
	if failed {
		state = fileFailed
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := putFile(ctx, tx, sourceID, f, state, reason)
		return err
	})
}

// RemoveFiles forgets files that are gone.
func (s *Search) RemoveFiles(ctx context.Context, sourceID string, paths []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, p := range paths {
			if _, err := tx.ExecContext(ctx, `DELETE FROM search_chunks WHERE file_id IN (SELECT id FROM search_files WHERE path = ? AND source_id = ?)`, p, sourceID); err != nil {
				return fmt.Errorf("forget passages: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM search_files WHERE path = ? AND source_id = ?`, p, sourceID); err != nil {
				return fmt.Errorf("forget file: %w", err)
			}
		}
		return nil
	})
}

// Scanned records a scan.
func (s *Search) Scanned(ctx context.Context, sourceID string, at time.Time, problem string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE search_sources SET scanned_at = ?, problem = ? WHERE id = ?`, at.UnixNano(), problem, sourceID)
	if err != nil {
		return fmt.Errorf("record scan: %w", err)
	}
	return nil
}

// Keyword finds passages that match an FTS5 query, best first by BM25 (the
// passage's text counts twice its heading), under the query's folders.
func (s *Search) Keyword(ctx context.Context, match string, q search.Query, limit int) ([]search.Hit, error) {
	if len(q.Within) == 0 {
		return nil, nil
	}
	var where []string
	args := []any{match}
	var within []string
	for _, folder := range q.Within {
		within = append(within, `(f.path >= ? AND f.path < ?)`)
		args = append(args, folder+"/", folder+"0") // "0" sorts just after "/"
	}
	where = append(where, "("+strings.Join(within, " OR ")+")")
	if q.Under != "" {
		where = append(where, `(f.path >= ? AND f.path < ?)`)
		args = append(args, q.Under+"/", q.Under+"0")
	}
	if !q.Since.IsZero() {
		where = append(where, `f.mtime >= ?`)
		args = append(args, q.Since.UnixNano())
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT f.path, c.ord, c.start_line, c.end_line, c.start_byte, c.heading, c.text, f.mtime
		FROM search_chunks_fts
		JOIN search_chunks c ON c.id = search_chunks_fts.rowid
		JOIN search_files f ON f.id = c.file_id
		WHERE search_chunks_fts MATCH ? AND `+strings.Join(where, " AND ")+`
		ORDER BY bm25(search_chunks_fts, 1.0, 0.5) LIMIT ?`, args...)
	if err != nil {
		if strings.Contains(err.Error(), "fts5") {
			return nil, fmt.Errorf("%w: the search could not be read", search.ErrInvalid)
		}
		return nil, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()
	var out []search.Hit
	for rows.Next() {
		var h search.Hit
		var mtime int64
		if err := rows.Scan(&h.Path, &h.Ord, &h.StartLine, &h.EndLine, &h.StartByte, &h.Heading, &h.Text, &mtime); err != nil {
			return nil, fmt.Errorf("read passage: %w", err)
		}
		h.Modified = fromNanos(mtime)
		out = append(out, h)
	}
	return out, rows.Err()
}
