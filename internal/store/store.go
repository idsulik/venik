// Package store persists scan snapshots in SQLite (pure Go driver, no cgo).
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/idsulik/venik/internal/paths"
	"github.com/idsulik/venik/internal/scan"
)

// DefaultPath returns the DB path: $VENIK_DB or
// the platform user data directory followed by venik.db.
func DefaultPath() (string, error) {
	if p := os.Getenv("VENIK_DB"); p != "" {
		return filepath.Abs(p)
	}
	dir, err := paths.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "venik.db"), nil
}

// Store wraps the snapshot database.
type Store struct {
	db   *sql.DB
	path string
}

const schema = `
CREATE TABLE IF NOT EXISTS snapshots (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at     INTEGER NOT NULL,          -- unix seconds
	root           TEXT    NOT NULL,
	min_size       INTEGER NOT NULL,
	save_threshold INTEGER NOT NULL,
	size_mode      TEXT    NOT NULL,
	total_size     INTEGER NOT NULL,
	files          INTEGER NOT NULL,
	dirs           INTEGER NOT NULL,
	errors         INTEGER NOT NULL,
	duration_ms    INTEGER NOT NULL,
	fs_free        INTEGER NOT NULL,
	fs_total       INTEGER NOT NULL,
	entries        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS snapshots_root_time ON snapshots(root, created_at);
CREATE TABLE IF NOT EXISTS entries (
	snapshot_id INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
	path        TEXT    NOT NULL,
	kind        TEXT    NOT NULL,
	size        INTEGER NOT NULL,
	files       INTEGER NOT NULL,
	PRIMARY KEY (snapshot_id, path)
) WITHOUT ROWID;
`

// Open opens (creating if needed) the database at path.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init db %s: %w", path, err)
	}
	return &Store{db: db, path: path}, nil
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Snapshot is one saved scan (without entries).
type Snapshot struct {
	ID            int64     `json:"id"`
	CreatedAt     time.Time `json:"created_at"`
	Root          string    `json:"root"`
	MinSize       int64     `json:"min_size"`
	SaveThreshold int64     `json:"save_threshold"`
	SizeMode      string    `json:"size_mode"`
	TotalSize     int64     `json:"total_size"`
	Files         int64     `json:"files"`
	Dirs          int64     `json:"dirs"`
	Errors        int64     `json:"errors"`
	DurationMS    int64     `json:"duration_ms"`
	FSFree        int64     `json:"fs_free"`
	FSTotal       int64     `json:"fs_total"`
	Entries       int64     `json:"entries"`
}

// Entry is one stored path.
type Entry struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Size  int64  `json:"size"`
	Files int64  `json:"files"`
}

