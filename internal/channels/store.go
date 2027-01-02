package channels

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/policy"
	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a channel, topic, or member ID does not exist.
var ErrNotFound = errors.New("channels: not found")

// Store persists channels, topics, shared members, per-topic message timelines,
// per-topic member ACP session state, and reserved external bindings in SQLite.
type Store struct {
	db               *sql.DB
	meshNode         atomic.Int32
	meshMu           sync.RWMutex
	deliverableAckMu sync.Mutex
	deliverableAcks  map[int]deliverableObservation
}

// Open opens (or creates) the channels SQLite database at path and applies any
// schema migrations idempotently.
func Open(path string) (*Store, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("channels: mkdir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("channels: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("channels: busy_timeout: %w", err)
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		_, _ = db.Exec(`PRAGMA journal_mode = WAL;`)
		_, _ = db.Exec(`PRAGMA synchronous = NORMAL;`)
	}
	if err := initSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	// A follower may reopen between a channel row and its default topic page.
	// Legacy migrations must not manufacture new rows in an existing mesh.
	var meshEnabled bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='mesh_identity')").Scan(&meshEnabled); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateTopics(db, meshEnabled); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateKnownSessions(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateColumns(db, "channel_topics", map[string]string{
		"done_means":             "TEXT NOT NULL DEFAULT ''",
		"verify_command":         "TEXT NOT NULL DEFAULT ''",
		"verify_remote":          "TEXT NOT NULL DEFAULT ''",
		"verify_workdir":         "TEXT NOT NULL DEFAULT ''",
		"verify_json":            "TEXT NOT NULL DEFAULT ''",
		"isolation_mode":         "TEXT NOT NULL DEFAULT ''",
		"exec_mode":              "TEXT NOT NULL DEFAULT ''",
		"next_hint":              "TEXT NOT NULL DEFAULT ''",
		"workdir_overrides_json": "TEXT NOT NULL DEFAULT '{}'",
		"is_main":                "INTEGER NOT NULL DEFAULT 0",
		"parent_msg_id":          "INTEGER NOT NULL DEFAULT 0",
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateColumns(db, "channels", map[string]string{
		"collaboration_json": "TEXT NOT NULL DEFAULT '{}'",
		"isolation_mode":     "TEXT NOT NULL DEFAULT ''",
		"kind":               "TEXT NOT NULL DEFAULT 'group'",
		"dm_profile_id":      "TEXT NOT NULL DEFAULT ''",
		"avatar":             "TEXT NOT NULL DEFAULT ''",
		"pinned":             "INTEGER NOT NULL DEFAULT 0",
		"hidden_in_all":      "INTEGER NOT NULL DEFAULT 0",
	}); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateMainTopics(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS channel_topic_worktrees (
		topic_id TEXT NOT NULL REFERENCES channel_topics(id) ON DELETE CASCADE,
		member_id TEXT NOT NULL,
		remote TEXT NOT NULL DEFAULT '',
		repo_root TEXT NOT NULL,
		worktree_path TEXT NOT NULL,
		branch TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'active',
		created_at INTEGER NOT NULL,
		PRIMARY KEY (topic_id, member_id)
	)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("channels: init worktrees table: %w", err)
	}
	if err := migrateColumns(db, "channel_topic_worktrees", map[string]string{
		"base_dir": "TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateColumns(db, "channel_members", map[string]string{
		"avatar":          "TEXT NOT NULL DEFAULT ''",
		"skill_mode":      "TEXT NOT NULL DEFAULT ''",
		"kind":            "TEXT NOT NULL DEFAULT 'exec'",
		"role_kind":       "TEXT NOT NULL DEFAULT ''",
		"thought_level":   "TEXT NOT NULL DEFAULT ''",
		"permission_mode": "TEXT NOT NULL DEFAULT ''",
		"compact_percent": "INTEGER NOT NULL DEFAULT 0",
		"billion_context": "INTEGER NOT NULL DEFAULT 0",
		"profile_id":      "TEXT NOT NULL DEFAULT ''",
		"overrides_json":  "TEXT NOT NULL DEFAULT '{}'",
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := initProfilesSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := initKnowledgeSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateColumns(db, "channel_messages", map[string]string{
		"trigger_id":  "INTEGER NOT NULL DEFAULT 0",
		"images_json": "TEXT NOT NULL DEFAULT '[]'",
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	hasModel, err := tableHasColumn(db, "channel_members", "model")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if !hasModel {
		if _, err := db.Exec(`ALTER TABLE channel_members ADD COLUMN model TEXT NOT NULL DEFAULT ''`); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("channels: migrate add member model: %w", err)
		}
	}
	if err := migrateColumns(db, "channel_known_sessions", map[string]string{
		"context_engine": "TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := initWorkspace(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := initAutoKnowledgeSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := initTopicAutoTitle(db); err != nil {
		db.Close()
		return nil, err
	}
	store := &Store{db: db}
	if meshEnabled {
		var workspace string
		var node int
		if err := db.QueryRow("SELECT workspace,node FROM mesh_identity").Scan(&workspace, &node); err != nil {
			db.Close()
			return nil, err
		}
		// Schema migrations may rebuild a replicated table. Reinstall its
		// journal triggers before serving any writes, even if the network
		// configuration is absent or the other nodes are offline.
		if _, err := store.EnableMesh(workspace, node); err != nil {
			db.Close()
			return nil, err
		}
	}
	return store, nil
}

// Keep cancellation atomic with the streaming guard. Recovery uses the last
// observed tool timestamp when the actual stop time is unknown.
const cancelStreamingSQL = `UPDATE channel_messages SET status=?,
 work_json=CASE WHEN json_valid(work_json) THEN
 CASE WHEN json_type(work_json)='object' THEN json_set(work_json,
 '$.Tools', CASE WHEN json_valid(tools_json) THEN json_array_length(tools_json) ELSE 0 END,
 '$.Millis',max(coalesce(json_extract(work_json,'$.Millis'),0),
 coalesce(?, (SELECT max(max(coalesce(j.value->>'started_ms',0),coalesce(j.value->>'ended_ms',0)))
 FROM json_each(CASE WHEN json_valid(tools_json) THEN tools_json ELSE '[]' END) j WHERE j.type='object'),created_at)-created_at))
 ELSE work_json END ELSE work_json END WHERE status=? AND `

// RecoverInterrupted is called by the desktop process after it owns the
// workspace. Opening another database handle must not cancel a live turn.
func (s *Store) RecoverInterrupted(processStart time.Time) error {
	extra := ""
	if s.meshNode.Load() != 0 {
		extra = " AND channel_id IN (SELECT channel FROM mesh_owner WHERE node=(SELECT node FROM mesh_identity))"
	}
	_, err := s.db.Exec(cancelStreamingSQL+"sender_type=? AND created_at<?"+extra,
		MessageCancelled, nil, MessageStreaming, SenderMember, processStart.UnixMilli())
	if err != nil {
		return fmt.Errorf("channels: recover interrupted messages: %w", err)
	}
	return nil
}

// Close releases the underlying database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func initSchema(db *sql.DB) error {
	stmts := []string{
		`PRAGMA foreign_keys = ON;`,
		`CREATE TABLE IF NOT EXISTS channels (
			id TEXT PRIMARY KEY,
			project_key TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			lead_member_id TEXT NOT NULL DEFAULT '',
			max_auto_hops INTEGER NOT NULL DEFAULT 6,
			roster_version INTEGER NOT NULL DEFAULT 1,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS channel_topics (
			id TEXT PRIMARY KEY,
			channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT 'general',
			status TEXT NOT NULL DEFAULT 'open',
			description TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_channel_topics_channel ON channel_topics(channel_id, status, updated_at);`,
		`CREATE TABLE IF NOT EXISTS channel_members (
			id TEXT PRIMARY KEY,
			channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
			handle TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			agent_kind TEXT NOT NULL,
			model TEXT NOT NULL DEFAULT '',
			remote TEXT NOT NULL DEFAULT '',
			work_dir TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT '',
			persona TEXT NOT NULL DEFAULT '',
			skills_json TEXT NOT NULL DEFAULT '[]',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			compact_percent INTEGER NOT NULL DEFAULT 0,
			billion_context INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 1,
			session_id TEXT NOT NULL DEFAULT '',
			config_version INTEGER NOT NULL DEFAULT 1,
			last_seen_msg_id INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_channel_members_channel ON channel_members(channel_id);`,
		`CREATE TABLE IF NOT EXISTS channel_member_quota (
			member_id TEXT PRIMARY KEY REFERENCES channel_members(id) ON DELETE CASCADE,
			until_ms INTEGER NOT NULL,
			reason TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS channel_policies (
			id TEXT PRIMARY KEY,
			channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
			remote TEXT NOT NULL DEFAULT '',
			deny TEXT NOT NULL,
			match_text TEXT NOT NULL DEFAULT '',
			why TEXT NOT NULL DEFAULT '',
			reroute TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_channel_policies_channel ON channel_policies(channel_id);`,
		`CREATE TABLE IF NOT EXISTS channel_topic_member_state (
			topic_id TEXT NOT NULL REFERENCES channel_topics(id) ON DELETE CASCADE,
			member_id TEXT NOT NULL REFERENCES channel_members(id) ON DELETE CASCADE,
			session_id TEXT NOT NULL DEFAULT '',
			last_seen_msg_id INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (topic_id, member_id)
		);`,
		`CREATE TABLE IF NOT EXISTS channel_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
			topic_id TEXT NOT NULL DEFAULT '',
			sender_type TEXT NOT NULL,
			sender_id TEXT NOT NULL DEFAULT '',
			sender_name TEXT NOT NULL DEFAULT '',
			sender_handle TEXT NOT NULL DEFAULT '',
			sender_kind TEXT NOT NULL DEFAULT '',
			sender_remote TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'codebay_ui',
			text TEXT NOT NULL DEFAULT '',
			mentions_json TEXT NOT NULL DEFAULT '[]',
			tools_json TEXT NOT NULL DEFAULT '[]',
			images_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'done',
			error TEXT NOT NULL DEFAULT '',
			hop INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_channel_messages_channel_id ON channel_messages(channel_id, id);`,
		`CREATE TABLE IF NOT EXISTS channel_external_bindings (
			id TEXT PRIMARY KEY,
			channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
			provider TEXT NOT NULL,
			external_id TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 0,
			meta_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_channel_ext_channel ON channel_external_bindings(channel_id);`,
		`CREATE TABLE IF NOT EXISTS channel_known_sessions (
			session_id TEXT PRIMARY KEY,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS channel_turn_snapshots (
			message_id INTEGER PRIMARY KEY,
			channel_id TEXT NOT NULL,
			topic_id TEXT NOT NULL,
			member_id TEXT NOT NULL,
			remote TEXT NOT NULL DEFAULT '',
			work_dir TEXT NOT NULL DEFAULT '',
			before_tree TEXT NOT NULL,
			after_tree TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_channel_turn_snapshots_topic ON channel_turn_snapshots(topic_id, message_id);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("channels: init schema: %w", err)
		}
	}
	if err := initArchivesSchema(db); err != nil {
		return err
	}
	return nil
}

// migrateTopics upgrades pre-topic databases seamlessly: adds topic_id to
// channel_messages if missing, ensures every channel has a default topic,
// attaches orphan messages to it, and migrates per-member session cursors.
func migrateTopics(db *sql.DB, meshEnabled bool) error {
	hasTopicCol, err := tableHasColumn(db, "channel_messages", "topic_id")
	if err != nil {
		return err
	}
	if !hasTopicCol {
		if _, err := db.Exec(`ALTER TABLE channel_messages ADD COLUMN topic_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("channels: migrate add topic_id: %w", err)
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_channel_messages_topic_id ON channel_messages(topic_id, id)`); err != nil {
		return fmt.Errorf("channels: migrate topic index: %w", err)
	}

	if meshEnabled {
		return nil
	}
	rows, err := db.Query(`SELECT id, created_at, updated_at FROM channels`)
	if err != nil {
		return fmt.Errorf("channels: migrate list channels: %w", err)
	}
	type chRow struct {
		id               string
		created, updated int64
	}
	var chs []chRow
	for rows.Next() {
		var r chRow
		if err := rows.Scan(&r.id, &r.created, &r.updated); err != nil {
			rows.Close()
			return err
		}
		chs = append(chs, r)
	}
	rows.Close()

	for _, ch := range chs {
		var topicID string
		err := db.QueryRow(`SELECT id FROM channel_topics WHERE channel_id=? ORDER BY created_at ASC LIMIT 1`, ch.id).Scan(&topicID)
		if errors.Is(err, sql.ErrNoRows) {
			topicID = newID("top")
			if _, err := db.Exec(
				`INSERT INTO channel_topics(id, channel_id, title, kind, status, description, created_at, updated_at)
				 VALUES(?, ?, ?, ?, ?, '', ?, ?)`,
				topicID, ch.id, "默认对话", string(TopicGeneral), string(TopicOpen), ch.created, ch.updated,
			); err != nil {
				return fmt.Errorf("channels: migrate default topic: %w", err)
			}
			// Migrate legacy per-member session_id / last_seen_msg_id to this default topic.
			_, _ = db.Exec(
				`INSERT OR IGNORE INTO channel_topic_member_state(topic_id, member_id, session_id, last_seen_msg_id, updated_at)
				 SELECT ?, id, session_id, last_seen_msg_id, updated_at
				 FROM channel_members WHERE channel_id=? AND (session_id<>'' OR last_seen_msg_id>0)`,
				topicID, ch.id,
			)
		} else if err != nil {
			return err
		}
		_, _ = db.Exec(`UPDATE channel_messages SET topic_id=? WHERE channel_id=? AND topic_id=''`, topicID, ch.id)
	}
	return nil
}

// migrateKnownSessions backfills channel_known_sessions from any existing
// per-topic or legacy per-member provider session IDs so historical channel
// conversations stay hidden from Agent session lists even after topics or
// members are cleared or deleted.
func migrateKnownSessions(db *sql.DB) error {
	stmts := []string{
		`INSERT OR IGNORE INTO channel_known_sessions(session_id, created_at)
		 SELECT session_id, updated_at FROM channel_topic_member_state WHERE session_id <> ''`,
		`INSERT OR IGNORE INTO channel_known_sessions(session_id, created_at)
		 SELECT session_id, updated_at FROM channel_members WHERE session_id <> ''`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("channels: migrate known sessions: %w", err)
		}
	}
	return nil
}

// migrateMainTopics marks a main topic for legacy channels that predate
// is_main, using the same fallback rule as Channel.MainTopic so later SQL can
// reliably identify each channel's main conversation.
func migrateMainTopics(db *sql.DB) error {
	rows, err := db.Query(`SELECT c.id FROM channels c WHERE NOT EXISTS (
		SELECT 1 FROM channel_topics t WHERE t.channel_id=c.id AND t.is_main=1
	)`)
	if err != nil {
		return fmt.Errorf("channels: migrate list mainless channels: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range ids {
		tRows, err := db.Query(
			`SELECT id, title, kind, status, is_main, parent_msg_id, created_at
			 FROM channel_topics WHERE channel_id=?`, id,
		)
		if err != nil {
			return fmt.Errorf("channels: migrate load topics: %w", err)
		}
		var topics []Topic
		for tRows.Next() {
			var t Topic
			var kind, status string
			var isMain int
			var created int64
			if err := tRows.Scan(&t.ID, &t.Title, &kind, &status, &isMain, &t.ParentMsgID, &created); err != nil {
				tRows.Close()
				return err
			}
			t.IsMain = isMain != 0
			t.Kind = NormalizeTopicKind(TopicKind(kind))
			t.Status = TopicStatus(status)
			t.CreatedAt = time.UnixMilli(created)
			topics = append(topics, t)
		}
		if err := tRows.Err(); err != nil {
			tRows.Close()
			return err
		}
		tRows.Close()
		ch := Channel{ID: id, Topics: topics}
		if main, ok := ch.MainTopic(); ok {
			if _, err := db.Exec(`UPDATE channel_topics SET is_main=1 WHERE id=?`, main.ID); err != nil {
				return fmt.Errorf("channels: migrate main topic: %w", err)
			}
		}
	}
	return nil
}

func tableHasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func newID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}

// CreateChannel inserts a new project-scoped channel, any initial members, and
// a default topic if none were provided.
func (s *Store) CreateChannel(ch Channel) (Channel, error) {
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	ch.Kind = NormalizeChannelKind(ch.Kind)
	ch.DMProfileID = strings.TrimSpace(ch.DMProfileID)
	ch.ProjectKey = strings.TrimSpace(ch.ProjectKey)
	ch.Name = strings.TrimSpace(ch.Name)
	if ch.Kind == ChannelGroup && ch.ProjectKey == "" {
		return Channel{}, errors.New("channels: project_key is required")
	}
	if ch.Name == "" {
		return Channel{}, errors.New("channels: name is required")
	}
	if node := s.meshNode.Load(); node != 0 {
		// A caller-chosen immutable identity could be created on two
		// partitioned nodes, assigning two execution owners. The service
		// allocates a permanent node namespace; replication imports rows
		// directly and legacy standalone IDs remain valid unchanged.
		if ch.ID != "" {
			return Channel{}, errors.New("mesh channel id must be assigned by the server")
		}
		ch.ID = newID(fmt.Sprintf("ch-%02x", node))
	} else if ch.ID == "" {
		ch.ID = newID("ch")
	}
	if ch.Kind == ChannelDM {
		ch.Collaboration.Mode = "direct"
	}
	if err := ch.Collaboration.ValidateRoutes(); err != nil {
		return Channel{}, err
	}
	ch.MaxAutoHops = ch.EffectiveMaxAutoHops()
	ch.IsolationMode = NormalizeIsolationMode(ch.IsolationMode)
	now := time.Now().UnixMilli()
	ch.CreatedAt = time.UnixMilli(now)
	ch.UpdatedAt = ch.CreatedAt

	_, err := s.db.Exec(
		`INSERT INTO channels(id, kind, dm_profile_id, avatar, pinned, project_key, name, description, lead_member_id, max_auto_hops, collaboration_json, isolation_mode, roster_version, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		ch.ID, string(ch.Kind), ch.DMProfileID, strings.TrimSpace(ch.Avatar), boolInt(ch.Pinned), ch.ProjectKey, ch.Name, strings.TrimSpace(ch.Description), ch.LeadMemberID, ch.MaxAutoHops, ch.Collaboration, string(ch.IsolationMode), now, now,
	)
	if err != nil {
		return Channel{}, fmt.Errorf("channels: insert channel: %w", err)
	}

	for _, m := range ch.Members {
		m.ChannelID = ch.ID
		if _, err := s.AddMember(m); err != nil {
			return Channel{}, err
		}
	}

	if len(ch.Topics) == 0 {
		if _, err := s.CreateTopic(Topic{
			ChannelID: ch.ID,
			Title:     "默认对话",
			Kind:      TopicGeneral,
			Status:    TopicOpen,
			IsMain:    true,
		}); err != nil {
			return Channel{}, err
		}
	} else {
		for _, t := range ch.Topics {
			t.ChannelID = ch.ID
			if _, err := s.CreateTopic(t); err != nil {
				return Channel{}, err
			}
		}
	}
	return s.GetChannel(ch.ID)
}

// UpdateChannel updates a channel's metadata and bumps roster_version so active
// member sessions re-inject updated channel context on their next turn.
func (s *Store) UpdateChannel(ch Channel) (Channel, error) {
	ch.Kind = NormalizeChannelKind(ch.Kind)
	ch.DMProfileID = strings.TrimSpace(ch.DMProfileID)
	ch.ProjectKey = strings.TrimSpace(ch.ProjectKey)
	ch.Name = strings.TrimSpace(ch.Name)
	if ch.ID == "" {
		return Channel{}, errors.New("channels: id is required")
	}
	if (ch.Kind == ChannelGroup && ch.ProjectKey == "") || ch.Name == "" {
		return Channel{}, errors.New("channels: project_key and name are required")
	}
	if ch.Kind == ChannelDM {
		ch.Collaboration.Mode = "direct"
	}
	if err := ch.Collaboration.ValidateRoutes(); err != nil {
		return Channel{}, err
	}
	ch.MaxAutoHops = ch.EffectiveMaxAutoHops()
	ch.IsolationMode = NormalizeIsolationMode(ch.IsolationMode)
	now := time.Now().UnixMilli()
	res, err := s.db.Exec(
		`UPDATE channels
		 SET kind=?, dm_profile_id=?, avatar=?, pinned=?, project_key=?, name=?, description=?, lead_member_id=?, max_auto_hops=?, collaboration_json=?, isolation_mode=?, roster_version=roster_version+1, updated_at=?
		 WHERE id=?`,
		string(ch.Kind), ch.DMProfileID, strings.TrimSpace(ch.Avatar), boolInt(ch.Pinned), ch.ProjectKey, ch.Name, strings.TrimSpace(ch.Description), ch.LeadMemberID, ch.MaxAutoHops, ch.Collaboration, string(ch.IsolationMode), now, ch.ID,
	)
	if err != nil {
		return Channel{}, fmt.Errorf("channels: update channel: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Channel{}, ErrNotFound
	}
	return s.GetChannel(ch.ID)
}

// SetChannelAvatar updates only the channel avatar without bumping updated_at
// or roster_version so message ordering and active sessions stay untouched.
func (s *Store) SetChannelAvatar(id, avatar string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("channels: id is required")
	}
	res, err := s.db.Exec(`UPDATE channels SET avatar=? WHERE id=?`, strings.TrimSpace(avatar), id)
	if err != nil {
		return fmt.Errorf("channels: set channel avatar: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetChannelPinned toggles the pinned flag without bumping updated_at or
// roster_version so message ordering and active sessions stay untouched.
func (s *Store) SetChannelPinned(id string, pinned bool) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("channels: id is required")
	}
	res, err := s.db.Exec(`UPDATE channels SET pinned=? WHERE id=?`, boolInt(pinned), id)
	if err != nil {
		return fmt.Errorf("channels: set channel pinned: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetChannelHiddenInAll toggles whether a channel row stays out of the "All"
// list without bumping updated_at or roster_version so message ordering and
// active sessions stay untouched.
func (s *Store) SetChannelHiddenInAll(id string, hidden bool) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("channels: id is required")
	}
	res, err := s.db.Exec(`UPDATE channels SET hidden_in_all=? WHERE id=?`, boolInt(hidden), id)
	if err != nil {
		return fmt.Errorf("channels: set channel hidden_in_all: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteChannel deletes a channel along with its topics, members, messages, and bindings.
func (s *Store) DeleteChannel(id string) error {
	res, err := s.db.Exec(`DELETE FROM channels WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("channels: delete channel: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetChannel returns one channel with its ordered members, topics, and bindings.
func (s *Store) GetChannel(id string) (Channel, error) {
	var ch Channel
	var created, updated int64
	var rosterVer, pinned, hidden int
	var isoMode, kind string
	err := s.db.QueryRow(
		`SELECT id, kind, dm_profile_id, avatar, pinned, hidden_in_all, project_key, name, description, lead_member_id, max_auto_hops, collaboration_json, isolation_mode, roster_version, created_at, updated_at,
             (SELECT COUNT(*) FROM channel_knowledge k WHERE k.channel_id=channels.id)
		 FROM channels WHERE id=?`, id,
	).Scan(&ch.ID, &kind, &ch.DMProfileID, &ch.Avatar, &pinned, &hidden, &ch.ProjectKey, &ch.Name, &ch.Description, &ch.LeadMemberID, &ch.MaxAutoHops, &ch.Collaboration, &isoMode, &rosterVer, &created, &updated, &ch.KnowledgeCount)
	ch.Pinned = pinned != 0
	ch.HiddenInAll = hidden != 0
	ch.Kind = NormalizeChannelKind(ChannelKind(kind))
	ch.IsolationMode = NormalizeIsolationMode(IsolationMode(isoMode))
	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, ErrNotFound
	}
	if err != nil {
		return Channel{}, fmt.Errorf("channels: get channel: %w", err)
	}
	ch.CreatedAt = time.UnixMilli(created)
	ch.UpdatedAt = time.UnixMilli(updated)
	ch.ArchiveCount = s.CountTopicArchives(ch.ID)

	members, err := s.listMembers(ch.ID)
	if err != nil {
		return Channel{}, err
	}
	ch.Members = members
	ch.syncDMName()

	rules, err := s.ListPolicies(ch.ID)
	if err != nil {
		return Channel{}, err
	}
	ch.Policies = rules

	topics, err := s.ListTopics(ch.ID)
	if err != nil {
		return Channel{}, err
	}
	ch.Topics = topics

	bindings, err := s.ListExternalBindings(ch.ID)
	if err != nil {
		return Channel{}, err
	}
	ch.ExternalBindings = bindings
	return ch, nil
}

// ChannelRosterVersion returns the monotonically increasing version bumped on
// any channel or member roster edit.
func (s *Store) ChannelRosterVersion(channelID string) int {
	var ver int
	_ = s.db.QueryRow(`SELECT roster_version FROM channels WHERE id=?`, channelID).Scan(&ver)
	return ver
}

// ListChannels returns all channels ordered by project_key then name.
// Child collections are loaded in bulk (5 queries total) to avoid N+1 scans.
func (s *Store) ListChannels() ([]Channel, error) {
	rows, err := s.db.Query(
		`SELECT id, kind, dm_profile_id, avatar, pinned, hidden_in_all, project_key, name, description, lead_member_id, max_auto_hops, collaboration_json, isolation_mode, created_at, updated_at,
             (SELECT COUNT(*) FROM channel_knowledge k WHERE k.channel_id=channels.id)
		 FROM channels ORDER BY LOWER(project_key) ASC, LOWER(name) ASC, created_at ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list channels: %w", err)
	}
	defer rows.Close()

	var out []Channel
	index := map[string]int{}
	for rows.Next() {
		var ch Channel
		var kind, isoMode string
		var pinned, hidden int
		var created, updated int64
		if err := rows.Scan(&ch.ID, &kind, &ch.DMProfileID, &ch.Avatar, &pinned, &hidden, &ch.ProjectKey, &ch.Name, &ch.Description, &ch.LeadMemberID, &ch.MaxAutoHops, &ch.Collaboration, &isoMode, &created, &updated, &ch.KnowledgeCount); err != nil {
			return nil, fmt.Errorf("channels: scan channel: %w", err)
		}
		ch.Pinned = pinned != 0
		ch.HiddenInAll = hidden != 0
		ch.Kind = NormalizeChannelKind(ChannelKind(kind))
		ch.IsolationMode = NormalizeIsolationMode(IsolationMode(isoMode))
		ch.CreatedAt = time.UnixMilli(created)
		ch.UpdatedAt = time.UnixMilli(updated)
		index[ch.ID] = len(out)
		out = append(out, ch)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].ArchiveCount = s.CountTopicArchives(out[i].ID)
	}
	if len(out) == 0 {
		return out, nil
	}

	// Bulk-load profiles and members.
	profiles := s.loadProfileMap()
	mRows, err := s.db.Query(
		`SELECT id, channel_id, handle, display_name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
		        role, persona, skills_json, skill_mode, auto_approve, compact_percent, billion_context, enabled, session_id,
		        config_version, last_seen_msg_id, profile_id, overrides_json, created_at, updated_at
		 FROM channel_members ORDER BY created_at ASC, rowid ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list members bulk: %w", err)
	}
	for mRows.Next() {
		var m Member
		var memberKind, roleKind, skillsJSON, ovJSON string
		var autoApprove, biliCtx, enabled int
		var created, updated int64
		if err := mRows.Scan(
			&m.ID, &m.ChannelID, &m.Handle, &m.DisplayName, &m.Avatar, &m.AgentKind, &m.Model, &m.ThoughtLevel, &m.PermissionMode, &memberKind, &roleKind, &m.Remote, &m.WorkDir,
			&m.Role, &m.Persona, &skillsJSON, &m.SkillMode, &autoApprove, &m.CompactPercent, &biliCtx, &enabled, &m.SessionID,
			&m.ConfigVersion, &m.LastSeenMsgID, &m.ProfileID, &ovJSON, &created, &updated,
		); err != nil {
			mRows.Close()
			return nil, fmt.Errorf("channels: scan member bulk: %w", err)
		}
		_ = json.Unmarshal([]byte(skillsJSON), &m.Skills)
		m.Kind = NormalizeMemberKind(MemberKind(memberKind))
		m.RoleKind = NormalizeRoleKind(RoleKind(roleKind))
		m.AutoApprove = autoApprove != 0
		m.CompactPercent = NormalizeCompactPercent(m.CompactPercent)
		m.BillionContext = biliCtx != 0
		m.Enabled = enabled != 0
		m.ProfileOverrides = decodeProfileOverrides(ovJSON)
		if m.ProfileID != "" && profiles != nil {
			if p, ok := profiles[m.ProfileID]; ok {
				m = applyProfile(m, p)
			}
		}
		m.CreatedAt = time.UnixMilli(created)
		m.UpdatedAt = time.UnixMilli(updated)
		if idx, ok := index[m.ChannelID]; ok {
			out[idx].Members = append(out[idx].Members, m)
		}
	}
	if err := mRows.Err(); err != nil {
		mRows.Close()
		return nil, err
	}
	mRows.Close()
	for i := range out {
		out[i].syncDMName()
	}

	// Bulk-load policies.
	pRows, err := s.db.Query(
		`SELECT id, channel_id, remote, deny, match_text, why, reroute, created_at
		 FROM channel_policies ORDER BY created_at ASC, rowid ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list policies bulk: %w", err)
	}
	for pRows.Next() {
		var r policy.Rule
		var deny string
		var created int64
		if err := pRows.Scan(&r.ID, &r.ChannelID, &r.Remote, &deny, &r.Match, &r.Why, &r.Reroute, &created); err != nil {
			pRows.Close()
			return nil, err
		}
		r.Deny = policy.Capability(deny)
		r.CreatedAt = created
		if idx, ok := index[r.ChannelID]; ok {
			out[idx].Policies = append(out[idx].Policies, r)
		}
	}
	if err := pRows.Err(); err != nil {
		pRows.Close()
		return nil, err
	}
	pRows.Close()

	// Bulk-load topics.
	tRows, err := s.db.Query(
		`SELECT id, channel_id, title, kind, status, is_main, parent_msg_id, description, done_means, verify_command, verify_remote, verify_workdir, verify_json, isolation_mode, exec_mode, next_hint, workdir_overrides_json, created_at, updated_at
		 FROM channel_topics
		 ORDER BY CASE WHEN status='open' THEN 0 ELSE 1 END ASC, updated_at DESC, created_at ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list topics bulk: %w", err)
	}
	for tRows.Next() {
		var t Topic
		var kind, status, verifyJSON, isoMode, overridesJSON string
		var isMain int
		var created, updated int64
		if err := tRows.Scan(&t.ID, &t.ChannelID, &t.Title, &kind, &status, &isMain, &t.ParentMsgID, &t.Description,
			&t.DoneMeans, &t.VerifyCommand, &t.VerifyRemote, &t.VerifyWorkDir, &verifyJSON,
			&isoMode, &t.ExecMode, &t.NextHint, &overridesJSON, &created, &updated); err != nil {
			tRows.Close()
			return nil, fmt.Errorf("channels: scan topic bulk: %w", err)
		}
		t.IsMain = isMain != 0
		t.Kind = NormalizeTopicKind(TopicKind(kind))
		t.Status = TopicStatus(status)
		t.IsolationMode = NormalizeIsolationMode(IsolationMode(isoMode))
		t.WorkDirOverrides = decodeWorkDirOverrides(overridesJSON)
		decodeVerify(&t, verifyJSON)
		t.CreatedAt = time.UnixMilli(created)
		t.UpdatedAt = time.UnixMilli(updated)
		if idx, ok := index[t.ChannelID]; ok {
			out[idx].Topics = append(out[idx].Topics, t)
		}
	}
	if err := tRows.Err(); err != nil {
		tRows.Close()
		return nil, err
	}
	tRows.Close()

	// Bulk-load external bindings.
	bRows, err := s.db.Query(
		`SELECT id, channel_id, provider, external_id, name, enabled, meta_json, created_at
		 FROM channel_external_bindings ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list external bindings bulk: %w", err)
	}
	for bRows.Next() {
		var b ExternalBinding
		var enabled int
		var created int64
		if err := bRows.Scan(&b.ID, &b.ChannelID, &b.Provider, &b.ExternalID, &b.Name, &enabled, &b.MetaJSON, &created); err != nil {
			bRows.Close()
			return nil, err
		}
		b.Enabled = enabled != 0
		b.CreatedAt = time.UnixMilli(created)
		if idx, ok := index[b.ChannelID]; ok {
			out[idx].ExternalBindings = append(out[idx].ExternalBindings, b)
		}
	}
	if err := bRows.Err(); err != nil {
		bRows.Close()
		return nil, err
	}
	bRows.Close()
	return out, nil
}

// CreateTopic adds a new isolated topic under a channel.
func (s *Store) CreateTopic(t Topic, autoTitle ...bool) (Topic, error) {
	t.ChannelID = strings.TrimSpace(t.ChannelID)
	t.Title = strings.TrimSpace(t.Title)
	t.Description = strings.TrimSpace(t.Description)
	if t.ChannelID == "" {
		return Topic{}, errors.New("channels: topic channel_id is required")
	}
	if t.Title == "" {
		return Topic{}, errors.New("channels: topic title is required")
	}
	if t.ID == "" {
		t.ID = newID("top")
	}
	t.Kind = NormalizeTopicKind(t.Kind)
	if t.Status != TopicResolved {
		t.Status = TopicOpen
	}
	t.IsolationMode = NormalizeIsolationMode(t.IsolationMode)
	if t.ExecMode != "read_only" && t.ExecMode != "normal" {
		t.ExecMode = ""
	}
	now := time.Now().UnixMilli()
	t.CreatedAt = time.UnixMilli(now)
	t.UpdatedAt = t.CreatedAt

	tx, err := s.db.Begin()
	if err != nil {
		return Topic{}, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(
		`INSERT INTO channel_topics(id, channel_id, title, kind, status, is_main, parent_msg_id, description,
		 done_means, verify_command, verify_remote, verify_workdir, verify_json, isolation_mode, exec_mode, workdir_overrides_json, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.ChannelID, t.Title, string(t.Kind), string(t.Status), boolInt(t.IsMain), t.ParentMsgID, t.Description,
		t.DoneMeans, t.VerifyCommand, t.VerifyRemote, t.VerifyWorkDir, encodeVerify(t.Verify),
		string(t.IsolationMode), t.ExecMode, encodeWorkDirOverrides(t.WorkDirOverrides), now, now,
	)
	if err != nil {
		return Topic{}, fmt.Errorf("channels: insert topic: %w", err)
	}
	if len(autoTitle) > 0 {
		if err = setTopicAutoTitle(tx, t.ID, t.Title, autoTitle[0]); err != nil {
			return Topic{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return Topic{}, err
	}
	return t, nil
}

// UpdateTopic updates a topic's title, kind, status, and description.
func (s *Store) UpdateTopic(t Topic, autoTitle ...bool) (Topic, error) {
	t.Title = strings.TrimSpace(t.Title)
	t.Description = strings.TrimSpace(t.Description)
	if t.ID == "" || t.Title == "" {
		return Topic{}, errors.New("channels: topic id and title are required")
	}
	t.Kind = NormalizeTopicKind(t.Kind)
	if t.Status != TopicResolved {
		t.Status = TopicOpen
	}
	t.IsolationMode = NormalizeIsolationMode(t.IsolationMode)
	if t.ExecMode != "read_only" && t.ExecMode != "normal" {
		t.ExecMode = ""
	}
	now := time.Now().UnixMilli()
	tx, err := s.db.Begin()
	if err != nil {
		return Topic{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(
		`UPDATE channel_topics SET title=?, kind=?, status=?, is_main=?, parent_msg_id=?, description=?,
		 done_means=?, verify_command=?, verify_remote=?, verify_workdir=?, isolation_mode=?, exec_mode=?, workdir_overrides_json=?, updated_at=? WHERE id=?`,
		t.Title, string(t.Kind), string(t.Status), boolInt(t.IsMain), t.ParentMsgID, t.Description,
		t.DoneMeans, t.VerifyCommand, t.VerifyRemote, t.VerifyWorkDir,
		string(t.IsolationMode), t.ExecMode, encodeWorkDirOverrides(t.WorkDirOverrides), now, t.ID,
	)
	if err != nil {
		return Topic{}, fmt.Errorf("channels: update topic: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Topic{}, ErrNotFound
	}
	if len(autoTitle) > 0 {
		if err = setTopicAutoTitle(tx, t.ID, t.Title, autoTitle[0]); err != nil {
			return Topic{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return Topic{}, err
	}
	return s.GetTopic(t.ID)
}

// UpdateTopicNextHint persists the hidden next-step input hint for a topic
// without bumping updated_at so topic list ordering stays stable.
func (s *Store) UpdateTopicNextHint(topicID, hint string) error {
	if topicID == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE channel_topics SET next_hint=? WHERE id=?`, strings.TrimSpace(hint), topicID)
	return err
}

// SetTopicStatus changes only a topic's open/resolved status without bumping
// updated_at so resolving or reopening never rewrites historical ordering.
func (s *Store) SetTopicStatus(topicID string, status TopicStatus) error {
	if strings.TrimSpace(topicID) == "" {
		return errors.New("channels: topic id is required")
	}
	if status != TopicResolved {
		status = TopicOpen
	}
	res, err := s.db.Exec(`UPDATE channel_topics SET status=? WHERE id=?`, string(status), topicID)
	if err != nil {
		return fmt.Errorf("channels: set topic status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteTopic removes a topic along with its messages and per-topic member states.
func (s *Store) DeleteTopic(topicID string) (channelID string, err error) {
	t, err := s.GetTopic(topicID)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM channel_messages WHERE topic_id=?`, topicID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM channel_topics WHERE id=?`, topicID); err != nil {
		return "", fmt.Errorf("channels: delete topic: %w", err)
	}
	return t.ChannelID, tx.Commit()
}

// GetTopic loads one topic by ID.
func (s *Store) GetTopic(topicID string) (Topic, error) {
	var t Topic
	var kind, status string
	var verifyJSON, isoMode, overridesJSON string
	var isMain int
	var created, updated int64
	err := s.db.QueryRow(
		`SELECT id, channel_id, title, kind, status, is_main, parent_msg_id, description, done_means, verify_command, verify_remote, verify_workdir, verify_json, isolation_mode, exec_mode, next_hint, workdir_overrides_json, created_at, updated_at
		 FROM channel_topics WHERE id=?`, topicID,
	).Scan(&t.ID, &t.ChannelID, &t.Title, &kind, &status, &isMain, &t.ParentMsgID, &t.Description, &t.DoneMeans, &t.VerifyCommand, &t.VerifyRemote, &t.VerifyWorkDir, &verifyJSON, &isoMode, &t.ExecMode, &t.NextHint, &overridesJSON, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Topic{}, ErrNotFound
	}
	if err != nil {
		return Topic{}, fmt.Errorf("channels: get topic: %w", err)
	}
	t.IsMain = isMain != 0
	t.Kind = NormalizeTopicKind(TopicKind(kind))
	t.Status = TopicStatus(status)
	t.IsolationMode = NormalizeIsolationMode(IsolationMode(isoMode))
	t.WorkDirOverrides = decodeWorkDirOverrides(overridesJSON)
	decodeVerify(&t, verifyJSON)
	t.CreatedAt = time.UnixMilli(created)
	t.UpdatedAt = time.UnixMilli(updated)
	return t, nil
}

// ListTopics returns all topics in channelID: open topics first (most recently
// active first), followed by resolved topics.
func (s *Store) ListTopics(channelID string) ([]Topic, error) {
	rows, err := s.db.Query(
		`SELECT id, channel_id, title, kind, status, is_main, parent_msg_id, description, done_means, verify_command, verify_remote, verify_workdir, verify_json, isolation_mode, exec_mode, next_hint, workdir_overrides_json, created_at, updated_at
		 FROM channel_topics
		 WHERE channel_id=?
		 ORDER BY CASE WHEN status='open' THEN 0 ELSE 1 END ASC, updated_at DESC, created_at ASC`,
		channelID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list topics: %w", err)
	}
	defer rows.Close()
	var out []Topic
	for rows.Next() {
		var t Topic
		var kind, status string
		var verifyJSON, isoMode, overridesJSON string
		var isMain int
		var created, updated int64
		if err := rows.Scan(&t.ID, &t.ChannelID, &t.Title, &kind, &status, &isMain, &t.ParentMsgID, &t.Description,
			&t.DoneMeans, &t.VerifyCommand, &t.VerifyRemote, &t.VerifyWorkDir, &verifyJSON,
			&isoMode, &t.ExecMode, &t.NextHint, &overridesJSON, &created, &updated); err != nil {
			return nil, fmt.Errorf("channels: scan topic: %w", err)
		}
		t.IsMain = isMain != 0
		t.Kind = NormalizeTopicKind(TopicKind(kind))
		t.Status = TopicStatus(status)
		t.IsolationMode = NormalizeIsolationMode(IsolationMode(isoMode))
		t.WorkDirOverrides = decodeWorkDirOverrides(overridesJSON)
		decodeVerify(&t, verifyJSON)
		t.CreatedAt = time.UnixMilli(created)
		t.UpdatedAt = time.UnixMilli(updated)
		out = append(out, t)
	}
	return out, rows.Err()
}

// DefaultTopicID returns the main topic (or first open topic) in channelID,
// creating a default topic if the channel currently has none.
func (s *Store) DefaultTopicID(channelID string) (string, error) {
	topics, err := s.ListTopics(channelID)
	if err != nil {
		return "", err
	}
	for _, t := range topics {
		if t.IsMain {
			return t.ID, nil
		}
	}
	if len(topics) > 0 {
		return topics[0].ID, nil
	}
	created, err := s.CreateTopic(Topic{
		ChannelID: channelID,
		Title:     "默认对话",
		Kind:      TopicGeneral,
		Status:    TopicOpen,
		IsMain:    true,
	})
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

// EnsureMainTopic returns the explicit is_main topic for channelID, creating a
// new main feed topic if legacy data only has standalone topics.
func (s *Store) EnsureMainTopic(channelID string) (Topic, error) {
	topics, err := s.ListTopics(channelID)
	if err != nil {
		return Topic{}, err
	}
	for _, t := range topics {
		if t.IsMain {
			return t, nil
		}
	}
	return s.CreateTopic(Topic{
		ChannelID: channelID,
		Title:     "群消息",
		Kind:      TopicGeneral,
		Status:    TopicOpen,
		IsMain:    true,
	})
}

// GetMessage loads a single persisted message by primary key.
func (s *Store) GetMessage(id int64) (Message, error) {
	rows, err := s.db.Query(
		`SELECT id, channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
		        sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
		        status, error, hop, created_at, trigger_id, work_json
		 FROM channel_messages WHERE id=?`, id,
	)
	if err != nil {
		return Message{}, fmt.Errorf("channels: get message: %w", err)
	}
	defer rows.Close()
	msgs, err := scanMessages(rows)
	if err != nil {
		return Message{}, err
	}
	if len(msgs) == 0 {
		return Message{}, ErrNotFound
	}
	return msgs[0], nil
}

// FindOrCreateMessageThread returns the topic anchored to parentMsg.ID inside
// channelID, creating one if it does not yet exist.
func (s *Store) FindOrCreateMessageThread(channelID string, parentMsg Message) (Topic, error) {
	if channelID == "" || parentMsg.ID <= 0 {
		return Topic{}, errors.New("channels: channel_id and parent_msg.id are required")
	}
	topics, err := s.ListTopics(channelID)
	if err != nil {
		return Topic{}, err
	}
	for _, t := range topics {
		if t.ParentMsgID == parentMsg.ID {
			return t, nil
		}
	}
	title := strings.TrimSpace(strings.ReplaceAll(parentMsg.Text, "\n", " "))
	runes := []rune(title)
	if len(runes) > 36 {
		title = string(runes[:36]) + "…"
	}
	if title == "" {
		title = fmt.Sprintf("消息 #%d 的话题", parentMsg.ID)
	}
	return s.CreateTopic(Topic{
		ChannelID:   channelID,
		Title:       title,
		Kind:        TopicGeneral,
		Status:      TopicOpen,
		ParentMsgID: parentMsg.ID,
	})
}

// ListThreadSummaries aggregates reply counts and participant names for every
// message-anchored topic inside channelID.
func (s *Store) ListThreadSummaries(channelID string) (map[int64]ThreadSummary, error) {
	rows, err := s.db.Query(
		`SELECT id, title, parent_msg_id, updated_at
		 FROM channel_topics
		 WHERE channel_id=? AND parent_msg_id>0`,
		channelID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list thread topics: %w", err)
	}
	defer rows.Close()

	out := map[int64]ThreadSummary{}
	byTopic := map[string]int64{}
	for rows.Next() {
		var sum ThreadSummary
		var updated int64
		if err := rows.Scan(&sum.TopicID, &sum.Title, &sum.ParentMsgID, &updated); err != nil {
			return nil, fmt.Errorf("channels: scan thread topic: %w", err)
		}
		sum.LastReplyAt = time.UnixMilli(updated)
		out[sum.ParentMsgID] = sum
		byTopic[sum.TopicID] = sum.ParentMsgID
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(byTopic) == 0 {
		return out, nil
	}

	mRows, err := s.db.Query(
		`SELECT m.topic_id, m.sender_type, m.sender_name, m.created_at
		 FROM channel_messages m
		 JOIN channel_topics t ON t.id = m.topic_id
		 WHERE t.channel_id=? AND t.parent_msg_id>0 AND m.sender_type<>'system'
		 ORDER BY m.id ASC`,
		channelID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list thread replies: %w", err)
	}
	defer mRows.Close()

	seenNames := map[int64]map[string]bool{}
	for mRows.Next() {
		var topicID, senderType, senderName string
		var created int64
		if err := mRows.Scan(&topicID, &senderType, &senderName, &created); err != nil {
			return nil, fmt.Errorf("channels: scan thread reply: %w", err)
		}
		parentID, ok := byTopic[topicID]
		if !ok {
			continue
		}
		sum := out[parentID]
		sum.ReplyCount++
		if ts := time.UnixMilli(created); ts.After(sum.LastReplyAt) {
			sum.LastReplyAt = ts
		}
		name := strings.TrimSpace(senderName)
		if name == "" && SenderType(senderType) == SenderUser {
			name = "你"
		}
		if name != "" {
			if seenNames[parentID] == nil {
				seenNames[parentID] = map[string]bool{}
			}
			if !seenNames[parentID][name] && len(sum.Participants) < 3 {
				seenNames[parentID][name] = true
				sum.Participants = append(sum.Participants, name)
			}
		}
		out[parentID] = sum
	}
	return out, mRows.Err()
}

// ListChannelPreviews returns the latest non-system message per channel for
// sidebar preview rows.
func (s *Store) ListChannelPreviews() (map[string]ChannelPreview, error) {
	rows, err := s.db.Query(
		`SELECT m.channel_id, m.sender_name, m.sender_type, m.text, m.created_at
		 FROM channel_messages m
		 JOIN (
		   SELECT t.channel_id, MAX(m.id) AS max_id
		   FROM channel_topics t
		   JOIN channels c ON c.id = t.channel_id
		   JOIN channel_messages m ON m.topic_id = t.id
		   WHERE (c.kind='dm' OR t.is_main=1)
		     AND m.status!='archived' AND m.sender_type!='system' AND m.source!='channel_mcp'
		   GROUP BY t.channel_id
		 ) latest ON latest.max_id = m.id`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list channel previews: %w", err)
	}
	defer rows.Close()
	out := map[string]ChannelPreview{}
	for rows.Next() {
		var pv ChannelPreview
		var senderType string
		var created int64
		if err := rows.Scan(&pv.ChannelID, &pv.SenderName, &senderType, &pv.Text, &created); err != nil {
			return nil, fmt.Errorf("channels: scan channel preview: %w", err)
		}
		if strings.TrimSpace(pv.SenderName) == "" && SenderType(senderType) == SenderUser {
			pv.SenderName = "你"
		}
		pv.Text = strings.TrimSpace(strings.ReplaceAll(pv.Text, "\n", " "))
		pv.CreatedAt = time.UnixMilli(created)
		out[pv.ChannelID] = pv
	}
	return out, rows.Err()
}

// FindOrCreateDMByProfile reuses an existing DM bound to profile.ID or creates
// a new 1v1 DM channel with a single enabled member linked to the profile.
func (s *Store) FindOrCreateDMByProfile(profile MemberProfile) (Channel, error) {
	profile.ID = strings.TrimSpace(profile.ID)
	profile.Name = strings.TrimSpace(profile.Name)
	if profile.Name == "" {
		return Channel{}, errors.New("channels: profile name is required")
	}
	if profile.ID != "" {
		channels, err := s.ListChannels()
		if err != nil {
			return Channel{}, err
		}
		for _, ch := range channels {
			if ch.IsDM() && ch.DMProfileID == profile.ID {
				return ch, nil
			}
		}
	}
	handle := NormalizeHandle(profile.Handle)
	member := Member{
		Handle:         handle,
		DisplayName:    profile.Name,
		Avatar:         profile.Avatar,
		AgentKind:      profile.AgentKind,
		Model:          profile.Model,
		ThoughtLevel:   profile.ThoughtLevel,
		PermissionMode: profile.PermissionMode,
		Kind:           profile.Kind,
		RoleKind:       profile.RoleKind,
		Remote:         profile.Remote,
		WorkDir:        profile.WorkDir,
		Role:           profile.Role,
		Persona:        profile.Persona,
		SkillMode:      profile.EffectiveSkillMode(),
		Skills:         append([]string(nil), profile.Skills...),
		AutoApprove:    profile.AutoApprove,
		CompactPercent: profile.CompactPercent,
		BillionContext: profile.BillionContext,
		Enabled:        true,
		ProfileID:      profile.ID,
	}
	return s.CreateDMChannel(member, profile.ID)
}

// CreateDMChannel reuses a matching existing 1v1 DM or creates a new one for
// member with direct (no-relay) collaboration mode.
func (s *Store) CreateDMChannel(member Member, profileID string) (Channel, error) {
	profileID = strings.TrimSpace(profileID)
	existing, err := s.ListChannels()
	if err != nil {
		return Channel{}, err
	}
	for _, ch := range existing {
		if !ch.IsDM() {
			continue
		}
		if profileID != "" {
			if ch.DMProfileID == profileID {
				return ch, nil
			}
			continue
		}
		if ch.DMProfileID != "" {
			continue
		}
		if m, ok := ch.DMMember(); ok && m.ProfileID == "" {
			if strings.EqualFold(NormalizeHandle(m.Handle), NormalizeHandle(member.Handle)) &&
				strings.EqualFold(strings.TrimSpace(m.AgentKind), strings.TrimSpace(member.AgentKind)) &&
				strings.TrimSpace(m.Remote) == strings.TrimSpace(member.Remote) &&
				strings.TrimSpace(m.WorkDir) == strings.TrimSpace(member.WorkDir) {
				return ch, nil
			}
		}
	}
	member.ID = newID("mem")
	member.ChannelID = ""
	member.Enabled = true
	member.ProfileID = profileID
	member.Handle = NormalizeHandle(member.Handle)
	name := strings.TrimSpace(member.Label())
	if name == "" {
		name = member.Handle
	}
	if name == "" {
		name = "Bot"
	}
	ch, err := s.CreateChannel(Channel{
		Kind:          ChannelDM,
		DMProfileID:   profileID,
		Name:          name,
		LeadMemberID:  member.ID,
		Collaboration: Collaboration{Mode: "direct"},
		Members:       []Member{member},
	})
	if err != nil {
		return Channel{}, err
	}
	return ch, nil
}

// GetTopicMemberState returns the persisted ACP session_id and read cursor for
// one member inside one specific topic.
func (s *Store) GetTopicMemberState(topicID, memberID string) (sessionID string, lastSeen int64, err error) {
	err = s.db.QueryRow(
		`SELECT session_id, last_seen_msg_id FROM channel_topic_member_state WHERE topic_id=? AND member_id=?`,
		topicID, memberID,
	).Scan(&sessionID, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	return sessionID, lastSeen, err
}

// UpdateTopicMemberSession persists the ACP session_id bound to (topic, member)
// and permanently records it in channel_known_sessions so the underlying agent
// transcript is excluded from standalone Agent session lists.
func (s *Store) UpdateTopicMemberSession(topicID, memberID, sessionID string) error {
	return s.UpdateTopicMemberSessionWithEngine(topicID, memberID, sessionID, "")
}

// UpdateTopicMemberSessionWithEngine atomically persists the resume binding and
// the context engine that owns sessionID. Any write failure rolls back the
// topic binding too, so a restart can never resume a builtin session as legacy.
func (s *Store) UpdateTopicMemberSessionWithEngine(topicID, memberID, sessionID, engine string) error {
	now := time.Now().UnixMilli()
	id := strings.TrimSpace(sessionID)
	engine = strings.TrimSpace(engine)
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("channels: begin session update: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(
		`INSERT INTO channel_topic_member_state(topic_id, member_id, session_id, last_seen_msg_id, updated_at)
		 VALUES(?, ?, ?, 0, ?)
		 ON CONFLICT(topic_id, member_id) DO UPDATE SET session_id=excluded.session_id, updated_at=excluded.updated_at`,
		topicID, memberID, sessionID, now,
	); err != nil {
		return fmt.Errorf("channels: update topic member session: %w", err)
	}
	if id != "" {
		if _, err := tx.Exec(
			`INSERT INTO channel_known_sessions(session_id, created_at, context_engine) VALUES(?, ?, ?)
			 ON CONFLICT(session_id) DO UPDATE SET context_engine=excluded.context_engine
			 WHERE channel_known_sessions.context_engine='' AND excluded.context_engine<>''`,
			id, now, engine,
		); err != nil {
			return fmt.Errorf("channels: record known session context engine: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("channels: commit session update: %w", err)
	}
	return nil
}

// RecordKnownSessionID permanently marks a provider session ID as belonging to
// a channel member so it never surfaces in standalone Agent session lists.
func (s *Store) RecordKnownSessionID(sessionID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil
	}
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO channel_known_sessions(session_id, created_at) VALUES(?, ?)`,
		id, time.Now().UnixMilli(),
	)
	return err
}

// SessionContextEngine returns the context engine recorded for a provider
// session. An empty result means the session predates engine tracking.
func (s *Store) SessionContextEngine(sessionID string) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return "", nil
	}
	var engine string
	err := s.db.QueryRow(`SELECT context_engine FROM channel_known_sessions WHERE session_id=?`, id).Scan(&engine)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("channels: get session context engine: %w", err)
	}
	return strings.TrimSpace(engine), nil
}

// SetSessionContextEngine persists the engine that actually owns a provider
// session so later resumes keep it after settings changes or restarts.
func (s *Store) SetSessionContextEngine(sessionID, engine string) error {
	if s == nil || s.db == nil {
		return nil
	}
	id := strings.TrimSpace(sessionID)
	engine = strings.TrimSpace(engine)
	if id == "" || engine == "" {
		return nil
	}
	now := time.Now().UnixMilli()
	_, err := s.db.Exec(
		`INSERT INTO channel_known_sessions(session_id, created_at, context_engine) VALUES(?, ?, ?)
		 ON CONFLICT(session_id) DO UPDATE SET context_engine=excluded.context_engine`,
		id, now, engine,
	)
	if err != nil {
		return fmt.Errorf("channels: set session context engine: %w", err)
	}
	return nil
}

// ListKnownSessionIDs returns all provider session IDs ever associated with any
// channel topic or member.
func (s *Store) ListKnownSessionIDs() (map[string]bool, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT session_id FROM channel_known_sessions WHERE session_id <> ''
		 UNION
		 SELECT session_id FROM channel_topic_member_state WHERE session_id <> ''
		 UNION
		 SELECT session_id FROM channel_members WHERE session_id <> ''`,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list known sessions: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	return out, rows.Err()
}

// UpdateTopicMemberLastSeen advances (topic, member)'s read cursor monotonically.
func (s *Store) UpdateTopicMemberLastSeen(topicID, memberID string, msgID int64) error {
	now := time.Now().UnixMilli()
	_, err := s.db.Exec(
		`INSERT INTO channel_topic_member_state(topic_id, member_id, session_id, last_seen_msg_id, updated_at)
		 VALUES(?, ?, '', ?, ?)
		 ON CONFLICT(topic_id, member_id) DO UPDATE SET last_seen_msg_id=MAX(last_seen_msg_id, excluded.last_seen_msg_id), updated_at=excluded.updated_at`,
		topicID, memberID, msgID, now,
	)
	return err
}

// ResetTopicMemberSession clears the member's ACP session and cursor for one topic.
func (s *Store) ResetTopicMemberSession(topicID, memberID string) error {
	_, err := s.db.Exec(`DELETE FROM channel_topic_member_state WHERE topic_id=? AND member_id=?`, topicID, memberID)
	return err
}

// TopicMemberSync summarizes one member's persisted message sync cursor and
// unread delta within a topic.
type TopicMemberSync struct {
	MemberID      string
	SessionID     string
	ReadSeq       int64
	LastSeenMsgID int64
	LatestSeq     int64
	LatestMsgID   int64
	UnreadCount   int
	UpdatedAt     time.Time
}

// ListTopicMemberSync returns per-member sync cursors and unread counts for a
// topic alongside the topic's latest published sequence and message ID.
func (s *Store) ListTopicMemberSync(topicID string) (map[string]TopicMemberSync, int64, int64, error) {
	var prefs Collaboration
	if err := s.db.QueryRow("SELECT collaboration_json FROM channels JOIN channel_topics t ON t.channel_id=channels.id WHERE t.id=?", topicID).Scan(&prefs); err != nil {
		return nil, 0, 0, err
	}
	out := map[string]TopicMemberSync{}
	if !prefs.SharedChatEnabled() {
		return out, 0, 0, nil
	}
	// One filtered publication set for every member, including those without a cursor.
	rows, err := s.db.Query(`WITH visible AS (
 SELECT p.seq, m.id, m.sender_type, m.sender_id FROM channel_publications p JOIN channel_messages m ON m.id=p.message
 WHERE p.topic=? AND m.status='done'`+prefs.historyFilter()+`)
 SELECT a.id,coalesce(s.session_id,''),coalesce(s.read_seq,0),coalesce(s.last_seen_msg_id,0),coalesce(s.updated_at,0),
 coalesce(max(v.seq),0),coalesce(max(v.id),0),
 count(CASE WHEN v.seq>coalesce(s.read_seq,0) AND NOT (v.sender_type='member' AND v.sender_id=a.id) THEN 1 END)
 FROM channel_topics t JOIN channel_members a ON a.channel_id=t.channel_id
 LEFT JOIN channel_topic_member_state s ON s.topic_id=t.id AND s.member_id=a.id
 LEFT JOIN visible v ON true WHERE t.id=? GROUP BY a.id`, topicID, topicID)
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()
	var latestSeq, latestID int64
	for rows.Next() {
		var st TopicMemberSync
		var updated int64
		if err := rows.Scan(&st.MemberID, &st.SessionID, &st.ReadSeq, &st.LastSeenMsgID, &updated, &latestSeq, &latestID, &st.UnreadCount); err != nil {
			return nil, 0, 0, err
		}
		st.LatestSeq, st.LatestMsgID = latestSeq, latestID
		if updated > 0 {
			st.UpdatedAt = time.UnixMilli(updated)
		}
		out[st.MemberID] = st
	}
	return out, latestSeq, latestID, rows.Err()
}

// ListMembers returns every member of a channel. Callers must treat the
// slice as read-only.
func (s *Store) ListMembers(channelID string) ([]Member, error) {
	return s.listMembers(channelID)
}

func (s *Store) listMembers(channelID string) ([]Member, error) {
	profiles := s.loadProfileMap()
	rows, err := s.db.Query(
		`SELECT id, channel_id, handle, display_name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
		        role, persona, skills_json, skill_mode, auto_approve, compact_percent, billion_context, enabled, session_id,
		        config_version, last_seen_msg_id, profile_id, overrides_json, created_at, updated_at
		 FROM channel_members WHERE channel_id=? ORDER BY created_at ASC, rowid ASC`, channelID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list members: %w", err)
	}
	defer rows.Close()

	var out []Member
	for rows.Next() {
		var m Member
		var memberKind, roleKind string
		var skillsJSON, ovJSON string
		var autoApprove, biliCtx, enabled int
		var created, updated int64
		if err := rows.Scan(
			&m.ID, &m.ChannelID, &m.Handle, &m.DisplayName, &m.Avatar, &m.AgentKind, &m.Model, &m.ThoughtLevel, &m.PermissionMode, &memberKind, &roleKind, &m.Remote, &m.WorkDir,
			&m.Role, &m.Persona, &skillsJSON, &m.SkillMode, &autoApprove, &m.CompactPercent, &biliCtx, &enabled, &m.SessionID,
			&m.ConfigVersion, &m.LastSeenMsgID, &m.ProfileID, &ovJSON, &created, &updated,
		); err != nil {
			return nil, fmt.Errorf("channels: scan member: %w", err)
		}
		_ = json.Unmarshal([]byte(skillsJSON), &m.Skills)
		m.Kind = NormalizeMemberKind(MemberKind(memberKind))
		m.RoleKind = NormalizeRoleKind(RoleKind(roleKind))
		m.AutoApprove = autoApprove != 0
		m.CompactPercent = NormalizeCompactPercent(m.CompactPercent)
		m.BillionContext = biliCtx != 0
		m.Enabled = enabled != 0
		m.ProfileOverrides = decodeProfileOverrides(ovJSON)
		if m.ProfileID != "" && profiles != nil {
			if p, ok := profiles[m.ProfileID]; ok {
				m = applyProfile(m, p)
			}
		}
		m.CreatedAt = time.UnixMilli(created)
		m.UpdatedAt = time.UnixMilli(updated)
		out = append(out, m)
	}
	return out, rows.Err()
}

// AddMember adds one shared ACP member to a channel, enforcing unique handle
// within the channel and bumping the channel roster version.
func (s *Store) AddMember(m Member) (Member, error) {
	m.ChannelID = strings.TrimSpace(m.ChannelID)
	m.Handle = NormalizeHandle(m.Handle)
	m.DisplayName = strings.TrimSpace(m.DisplayName)
	m.AgentKind = strings.TrimSpace(m.AgentKind)
	normalizeMemberClasses(&m)
	m.Remote = strings.TrimSpace(m.Remote)
	m.WorkDir = strings.TrimSpace(m.WorkDir)
	m.Role = strings.TrimSpace(m.Role)
	m.Skills = CleanSkills(m.Skills)
	m.CompactPercent = NormalizeCompactPercent(m.CompactPercent)

	if m.ChannelID == "" {
		return Member{}, errors.New("channels: channel_id is required")
	}
	if m.Handle == "" {
		m.Handle = generateUniqueMemberHandle(s.db, m.ChannelID)
	}
	if m.AgentKind == "" {
		return Member{}, errors.New("channels: agent_kind is required")
	}
	if m.WorkDir == "" {
		return Member{}, errors.New("channels: work_dir is required")
	}
	if err := s.ensureHandleUnique(m.ChannelID, m.Handle, ""); err != nil {
		return Member{}, err
	}
	m.ProfileID = strings.TrimSpace(m.ProfileID)
	if m.ProfileID != "" {
		if len(m.ProfileOverrides) == 0 {
			if prof, perr := s.GetMemberProfile(m.ProfileID); perr == nil {
				m.ProfileOverrides = ComputeProfileOverrides(m, prof)
			}
		}
	} else {
		m.ProfileOverrides = nil
	}
	if m.ID == "" {
		m.ID = newID("mem")
	}
	if m.DisplayName == "" {
		m.DisplayName = m.Handle
	}
	if m.ConfigVersion <= 0 {
		m.ConfigVersion = 1
	}
	skillsJSON, _ := json.Marshal(m.Skills)
	now := time.Now().UnixMilli()
	m.CreatedAt = time.UnixMilli(now)
	m.UpdatedAt = m.CreatedAt

	_, err := s.db.Exec(
		`INSERT INTO channel_members(
			id, channel_id, handle, display_name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
			role, persona, skills_json, skill_mode, auto_approve, compact_percent, billion_context, enabled, session_id,
			config_version, last_seen_msg_id, profile_id, overrides_json, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.ChannelID, m.Handle, m.DisplayName, m.Avatar, m.AgentKind, m.Model, m.ThoughtLevel, m.PermissionMode,
		string(m.Kind), string(m.RoleKind), m.Remote, m.WorkDir,
		m.Role, m.Persona, string(skillsJSON), m.EffectiveSkillMode(), boolInt(m.AutoApprove), m.CompactPercent, boolInt(m.BillionContext), boolInt(m.Enabled),
		m.SessionID, m.ConfigVersion, m.LastSeenMsgID, strings.TrimSpace(m.ProfileID), encodeProfileOverrides(m.ProfileOverrides), now, now,
	)
	if err != nil {
		return Member{}, fmt.Errorf("channels: insert member: %w", err)
	}
	_, _ = s.db.Exec(`UPDATE channels SET roster_version=roster_version+1, updated_at=? WHERE id=?`, now, m.ChannelID)
	return m, nil
}

// SetMemberEnabled applies a sidebar toggle without writing a stale roster
// snapshot over later edits to the member's avatar or other settings.
func (s *Store) SetMemberEnabled(channelID, memberID string, enabled bool) error {
	now := time.Now().UnixMilli()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE channel_members SET enabled=?, config_version=config_version+1, updated_at=? WHERE channel_id=? AND id=?`, boolInt(enabled), now, channelID, memberID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	if _, err = tx.Exec(`UPDATE channels SET roster_version=roster_version+1, updated_at=? WHERE id=?`, now, channelID); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateMember edits a member's persona, role, skills, display name, endpoint,
// or flags. Handle is immutable once assigned. When endpoint
// (agent_kind/remote/work_dir/billion_context) changes, all per-topic
// session_id bindings for this member are cleared and endpointChanged is true.
func (s *Store) UpdateMember(m Member) (updated Member, endpointChanged bool, err error) {
	existing, err := s.GetMember(m.ID)
	if err != nil {
		return Member{}, false, err
	}
	m.ChannelID = existing.ChannelID
	reqHandle := NormalizeHandle(m.Handle)
	existingHandle := NormalizeHandle(existing.Handle)
	if existingHandle != "" && reqHandle != "" && !strings.EqualFold(reqHandle, existingHandle) {
		return Member{}, false, ErrHandleImmutable
	}
	m.Handle = existing.Handle
	m.DisplayName = strings.TrimSpace(m.DisplayName)
	m.AgentKind = strings.TrimSpace(m.AgentKind)
	normalizeMemberClasses(&m)
	m.Remote = strings.TrimSpace(m.Remote)
	m.WorkDir = strings.TrimSpace(m.WorkDir)
	m.Role = strings.TrimSpace(m.Role)
	m.Skills = CleanSkills(m.Skills)
	m.CompactPercent = NormalizeCompactPercent(m.CompactPercent)
	m.ProfileID = strings.TrimSpace(m.ProfileID)

	if m.Handle == "" || m.AgentKind == "" || m.WorkDir == "" {
		return Member{}, false, errors.New("channels: handle, agent_kind and work_dir are required")
	}
	if m.DisplayName == "" {
		m.DisplayName = m.Handle
	}
	if m.ProfileID != "" {
		if prof, perr := s.GetMemberProfile(m.ProfileID); perr == nil {
			m.ProfileOverrides = ComputeProfileOverrides(m, prof)
		}
	} else {
		m.ProfileOverrides = nil
	}
	endpointChanged = existing.EndpointChanged(m)
	sessionID := existing.SessionID
	if endpointChanged {
		sessionID = ""
		_, _ = s.db.Exec(`UPDATE channel_topic_member_state SET session_id='',read_seq=0,last_seen_msg_id=0 WHERE member_id=?`, m.ID)
	}
	nextVer := existing.ConfigVersion + 1
	skillsJSON, _ := json.Marshal(m.Skills)
	now := time.Now().UnixMilli()

	_, err = s.db.Exec(
		`UPDATE channel_members
		 SET display_name=?, avatar=?, agent_kind=?, model=?, thought_level=?, permission_mode=?, kind=?, role_kind=?, remote=?, work_dir=?,
		     role=?, persona=?, skills_json=?,skill_mode=?, auto_approve=?, compact_percent=?, billion_context=?, enabled=?,
		     session_id=?, config_version=?, profile_id=?, overrides_json=?, updated_at=?
		 WHERE id=?`,
		m.DisplayName, m.Avatar, m.AgentKind, m.Model, m.ThoughtLevel, m.PermissionMode, string(m.Kind), string(m.RoleKind), m.Remote, m.WorkDir,
		m.Role, m.Persona, string(skillsJSON), m.EffectiveSkillMode(), boolInt(m.AutoApprove), m.CompactPercent, boolInt(m.BillionContext), boolInt(m.Enabled),
		sessionID, nextVer, m.ProfileID, encodeProfileOverrides(m.ProfileOverrides), now, m.ID,
	)
	if err != nil {
		return Member{}, false, fmt.Errorf("channels: update member: %w", err)
	}
	if endpointChanged || existing.Model != m.Model {
		s.clearQuotaCooldown(m.ID)
	}
	_, _ = s.db.Exec(`UPDATE channels SET roster_version=roster_version+1, updated_at=? WHERE id=?`, now, m.ChannelID)
	var channelKind string
	if qerr := s.db.QueryRow(`SELECT kind FROM channels WHERE id=?`, m.ChannelID).Scan(&channelKind); qerr == nil && NormalizeChannelKind(ChannelKind(channelKind)) == ChannelDM {
		if existing.ProfileID != "" && m.ProfileID == "" {
			if _, err := s.db.Exec(`UPDATE channels SET dm_profile_id='' WHERE id=?`, m.ChannelID); err != nil {
				return Member{}, endpointChanged, fmt.Errorf("channels: clear dm profile: %w", err)
			}
		}
	}
	fresh, err := s.GetMember(m.ID)
	if err != nil {
		return fresh, endpointChanged, err
	}
	if NormalizeChannelKind(ChannelKind(channelKind)) == ChannelDM {
		if name := fresh.Label(); name != "" {
			if _, err := s.db.Exec(`UPDATE channels SET name=? WHERE id=?`, name, m.ChannelID); err != nil {
				return Member{}, endpointChanged, fmt.Errorf("channels: sync dm name: %w", err)
			}
		}
	}
	return fresh, endpointChanged, nil
}

// GetMember loads one member by ID.
func (s *Store) GetMember(memberID string) (Member, error) {
	var m Member
	var memberKind, roleKind string
	var skillsJSON, ovJSON string
	var autoApprove, biliCtx, enabled int
	var created, updated int64
	err := s.db.QueryRow(
		`SELECT id, channel_id, handle, display_name, avatar, agent_kind, model, thought_level, permission_mode, kind, role_kind, remote, work_dir,
		        role, persona, skills_json, skill_mode, auto_approve, compact_percent, billion_context, enabled, session_id,
		        config_version, last_seen_msg_id, profile_id, overrides_json, created_at, updated_at
		 FROM channel_members WHERE id=?`, memberID,
	).Scan(
		&m.ID, &m.ChannelID, &m.Handle, &m.DisplayName, &m.Avatar, &m.AgentKind, &m.Model, &m.ThoughtLevel, &m.PermissionMode, &memberKind, &roleKind, &m.Remote, &m.WorkDir,
		&m.Role, &m.Persona, &skillsJSON, &m.SkillMode, &autoApprove, &m.CompactPercent, &biliCtx, &enabled, &m.SessionID,
		&m.ConfigVersion, &m.LastSeenMsgID, &m.ProfileID, &ovJSON, &created, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, ErrNotFound
	}
	if err != nil {
		return Member{}, fmt.Errorf("channels: get member: %w", err)
	}
	_ = json.Unmarshal([]byte(skillsJSON), &m.Skills)
	m.Kind = NormalizeMemberKind(MemberKind(memberKind))
	m.RoleKind = NormalizeRoleKind(RoleKind(roleKind))
	m.AutoApprove = autoApprove != 0
	m.CompactPercent = NormalizeCompactPercent(m.CompactPercent)
	m.BillionContext = biliCtx != 0
	m.Enabled = enabled != 0
	m.ProfileOverrides = decodeProfileOverrides(ovJSON)
	if m.ProfileID != "" {
		if p, perr := s.GetMemberProfile(m.ProfileID); perr == nil {
			m = applyProfile(m, p)
		}
	}
	m.CreatedAt = time.UnixMilli(created)
	m.UpdatedAt = time.UnixMilli(updated)
	return m, nil
}

// DeleteMember removes one member from its channel and clears lead_member_id if
// that member was the channel lead.
func (s *Store) DeleteMember(memberID string) (channelID string, err error) {
	m, err := s.GetMember(memberID)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var pref Collaboration
	if err = tx.QueryRow("SELECT collaboration_json FROM channels WHERE id=?", m.ChannelID).Scan(&pref); err != nil {
		return "", err
	}
	if _, err = tx.Exec("DELETE FROM channel_members WHERE id=?", memberID); err != nil {
		return "", fmt.Errorf("channels: delete member: %w", err)
	}
	for _, id := range []*string{&pref.Developer, &pref.Builder, &pref.Investigator} {
		if *id == memberID {
			*id = ""
		}
	}
	for i := range pref.Routes {
		if pref.Routes[i].MemberID == memberID {
			pref.Routes[i].MemberID = ""
		}
	}
	_, err = tx.Exec(`UPDATE channels SET lead_member_id=CASE WHEN lead_member_id=? THEN '' ELSE lead_member_id END,
 collaboration_json=?,roster_version=roster_version+1,updated_at=? WHERE id=?`, memberID, pref, time.Now().UnixMilli(), m.ChannelID)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return m.ChannelID, nil
}

func (s *Store) ensureHandleUnique(channelID, handle, ignoreMemberID string) error {
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(1) FROM channel_members WHERE channel_id=? AND LOWER(handle)=LOWER(?) AND id<>?`,
		channelID, handle, ignoreMemberID,
	).Scan(&count)
	if err != nil {
		return fmt.Errorf("channels: check handle: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("channels: handle @%s already exists in this channel", handle)
	}
	return nil
}

// AppendMessage inserts a new message into a topic timeline and returns it
// populated with its assigned ID.
func (s *Store) AppendMessage(msg Message) (Message, error) {
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	if msg.ChannelID == "" {
		return Message{}, errors.New("channels: message channel_id is required")
	}
	if msg.TopicID == "" {
		tid, err := s.DefaultTopicID(msg.ChannelID)
		if err != nil {
			return Message{}, err
		}
		msg.TopicID = tid
	}
	if msg.Source == "" {
		msg.Source = SourceCodeBayUI
	}
	if msg.Status == "" {
		msg.Status = MessageDone
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now()
	}
	mentionsJSON, _ := json.Marshal(msg.Mentions)
	toolsJSON, _ := json.Marshal(msg.Tools)
	imagesJSON, _ := json.Marshal(msg.Images)

	tx, err := s.db.Begin()
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback()
	if s.meshNode.Load() != 0 {
		// Older databases lack a topic FK on messages. Validate inside the
		// writer transaction so a replicated topic deletion cannot race this.
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_topics WHERE id=? AND channel_id=?)", msg.TopicID, msg.ChannelID).Scan(&exists); err != nil {
			return Message{}, err
		}
		if !exists {
			return Message{}, ErrNotFound
		}
	}
	res, err := tx.Exec(
		`INSERT INTO channel_messages(id,
			channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
			sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
			status, error, hop, created_at, trigger_id
		) VALUES(`+s.messageIDExpr()+`,?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.ChannelID, msg.TopicID, string(msg.SenderType), msg.SenderID, msg.SenderName, msg.SenderHandle,
		msg.SenderKind, msg.SenderRemote, msg.Source, msg.Text, string(mentionsJSON), string(toolsJSON), string(imagesJSON),
		string(msg.Status), msg.Error, msg.Hop, msg.CreatedAt.UnixMilli(), msg.TriggerID,
	)
	if err != nil {
		return Message{}, fmt.Errorf("channels: append message: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, err
	}
	msg.ID = id
	ts := msg.CreatedAt.UnixMilli()
	if _, err = tx.Exec(`UPDATE channel_topics SET updated_at=? WHERE id=?`, ts, msg.TopicID); err != nil {
		return Message{}, err
	}
	if _, err = tx.Exec(`UPDATE channels SET updated_at=? WHERE id=?`, ts, msg.ChannelID); err != nil {
		return Message{}, err
	}
	// A fresh message in a DM or a group's main topic un-hides the channel in
	// the "All" list; standalone sub-topics must not restore the group row.
	if msg.SenderType != SenderSystem && msg.Source != "channel_mcp" && string(msg.Status) != "archived" {
		if _, err = tx.Exec(
			`UPDATE channels SET hidden_in_all=0
			 WHERE id=? AND hidden_in_all!=0
			   AND (kind='dm' OR EXISTS(SELECT 1 FROM channel_topics WHERE id=? AND is_main=1))`,
			msg.ChannelID, msg.TopicID,
		); err != nil {
			return Message{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// A late partial update must never resurrect a terminal message.
func (s *Store) updateStream(id int64, text string, tools []ToolSummary) error {
	raw, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE channel_messages SET text=?, tools_json=? WHERE id=? AND status='streaming'", text, string(raw), id)
	return err
}

func (s *Store) restartMessage(id int64, member Member) error {
	_, err := s.db.Exec(`UPDATE channel_messages SET text='',mentions_json='[]',tools_json='[]',
 status='streaming',error='',sender_kind=?,sender_remote=? WHERE id=? AND sender_id=?`,
		member.AgentKind, member.Remote, id, member.ID)
	return err
}

// UpdateMessage updates a streaming or finished message's text, mentions, tools,
// status, and error.
func (s *Store) UpdateMessage(msg Message) error {
	mentionsJSON, _ := json.Marshal(msg.Mentions)
	toolsJSON, _ := json.Marshal(msg.Tools)
	_, err := s.db.Exec(
		`UPDATE channel_messages
		 SET text=?, mentions_json=?, tools_json=?, status=?, error=?
		 WHERE id=?`,
		msg.Text, string(mentionsJSON), string(toolsJSON), string(msg.Status), msg.Error, msg.ID,
	)
	return err
}

// DeleteMessage removes one message row from a topic timeline.
func (s *Store) DeleteMessage(id int64) error {
	_, err := s.db.Exec(`DELETE FROM channel_messages WHERE id=?`, id)
	return err
}

// ListTopicMessages returns messages in topicID in chronological order. If
// limit > 0, the newest limit messages are returned (oldest-to-newest).
func (s *Store) ListTopicMessages(topicID string, limit int) ([]Message, error) {
	var rows *sql.Rows
	var err error
	if limit > 0 {
		rows, err = s.db.Query(
			`SELECT id, channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
			        sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
			        status, error, hop, created_at, trigger_id, work_json
			 FROM (
			   SELECT * FROM channel_messages WHERE status!='archived' AND topic_id=? ORDER BY id DESC LIMIT ?
			 ) ORDER BY id ASC`, topicID, limit,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT id, channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
			        sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
			        status, error, hop, created_at, trigger_id, work_json
			 FROM channel_messages WHERE status!='archived' AND topic_id=? ORDER BY id ASC`, topicID,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("channels: list topic messages: %w", err)
	}
	defer rows.Close()
	return scanMessages(rows)
}

// TopicPage reads one bounded page, including the anchor if it exists.
// Both the anchor and the adjacent-page checks are scoped to this topic.
func (s *Store) TopicPage(topic string, anchor int64, forward bool, limit int) ([]Message, bool, bool, error) {
	if limit < 1 || limit > 200 {
		return nil, false, false, fmt.Errorf("invalid page size")
	}
	direction := "id<=? ORDER BY id DESC"
	if forward {
		direction = "id>=? ORDER BY id ASC"
	}
	rows, err := s.db.Query(`SELECT id,channel_id,topic_id,sender_type,sender_id,sender_name,sender_handle,
 sender_kind,sender_remote,source,text,mentions_json,tools_json,images_json,status,error,hop,created_at,trigger_id,work_json
 FROM (SELECT * FROM channel_messages WHERE status!='archived' AND topic_id=? AND `+direction+` LIMIT ?) ORDER BY id`, topic, anchor, limit)
	if err != nil {
		return nil, false, false, err
	}
	msgs, err := scanMessages(rows)
	rows.Close()
	if err != nil || len(msgs) == 0 {
		return nil, false, false, err
	}
	var older, newer bool
	err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_messages WHERE status!='archived' AND topic_id=? AND id<?),
 EXISTS(SELECT 1 FROM channel_messages WHERE status!='archived' AND topic_id=? AND id>?)`, topic, msgs[0].ID, topic, msgs[len(msgs)-1].ID).Scan(&older, &newer)
	return msgs, older, newer, err
}

// ListTopicMessagesAfter returns messages in topicID with id > afterID (chronological).
func (s *Store) ListTopicMessagesAfter(topicID string, afterID int64) ([]Message, error) {
	rows, err := s.db.Query(
		`SELECT id, channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
		        sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
		        status, error, hop, created_at, trigger_id, work_json
		 FROM channel_messages WHERE status!='archived' AND topic_id=? AND id>? ORDER BY id ASC`, topicID, afterID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list topic messages after: %w", err)
	}
	defer rows.Close()
	return scanMessages(rows)
}

func scanMessages(rows *sql.Rows) ([]Message, error) {
	var out []Message
	for rows.Next() {
		var msg Message
		var senderType, mentionsJSON, toolsJSON, imagesJSON, status, workJSON string
		var created int64
		if err := rows.Scan(
			&msg.ID, &msg.ChannelID, &msg.TopicID, &senderType, &msg.SenderID, &msg.SenderName, &msg.SenderHandle,
			&msg.SenderKind, &msg.SenderRemote, &msg.Source, &msg.Text, &mentionsJSON, &toolsJSON, &imagesJSON,
			&status, &msg.Error, &msg.Hop, &created, &msg.TriggerID, &workJSON,
		); err != nil {
			return nil, fmt.Errorf("channels: scan message: %w", err)
		}
		msg.SenderType = SenderType(senderType)
		msg.Status = MessageStatus(status)
		_ = json.Unmarshal([]byte(mentionsJSON), &msg.Mentions)
		_ = json.Unmarshal([]byte(toolsJSON), &msg.Tools)
		normalizeCompressionHistory(msg.Tools)
		_ = json.Unmarshal([]byte(imagesJSON), &msg.Images)
		if workJSON != "" {
			var wt WorkTurn
			if json.Unmarshal([]byte(workJSON), &wt) == nil {
				msg.TurnGroup = wt.Group
				msg.WorkAction = wt.Action
				msg.DispatchMode = wt.DispatchMode
				msg.DurationMs = wt.Millis
				msg.Context = wt.Context
				msg.HasRequests = len(wt.Requests) > 0
			}
		}
		msg.CreatedAt = time.UnixMilli(created)
		out = append(out, msg)
	}
	return out, rows.Err()
}

// ClearTopicMessages deletes all messages in topicID and resets every member's
// session/cursor for that topic.
func (s *Store) ClearTopicMessages(topicID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM channel_messages WHERE topic_id=?`, topicID); err != nil {
		return fmt.Errorf("channels: clear topic messages: %w", err)
	}
	if _, err := tx.Exec(`UPDATE channel_topics SET next_hint='' WHERE id=?`, topicID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM channel_topic_member_state WHERE topic_id=?`, topicID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM channel_topic_auto_title WHERE topic_id=? AND generation<>''", topicID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListExternalBindings returns reserved external IM bindings for a channel.
func (s *Store) ListExternalBindings(channelID string) ([]ExternalBinding, error) {
	rows, err := s.db.Query(
		`SELECT id, channel_id, provider, external_id, name, enabled, meta_json, created_at
		 FROM channel_external_bindings WHERE channel_id=? ORDER BY created_at ASC`, channelID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list external bindings: %w", err)
	}
	defer rows.Close()
	var out []ExternalBinding
	for rows.Next() {
		var b ExternalBinding
		var enabled int
		var created int64
		if err := rows.Scan(&b.ID, &b.ChannelID, &b.Provider, &b.ExternalID, &b.Name, &enabled, &b.MetaJSON, &created); err != nil {
			return nil, err
		}
		b.Enabled = enabled != 0
		b.CreatedAt = time.UnixMilli(created)
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpsertExternalBinding stores a reserved external channel binding.
func (s *Store) UpsertExternalBinding(b ExternalBinding) (ExternalBinding, error) {
	if b.ChannelID == "" || b.Provider == "" || b.ExternalID == "" {
		return ExternalBinding{}, errors.New("channels: binding channel_id, provider, and external_id are required")
	}
	if b.ID == "" {
		b.ID = newID("ext")
	}
	if b.MetaJSON == "" {
		b.MetaJSON = "{}"
	}
	now := time.Now().UnixMilli()
	b.CreatedAt = time.UnixMilli(now)
	_, err := s.db.Exec(
		`INSERT INTO channel_external_bindings(id, channel_id, provider, external_id, name, enabled, meta_json, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET provider=excluded.provider, external_id=excluded.external_id,
		   name=excluded.name, enabled=excluded.enabled, meta_json=excluded.meta_json`,
		b.ID, b.ChannelID, b.Provider, b.ExternalID, b.Name, boolInt(b.Enabled), b.MetaJSON, now,
	)
	return b, err
}

// SearchTopicMessageIDs returns matching message IDs in ascending order for a
// topic (optionally restricted to IDs strictly earlier than beforeID).
func (s *Store) SearchTopicMessageIDs(topicID, query string, beforeID int64) ([]int64, error) {
	q := strings.TrimSpace(query)
	if topicID == "" || q == "" {
		return nil, nil
	}
	sqlText := `SELECT id FROM channel_messages
		WHERE topic_id=?
		  AND (
		    ('#'||id)=?
		    OR instr(lower(text), lower(?))>0
		    OR instr(lower(tools_json), lower(?))>0
		    OR instr(lower(error), lower(?))>0
		    OR instr(lower(sender_name), lower(?))>0
		    OR instr(lower(sender_handle), lower(?))>0
		  )`
	args := []any{topicID, q, q, q, q, q, q}
	if beforeID > 0 {
		sqlText += ` AND id<?`
		args = append(args, beforeID)
	}
	sqlText += ` ORDER BY id ASC`
	rows, err := s.db.Query(sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("channels: search topic message ids: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("channels: scan searched message id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
