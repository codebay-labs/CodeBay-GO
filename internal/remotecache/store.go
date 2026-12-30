// Package remotecache keeps a local stale-while-revalidate copy of remote
// reads: a project opens from the cache at once and refreshes in the
// background, so the first entry is not a blank wait on the SSH round trips.
package remotecache

import (
	"database/sql"
	"time"

	_ "modernc.org/sqlite"
)

// Store is one local sqlite key-value cache, keyed by table and key.
type Store struct{ db *sql.DB }

// Open creates the cache database and its schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	// busy_timeout absorbs short write contention, and WAL keeps concurrent
	// readers (bridge RPCs and background refreshes) from blocking each other.
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (
		tbl TEXT NOT NULL, k TEXT NOT NULL, v TEXT NOT NULL, at INTEGER NOT NULL,
		PRIMARY KEY (tbl, k))`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Get returns the cached value, if any. A nil Store reads as empty.
func (s *Store) Get(tbl, k string) (string, bool) {
	if s == nil {
		return "", false
	}
	var v string
	err := s.db.QueryRow(`SELECT v FROM kv WHERE tbl=? AND k=?`, tbl, k).Scan(&v)
	return v, err == nil
}

// Put stores a value, trimming the oldest rows past a wholesale ceiling.
func (s *Store) Put(tbl, k, v string) {
	if s == nil {
		return
	}
	_, _ = s.db.Exec(`INSERT INTO kv(tbl,k,v,at) VALUES(?,?,?,?)
		ON CONFLICT(tbl,k) DO UPDATE SET v=excluded.v, at=excluded.at`,
		tbl, k, v, time.Now().UnixMilli())
	// ponytail: wholesale trim past 5000 rows; an LRU is the upgrade if the
	// cache ever grows enough to matter.
	_, _ = s.db.Exec(`DELETE FROM kv WHERE rowid IN (
		SELECT rowid FROM kv ORDER BY at LIMIT MAX(0, (SELECT COUNT(*) FROM kv) - 5000))`)
}

// Delete drops one exact key from tbl.
func (s *Store) Delete(tbl, k string) {
	if s == nil {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM kv WHERE tbl=? AND k=?`, tbl, k)
}

// DeletePrefix drops every key under a prefix, by range so paths with LIKE
// wildcards cannot escape it.
func (s *Store) DeletePrefix(tbl, prefix string) {
	if s == nil {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM kv WHERE tbl=? AND k>=? AND k<?`, tbl, prefix, prefix+"\xff")
}

// Keys returns every key in tbl in sorted order. A nil Store returns nil.
func (s *Store) Keys(tbl string) []string {
	if s == nil {
		return nil
	}
	rows, err := s.db.Query(`SELECT k FROM kv WHERE tbl=? ORDER BY k`, tbl)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			keys = append(keys, k)
		}
	}
	return keys
}

// Close releases the database.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	return s.db.Close()
}
