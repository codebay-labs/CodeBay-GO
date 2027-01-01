package contextengine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

const defaultMaxBytes int64 = 128 << 20

var errQuota = errors.New("context-engine: storage quota exceeded")

// contentRow is one original tool output stored for later recovery.
type contentRow struct {
	ID           string
	SessionID    string
	Conversation string
	Branch       string
	CallID       string
	ContentHash  string
	Raw          string
	LineCount    int
	Summary      string
	CreatedAt    int64
}

// usageRow records one main or auxiliary upstream model request.
type usageRow struct {
	SessionID    string
	ProviderID   string
	Conversation string
	RequestID    string
	At           int64
	EndedAt      int64
	Main         bool
	Model        string
	Input        int
	Output       int
	CacheRead    int
	CacheWrite   int
	EstSaved     int
	Recovery     int
	TTFTms       int
}

// planEntry describes one folded tool output and the text currently shown in
// its place. Key is the stable tool call ID, which is unique per conversation.
type planEntry struct {
	Key           string `json:"k"`
	ContentID     string `json:"c"`
	OriginalHash  string `json:"oh,omitempty"`
	TextHash      string `json:"h"`
	Text          string `json:"t"`
	OrigTokens    int    `json:"ot,omitempty"`
	SummaryTokens int    `json:"st,omitempty"`
	Active        bool   `json:"a,omitempty"`
}

// plan is the ordered set of folds confirmed for one conversation branch.
type plan struct {
	Version int         `json:"v"`
	Entries []planEntry `json:"e"`
	Ranges  []planRange `json:"r,omitempty"`
}

// planRange is an agent-requested summary covering a contiguous run of
// already folded contents.
type planRange struct {
	ID   string   `json:"id"`
	Refs []string `json:"refs"`
	Text string   `json:"text"`
}

// store owns the SQLite file and serializes all access to it. When opening or
// migrating fails, store is disabled and the engine degrades to passthrough.
type store struct {
	mu        sync.Mutex
	db        *sql.DB // immutable after openStore returns
	closed    atomic.Bool
	path      string
	maxBytes  int64
	disabled  bool
	lastErr   error
	lastPrune time.Time
}

func openStore(dir string, maxBytes int64) *store {
	s := &store{maxBytes: maxBytes}
	if maxBytes <= 0 {
		s.maxBytes = defaultMaxBytes
	}
	if dir == "" {
		s.disabled = true
		s.lastErr = errors.New("context-engine: storage directory is empty")
		return s
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.disabled = true
		s.lastErr = err
		return s
	}
	_ = os.Chmod(dir, 0o700)
	s.path = filepath.Join(dir, "context.sqlite")
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", s.path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		s.disabled = true
		s.lastErr = err
		return s
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		s.disabled = true
		s.lastErr = err
		return s
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		s.disabled = true
		s.lastErr = err
		return s
	}
	s.secureFiles()
	s.db = db
	return s
}

// secureFiles keeps the database and its WAL companions account-only.
func (s *store) secureFiles() {
	if s.path == "" {
		return
	}
	for _, name := range []string{s.path, s.path + "-wal", s.path + "-shm"} {
		_ = os.Chmod(name, 0o600)
	}
}