// Save stores a scan result. Every retained node with size >= saveThreshold
// is written (the root is always written).
func (s *Store) Save(res *scan.Result, minSize, saveThreshold, fsFree, fsTotal int64) (*Snapshot, error) {
	var rows []Entry
	res.Tree.Walk(func(n *scan.Node) {
		if n == res.Tree || n.Size >= saveThreshold {
			rows = append(rows, Entry{Path: n.Path, Kind: n.Kind, Size: n.Size, Files: n.Files})
		}
	})
	snap := &Snapshot{
		CreatedAt: res.StartedAt.Truncate(time.Second), Root: res.Root, MinSize: minSize,
		SaveThreshold: saveThreshold, SizeMode: res.SizeMode, TotalSize: res.Stats.TotalSize,
		Files: res.Stats.Files, Dirs: res.Stats.Dirs, Errors: res.Stats.Errors,
		DurationMS: res.Stats.DurationMS, FSFree: fsFree, FSTotal: fsTotal, Entries: int64(len(rows)),
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	r, err := tx.Exec(`INSERT INTO snapshots (created_at, root, min_size, save_threshold, size_mode,
		total_size, files, dirs, errors, duration_ms, fs_free, fs_total, entries)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		snap.CreatedAt.Unix(), snap.Root, snap.MinSize, snap.SaveThreshold, snap.SizeMode,
		snap.TotalSize, snap.Files, snap.Dirs, snap.Errors, snap.DurationMS, snap.FSFree, snap.FSTotal, snap.Entries)
	if err != nil {
		return nil, err
	}
	if snap.ID, err = r.LastInsertId(); err != nil {
		return nil, err
	}
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO entries (snapshot_id, path, kind, size, files) VALUES (?,?,?,?,?)`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for _, e := range rows {
		if _, err := stmt.Exec(snap.ID, e.Path, e.Kind, e.Size, e.Files); err != nil {
			return nil, err
		}
	}
	return snap, tx.Commit()
}

const snapCols = `id, created_at, root, min_size, save_threshold, size_mode, total_size, files, dirs, errors, duration_ms, fs_free, fs_total, entries`

func scanSnap(sc interface{ Scan(...any) error }) (*Snapshot, error) {
	var s Snapshot
	var ts int64
	err := sc.Scan(&s.ID, &ts, &s.Root, &s.MinSize, &s.SaveThreshold, &s.SizeMode, &s.TotalSize,
		&s.Files, &s.Dirs, &s.Errors, &s.DurationMS, &s.FSFree, &s.FSTotal, &s.Entries)
	if err != nil {
		return nil, err
	}
	s.CreatedAt = time.Unix(ts, 0)
	return &s, nil
}

// List returns snapshots ordered by time (oldest first). Empty root = all
// roots; zero since = no lower bound.
func (s *Store) List(root string, since time.Time) ([]*Snapshot, error) {
	q := `SELECT ` + snapCols + ` FROM snapshots WHERE 1=1`
	var args []any
	if root != "" {
		q += ` AND root = ?`
		args = append(args, root)
	}
	if !since.IsZero() {
		q += ` AND created_at >= ?`
		args = append(args, since.Unix())
	}
	q += ` ORDER BY created_at, id`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Snapshot{}
	for rows.Next() {
		sn, err := scanSnap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}

// ErrNotFound is returned when a snapshot does not exist.
var ErrNotFound = errors.New("snapshot not found")

// Get returns one snapshot by id.
func (s *Store) Get(id int64) (*Snapshot, error) {
	sn, err := scanSnap(s.db.QueryRow(`SELECT `+snapCols+` FROM snapshots WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %d", ErrNotFound, id)
	}
	return sn, err
}

// Latest returns the most recent snapshot (optionally for a root), or nil.
func (s *Store) Latest(root string) (*Snapshot, error) {
	q, args := `SELECT `+snapCols+` FROM snapshots`, []any{}
	if root != "" {
		q += ` WHERE root = ?`
		args = append(args, root)
	}
	sn, err := scanSnap(s.db.QueryRow(q+` ORDER BY created_at DESC, id DESC LIMIT 1`, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return sn, err
}

// Covering returns the newest snapshot (with the given size mode) whose root
// is root itself or, failing that, the nearest ancestor of root; nil if none.
// Entries of an ancestor snapshot cover root because paths are absolute.
func (s *Store) Covering(root, sizeMode string) (*Snapshot, error) {
	all, err := s.List("", time.Time{})
	if err != nil {
		return nil, err
	}
	var best *Snapshot
	for _, sn := range all { // oldest first: later ones win ties
		if sn.SizeMode != sizeMode || !covers(sn.Root, root) {
			continue
		}
		if best == nil || len(sn.Root) >= len(best.Root) {
			best = sn
		}
	}
	return best, nil
}

// covers reports whether path is root or inside it.
func covers(root, path string) bool {
	return path == root || root == "/" || strings.HasPrefix(path, root+"/")
}

// Previous returns the latest snapshot of the same root taken before snap.
func (s *Store) Previous(snap *Snapshot) (*Snapshot, error) {
	sn, err := scanSnap(s.db.QueryRow(`SELECT `+snapCols+` FROM snapshots
		WHERE root = ? AND (created_at < ? OR (created_at = ? AND id < ?))
		ORDER BY created_at DESC, id DESC LIMIT 1`, snap.Root, snap.CreatedAt.Unix(), snap.CreatedAt.Unix(), snap.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return sn, err
}

// Entries returns all stored paths of a snapshot keyed by path.
func (s *Store) Entries(id int64) (map[string]Entry, error) {
	rows, err := s.db.Query(`SELECT path, kind, size, files FROM entries WHERE snapshot_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Path, &e.Kind, &e.Size, &e.Files); err != nil {
			return nil, err
		}
		out[e.Path] = e
	}
	return out, rows.Err()
}

// Delete removes snapshots (and their entries) by id.
func (s *Store) Delete(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	if _, err := tx.Exec(`DELETE FROM entries WHERE snapshot_id IN (`+ph+`)`, args...); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM snapshots WHERE id IN (`+ph+`)`, args...); err != nil {
		return err
	}
	return tx.Commit()
}
