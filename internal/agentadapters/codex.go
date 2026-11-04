package agentadapters

import (
	"container/list"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentscan"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

const (
	// codexProbeBytes covers session_meta, which Codex writes on line 1.
	codexProbeBytes = 64 * 1024
	// codexScanBytes keeps a scan off a 10-30 MB rollout's body.
	codexScanBytes = 2 * 1024 * 1024
	// codexHeaderEntries bounds the head cache; a machine holds hundreds of
	// rollouts, so this only fills after a long history.
	codexHeaderEntries = 4000
)

// Codex indexes ~/.codex/sessions/<y>/<m>/<d>/rollout-*.jsonl.
type Codex struct {
	headers *codexHeaderCache
}

// NewCodex returns the Codex adapter.
func NewCodex() *Codex {
	return &Codex{headers: newCodexHeaderCache(codexHeaderEntries)}
}

// Kind is the agent this adapter indexes.
func (*Codex) Kind() agentsession.AgentKind { return agentsession.Codex }

// Scan walks the rollout tree and keeps only the rollouts whose header cwd is
// this project. A rollout can sit in any date directory, so the walk is whole.
func (c *Codex) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	root := settings.root("~/.codex/sessions")
	if !isDir(root) {
		return nil, nil
	}
	var sessions []agentsession.AgentSession
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if err := contextErr(ctx); err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".jsonl") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !settings.fresh(info.ModTime()) {
			return nil
		}
		header, ok := c.headers.header(path, info)
		if !ok || !containsProject(header.cwd, project.Path) {
			return nil
		}
		sessions = append(sessions, scanRollout(path, header, project, info.ModTime()))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortSessions(sessions)
	return sessions, nil
}

// WatchPaths is the sessions root: the date directories under it change.
func (c *Codex) WatchPaths(settings Settings) []string {
	return watchList(settings.root("~/.codex/sessions"))
}

// codexHeader is the routing metadata read from a rollout's head.
type codexHeader struct {
	id  string
	cwd string
}

func probeRollout(path string) (codexHeader, bool) {
	head, ok := agentscan.ReadHead(path, codexProbeBytes)
	if !ok {
		return codexHeader{}, false
	}
	for _, line := range splitLines(head) {
		if !strings.Contains(line, "session_meta") {
			continue
		}
		object, ok := decodeObject(line)
		if !ok || stringValue(object, "type") != "session_meta" {
			continue
		}
		payload, _ := object["payload"].(map[string]any)
		if payload == nil {
			continue
		}
		return codexHeader{id: stringValue(payload, "id"), cwd: stringValue(payload, "cwd")}, true
	}
	return codexHeader{}, false
}

// scanRollout titles the rollout from its bounded head; the count is then a
// lower bound, which the index shows as such.
func scanRollout(path string, header codexHeader, project Project, modified time.Time) agentsession.AgentSession {
	var title string
	var lastTimestamp time.Time
	messageCount := 0

	if head, ok := agentscan.ReadHead(path, codexScanBytes); ok {
		for _, line := range splitLines(head) {
			if !strings.Contains(line, "response_item") {
				continue
			}
			object, ok := decodeObject(line)
			if !ok || stringValue(object, "type") != "response_item" {
				continue
			}
			payload, _ := object["payload"].(map[string]any)
			if payload == nil || stringValue(payload, "type") != "message" {
				continue
			}
			if when, ok := agentscan.ParseTimestamp(stringValue(object, "timestamp")); ok && when.After(lastTimestamp) {
				lastTimestamp = when
			}
			messageCount++
			if title == "" && stringValue(payload, "role") == "user" {
				title = codexText(payload["content"])
			}
		}
	}

	base := filepath.Base(path)
	lastActive := modified
	if lastTimestamp.After(lastActive) {
		lastActive = lastTimestamp
	}
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	return buildSession(
		agentsession.Codex,
		project,
		firstNonEmpty(header.id, strings.ReplaceAll(stem, "rollout-", "")),
		firstNonEmpty(firstLine(title), baseName(header.cwd), base),
		lastActive,
		countPointer(messageCount),
		path,
		map[string]string{"format": "codex-jsonl", "cwd": header.cwd},
	)
}

// codexText is the first text block of a message's content array.
func codexText(content any) string {
	blocks, _ := content.([]any)
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch stringValue(block, "type") {
		case "input_text", "output_text", "text":
			return stringValue(block, "text")
		}
	}
	return ""
}

type codexCacheKey struct {
	path     string
	size     int64
	modified time.Time
}

type codexCacheEntry struct {
	key    codexCacheKey
	header codexHeader
}

// codexHeaderCache memoizes probes: a finished rollout is immutable, so path,
// size and mtime identify its header. An LRU keeps a long history from growing
// the map without bound.
type codexHeaderCache struct {
	mu       sync.Mutex
	capacity int
	order    *list.List
	entries  map[codexCacheKey]*list.Element
}

func newCodexHeaderCache(capacity int) *codexHeaderCache {
	return &codexHeaderCache{
		capacity: capacity,
		order:    list.New(),
		entries:  map[codexCacheKey]*list.Element{},
	}
}

func (c *codexHeaderCache) header(path string, info os.FileInfo) (codexHeader, bool) {
	if c == nil {
		return probeRollout(path)
	}
	key := codexCacheKey{path: path, size: info.Size(), modified: info.ModTime()}

	c.mu.Lock()
	if element, ok := c.entries[key]; ok {
		c.order.MoveToFront(element)
		header := element.Value.(codexCacheEntry).header
		c.mu.Unlock()
		return header, true
	}
	c.mu.Unlock()

	header, ok := probeRollout(path)
	if !ok {
		return codexHeader{}, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists {
		c.entries[key] = c.order.PushFront(codexCacheEntry{key: key, header: header})
		for c.order.Len() > c.capacity {
			oldest := c.order.Back()
			if oldest == nil {
				break
			}
			c.order.Remove(oldest)
			delete(c.entries, oldest.Value.(codexCacheEntry).key)
		}
	}
	return header, true
}