func migrate(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS contents (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			conversation TEXT NOT NULL,
			branch TEXT NOT NULL,
			call_id TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			raw TEXT NOT NULL,
			line_count INTEGER NOT NULL,
			summary TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS contents_session ON contents(session_id)`,
		`CREATE TABLE IF NOT EXISTS plans (
			session_id TEXT NOT NULL,
			conversation TEXT NOT NULL,
			branch TEXT NOT NULL,
			version INTEGER NOT NULL,
			entries TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (session_id, conversation, branch)
		)`,
		`CREATE TABLE IF NOT EXISTS usage (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			provider_id TEXT NOT NULL,
			conversation TEXT NOT NULL,
			request_id TEXT NOT NULL,
			at INTEGER NOT NULL,
			ended_at INTEGER NOT NULL,
			main INTEGER NOT NULL,
			model TEXT NOT NULL,
			input INTEGER NOT NULL,
			output INTEGER NOT NULL,
			cache_read INTEGER NOT NULL,
			cache_write INTEGER NOT NULL,
			est_saved INTEGER NOT NULL,
			recovery INTEGER NOT NULL,
			ttft_ms INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS usage_session_at ON usage(session_id, at)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Swap(true) || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *store) available() bool {
	return s != nil && !s.disabled && s.db != nil && !s.closed.Load()
}

func (s *store) dirSizeLocked() int64 {
	var total int64
	for _, p := range []string{s.path, s.path + "-wal", s.path + "-shm"} {
		if info, err := os.Stat(p); err == nil {
			total += info.Size()
		}
	}
	return total
}

// SQLite reuses free pages. Counting the WAL and free list as live data
// would leave the engine permanently full after a session was cleared.
func usedPages(tx *sql.Tx) (int64, error) {
	var bytes int64
	err := tx.QueryRow("SELECT (page_count-freelist_count)*page_size FROM pragma_page_count,pragma_freelist_count,pragma_page_size").Scan(&bytes)
	return bytes, err
}

func (s *store) setSummary(id, summary string) error {
	if !s.available() {
		return errors.New("context-engine: storage unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return errors.New("context-engine: storage unavailable")
	}
	_, err := s.db.Exec(`UPDATE contents SET summary=? WHERE id=?`, summary, id)
	s.secureFiles()
	return err
}

func (s *store) getContent(id, sessionID string) (contentRow, bool, error) {
	if !s.available() {
		return contentRow{}, false, errors.New("context-engine: storage unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return contentRow{}, false, errors.New("context-engine: storage unavailable")
	}
	var row contentRow
	err := s.db.QueryRow(`SELECT id, session_id, conversation, branch, call_id, content_hash, raw, line_count, summary, created_at
		FROM contents WHERE id=? AND session_id=?`, id, sessionID).
		Scan(&row.ID, &row.SessionID, &row.Conversation, &row.Branch, &row.CallID, &row.ContentHash,
			&row.Raw, &row.LineCount, &row.Summary, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return contentRow{}, false, nil
	}
	if err != nil {
		return contentRow{}, false, err
	}
	return row, true, nil
}

func (s *store) countContents(sessionID string) int {
	if !s.available() {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return 0
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contents WHERE session_id=?`, sessionID).Scan(&n)
	return n
}

type searchHit struct {
	ContentID string
	Line      int
	Kind      string // "content" or "summary"
	Text      string
}

// searchContents scans only rows owned by sessionID. Matching is case
// insensitive and done in Go so Unicode queries behave consistently.
func (s *store) searchContents(sessionID string, ids []string, ref, query string, limit int) ([]searchHit, error) {
	if !s.available() {
		return nil, errors.New("context-engine: storage unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return nil, errors.New("context-engine: storage unavailable")
	}
	if len(ids) == 0 {
		return nil, nil
	}
	q := `SELECT id, raw, summary FROM contents WHERE session_id=? AND id IN (SELECT value FROM json_each(?))`
	args := []any{sessionID, string(marshalJSON(ids))}
	if ref != "" {
		q += ` AND id=?`
		args = append(args, ref)
	}
	q += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	needle := strings.ToLower(query)
	var hits []searchHit
	for rows.Next() {
		var id, raw, summary string
		if err := rows.Scan(&id, &raw, &summary); err != nil {
			return nil, err
		}
		if summary != "" {
			for i, line := range splitLines(summary) {
				if idx := strings.Index(strings.ToLower(line), needle); idx >= 0 {
					_ = idx
					hits = append(hits, searchHit{ContentID: id, Line: i + 1, Kind: "summary", Text: snippet(line, needle)})
					if len(hits) >= limit {
						return hits, nil
					}
				}
			}
		}
		for i, line := range splitLines(raw) {
			if idx := strings.Index(strings.ToLower(line), needle); idx >= 0 {
				_ = idx
				hits = append(hits, searchHit{ContentID: id, Line: i + 1, Kind: "content", Text: snippet(line, needle)})
				if len(hits) >= limit {
					return hits, nil
				}
			}
		}
	}
	return hits, rows.Err()
}

func (s *store) loadPlan(sessionID, conversation, branch string) (plan, error) {
	if !s.available() {
		return plan{Version: 0}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return plan{Version: 0}, nil
	}
	var version int
	var entries string
	err := s.db.QueryRow(`SELECT version, entries FROM plans WHERE session_id=? AND conversation=? AND branch=?`,
		sessionID, conversation, branch).Scan(&version, &entries)
	if errors.Is(err, sql.ErrNoRows) {
		return plan{Version: 0}, nil
	}
	if err != nil {
		return plan{}, err
	}
	p, err := decodePlan(entries)
	if err != nil {
		return plan{Version: 0}, err
	}
	p.Version = version
	return p, nil
}

// savePlan writes the plan only when expectedVersion still matches, enforcing
// optimistic concurrency between requests on the same branch.
func (s *store) savePlan(sessionID, conversation, branch string, p plan, expectedVersion int, originals ...contentRow) error {
	if !s.available() {
		return errors.New("context-engine: storage unavailable")
	}
	encoded, err := encodePlan(p)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return errors.New("context-engine: storage unavailable")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Fold references must never become visible without their originals.
	for _, r := range originals {
		if _, err = tx.Exec(`INSERT INTO contents(id,session_id,conversation,branch,call_id,content_hash,raw,line_count,summary,created_at)
    VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, r.ID, sessionID, conversation, branch, r.CallID, r.ContentHash, r.Raw, r.LineCount, r.Summary, r.CreatedAt); err != nil {
			return err
		}
	}
	args := []any{sessionID, conversation, branch, p.Version, encoded, time.Now().UnixMilli(), expectedVersion}
	res, err := tx.Exec(`INSERT INTO plans(session_id,conversation,branch,version,entries,updated_at)
 SELECT ?1,?2,?3,?4,?5,?6 WHERE ?7=0 OR EXISTS(SELECT 1 FROM plans WHERE session_id=?1 AND conversation=?2 AND branch=?3)
 ON CONFLICT(session_id,conversation,branch) DO UPDATE SET version=excluded.version,entries=excluded.entries,updated_at=excluded.updated_at
 WHERE plans.version=?7`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errPlanConflict
	}
	if s.maxBytes > 0 {
		used, err := usedPages(tx)
		if err != nil {
			return err
		}
		if used > s.maxBytes {
			return errQuota
		}
		// Reserve room for other routes before one session consumes the store.
		if used > s.maxBytes/2 && len(originals) > 0 {
			var size int64
			if err = tx.QueryRow("SELECT COALESCE(SUM(length(CAST(raw AS BLOB))+length(CAST(summary AS BLOB))),0) FROM contents WHERE session_id=?", sessionID).Scan(&size); err != nil {
				return err
			}
			if size > s.maxBytes/2 {
				return errQuota
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.secureFiles()
	return nil
}

var errPlanConflict = errors.New("context-engine: plan version conflict")

func (s *store) addUsage(row usageRow) error {
	if !s.available() {
		return errors.New("context-engine: storage unavailable")
	}
	main := 0
	if row.Main {
		main = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return errors.New("context-engine: storage unavailable")
	}
	// Expire old metering only, never recoverable history or saved plans.
	if time.Since(s.lastPrune) > time.Hour {
		if _, err := s.db.Exec("DELETE FROM usage WHERE ended_at>0 AND ended_at<?", time.Now().AddDate(0, 0, -30).UnixMilli()); err == nil {
			s.lastPrune = time.Now()
		}
	}
	if row.RequestID != "" && !strings.HasPrefix(row.RequestID, "gen-") {
		var exists int
		if err := s.db.QueryRow(`SELECT 1 FROM usage WHERE session_id=? AND request_id=? LIMIT 1`,
			row.SessionID, row.RequestID).Scan(&exists); err == nil {
			return nil
		}
	}
	_, err := s.db.Exec(`INSERT INTO usage
		(session_id, provider_id, conversation, request_id, at, ended_at, main, model, input, output, cache_read, cache_write, est_saved, recovery, ttft_ms)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		row.SessionID, row.ProviderID, row.Conversation, row.RequestID, row.At, row.EndedAt, main, row.Model,
		row.Input, row.Output, row.CacheRead, row.CacheWrite, row.EstSaved, row.Recovery, row.TTFTms)
	s.secureFiles()
	return err
}

// lastUsage returns the most recent main request in the requested turn window.
func (s *store) lastUsage(ctx context.Context, sessionID, providerID string, start, end int64) (usageRow, bool) {
	if !s.available() {
		return usageRow{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return usageRow{}, false
	}
	var row usageRow
	var main int
	q := `SELECT session_id, provider_id, conversation, request_id, at, ended_at, main, model, input, output, cache_read, cache_write, est_saved, recovery, ttft_ms
		FROM usage WHERE session_id=? AND main=1 AND at BETWEEN ? AND ?
		AND (?='' OR provider_id=? OR provider_id='')`
	args := []any{sessionID, start, end, providerID, providerID}
	if providerID != "" {
		// A local provider session ID is stored on every request once known.
		// Keep matching empty provider rows too so early requests still count.
	}
	err := s.db.QueryRowContext(ctx, q+` ORDER BY at DESC, id DESC LIMIT 1`, args...).
		Scan(&row.SessionID, &row.ProviderID, &row.Conversation, &row.RequestID, &row.At, &row.EndedAt, &main, &row.Model,
			&row.Input, &row.Output, &row.CacheRead, &row.CacheWrite, &row.EstSaved, &row.Recovery, &row.TTFTms)
	if err != nil {
		return usageRow{}, false
	}
	row.Main = main == 1
	return row, true
}

// usageWindowStats sums estimated savings and recovery cost over main requests
// in the turn window.
func (s *store) usageWindowStats(ctx context.Context, sessionID, providerID string, start, end int64) (compression, recovery int) {
	if !s.available() {
		return 0, 0
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return 0, 0
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(est_saved),0), COALESCE(SUM(recovery),0)
		FROM usage WHERE session_id=? AND main=1 AND at BETWEEN ? AND ?
		AND (?='' OR provider_id=? OR provider_id='')`,
		sessionID, start, end, providerID, providerID).Scan(&compression, &recovery)
	return compression, recovery
}

func (s *store) deleteSession(sessionID string) error {
	if !s.available() {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available() {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM contents WHERE session_id=?`,
		`DELETE FROM plans WHERE session_id=?`,
		`DELETE FROM usage WHERE session_id=?`,
	} {
		if _, err := tx.Exec(q, sessionID); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}
