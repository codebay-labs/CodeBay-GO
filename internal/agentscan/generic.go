package agentscan

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// IDField names where a scanner looks for the id a CLI can resume.
type IDField string

const (
	// IDSessionHeaderID is the id of the transcript's own header record.
	IDSessionHeaderID IDField = "sessionHeaderId"
	// IDFileStemUUID is the UUID suffix of "<timestamp>_<uuid>.jsonl".
	IDFileStemUUID IDField = "fileStemUUID"
	IDRolloutID    IDField = "rolloutId"
	IDSessionID    IDField = "sessionId"
	IDID           IDField = "id"
	// IDFileStem reads a "fileStem" JSON key and otherwise means the file's stem.
	IDFileStem IDField = "fileStem"
)

// TitleField names the keys holding a list title, tried before the last message.
type TitleField string

const (
	TitleTitle     TitleField = "title"
	TitleSummary   TitleField = "summary"
	TitleFirstUser TitleField = "firstUserMessage"
)

// TimestampField declares the units a transcript's numeric timestamps use.
type TimestampField string

const (
	TimestampUnixMilli   TimestampField = "unixMilli"
	TimestampUnixSeconds TimestampField = "unixSeconds"
	TimestampISO8601     TimestampField = "iso8601"
)

// MessageCountField names keys holding a message count.
type MessageCountField string

const (
	MessageCountFieldMessageCount MessageCountField = "messageCount"
	MessageCountFieldNumMessages  MessageCountField = "numMessages"
)

// DefaultExtensions are scanned when ScanOptions.FileExtensions is nil. Matching
// uses the last path extension, so the compound entries stay inert.
var DefaultExtensions = []string{"json", "jsonl", "jsonl.zst", "json.gz"}

const (
	// MaxFileBytes keeps startup and watcher refreshes cheap for heuristic formats.
	MaxFileBytes = 2 * 1024 * 1024
	// MaxObjectsPerFile bounds how many records one transcript contributes.
	MaxObjectsPerFile = 256
	// MaxFiles bounds one recursive scan.
	MaxFiles = 5000
	// The parsed-object cache is cleared wholesale rather than evicted one by one.
	maxCachedFiles   = 64
	maxCachedObjects = 64
)

// ScanOptions declares how one agent's transcripts are read.
type ScanOptions struct {
	ProjectID          string
	Agent              agentsession.AgentKind
	IDFields           []IDField
	TitleFields        []TitleField
	TimestampFields    []TimestampField
	MessageCountFields []MessageCountField
	// NamedIDFields and NamedTitleFields are plugin-declared keys tried before
	// the built-in guesses.
	NamedIDFields    []string
	NamedTitleFields []string
	// FileExtensions replaces DefaultExtensions when non-nil.
	FileExtensions []string
	// Since skips files modified before it.
	Since *time.Time
}

type cacheKey struct {
	path    string
	size    int64
	modTime time.Time
}

// GenericScanner is the adapter-shared heuristic reader for agents whose on-disk
// format is not a documented contract. It keeps a bounded parse cache keyed by
// path, size and modification time.
type GenericScanner struct {
	mu    sync.Mutex
	cache map[cacheKey][]map[string]any
}

// NewGenericScanner returns a scanner with an empty cache.
func NewGenericScanner() *GenericScanner {
	return &GenericScanner{cache: map[cacheKey][]map[string]any{}}
}

type fileEntry struct {
	path    string
	size    int64
	modTime time.Time
}

var errStopWalk = errors.New("stop walk")

// ScanRecursive parses every session file under root and returns the sessions
// newest first.
func (s *GenericScanner) ScanRecursive(root string, opts ScanOptions) []agentsession.AgentSession {
	files := collectFiles(root, opts.FileExtensions)
	sessions := make([]agentsession.AgentSession, 0, len(files))
	for _, file := range files {
		if opts.Since != nil && file.modTime.Before(*opts.Since) {
			continue
		}
		if session, ok := s.parse(file, opts); ok {
			sessions = append(sessions, session)
		}
	}
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].LastActiveAt.After(sessions[j].LastActiveAt)
	})
	return sessions
}

func collectFiles(root string, extensions []string) []fileEntry {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	accepted := make(map[string]bool, len(DefaultExtensions))
	for _, ext := range DefaultExtensions {
		accepted[ext] = true
	}
	if extensions != nil {
		accepted = make(map[string]bool, len(extensions))
		for _, ext := range extensions {
			accepted[strings.ToLower(ext)] = true
		}
	}
	var files []fileEntry
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != root && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(entry.Name()), "."))
		if !accepted[ext] {
			return nil
		}
		stat, err := entry.Info()
		if err != nil {
			return nil
		}
		files = append(files, fileEntry{path: path, size: stat.Size(), modTime: stat.ModTime()})
		if len(files) >= MaxFiles {
			return errStopWalk
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errStopWalk) {
		return nil
	}
	return files
}

func (s *GenericScanner) parse(file fileEntry, opts ScanOptions) (agentsession.AgentSession, bool) {
	objects := s.objects(file)
	if len(objects) == 0 {
		return agentsession.AgentSession{}, false
	}
	id, ok := sessionID(objects, opts.IDFields, opts.NamedIDFields, file.path)
	if !ok {
		id = fileStem(file.path)
	}

	titleFields := make([]string, 0, len(opts.NamedTitleFields)+len(opts.TitleFields))
	titleFields = append(titleFields, opts.NamedTitleFields...)
	for _, field := range opts.TitleFields {
		titleFields = append(titleFields, string(field))
	}

	var title *string
	var lastActive *time.Time
	var messageCount *int
	// Newest first, so summary fields reflect the latest record.
	for i := len(objects) - 1; i >= 0; i-- {
		object := objects[i]
		if title == nil {
			title = firstValue(object, titleFields)
			if title == nil {
				title = firstUserText(object)
			}
		}
		if lastActive == nil {
			lastActive = extractTimestamp(object, opts.TimestampFields)
		}
		if count := extractMessageCount(object, opts.MessageCountFields); count != nil {
			// A zero is not evidence of a count, and the largest wins.
			if (messageCount == nil && *count > 0) || (messageCount != nil && *count > *messageCount) {
				messageCount = count
			}
		}
	}
	if lastActive == nil {
		when := file.modTime
		lastActive = &when
	}

	projectID := opts.ProjectID
	if canonical, ok := agentsession.CanonicalProjectID(projectID); ok {
		projectID = canonical
	}
	fileURL := agentsession.FileURLForPath(file.path)
	return agentsession.AgentSession{
		ID:           id,
		Agent:        opts.Agent,
		ProjectID:    projectID,
		Title:        cleanTitle(title, filepath.Base(file.path)),
		LastActiveAt: *lastActive,
		MessageCount: messageCount,
		FileURL:      &fileURL,
		RawMeta: map[string]string{
			"format":  strings.TrimPrefix(filepath.Ext(file.path), "."),
			"scanner": "generic",
		},
	}, true
}

func (s *GenericScanner) objects(file fileEntry) []map[string]any {
	if file.size > MaxFileBytes {
		return nil
	}
	key := cacheKey{path: file.path, size: file.size, modTime: file.modTime}
	s.mu.Lock()
	cached := s.cache[key]
	s.mu.Unlock()
	if cached != nil {
		return cached
	}

	data, err := os.ReadFile(file.path)
	if err != nil {
		return nil
	}
	objects := parseDocument(data)
	if objects == nil {
		objects = parseNDJSON(data)
	}
	if len(objects) == 0 {
		return nil
	}
	s.store(key, objects)
	return objects
}

func parseDocument(data []byte) []map[string]any {
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) == 0 {
		return nil
	}
	switch trimmed[0] {
	case '{':
		var object map[string]any
		if json.Unmarshal(trimmed, &object) != nil || object == nil {
			return nil
		}
		return []map[string]any{object}
	case '[':
		var list []map[string]any
		if json.Unmarshal(trimmed, &list) != nil {
			return nil
		}
		if len(list) > MaxObjectsPerFile {
			list = list[:MaxObjectsPerFile]
		}
		return list
	}
	return nil
}

func parseNDJSON(data []byte) []map[string]any {
	if !utf8.Valid(data) {
		return nil
	}
	var objects []map[string]any
	for _, line := range strings.FieldsFunc(string(data), isNewline) {
		var object map[string]any
		if json.Unmarshal([]byte(line), &object) != nil || object == nil {
			continue
		}
		objects = append(objects, object)
		if len(objects) >= MaxObjectsPerFile {
			break
		}
	}
	return objects
}

func (s *GenericScanner) store(key cacheKey, objects []map[string]any) {
	// Rejecting oversized parses before taking the lock keeps every later reader
	// off the mutex.
	if len(objects) > maxCachedObjects {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil || len(s.cache) >= maxCachedFiles {
		s.cache = make(map[cacheKey][]map[string]any)
	}
	s.cache[key] = objects
}

func sessionID(objects []map[string]any, fields []IDField, named []string, path string) (string, bool) {
	for _, field := range fields {
		switch field {
		case IDSessionHeaderID:
			for _, object := range objects {
				if kind, _ := object["type"].(string); kind != "session" {
					continue
				}
				if value := firstValue(object, []string{"id", "sessionId"}); value != nil {
					return *value, true
				}
				break
			}
		case IDFileStemUUID:
			if value, ok := UUIDFromFileName(path); ok {
				return value, true
			}
		}
	}
	keys := append([]string{}, named...)
	for _, field := range fields {
		if key, ok := idKeyGuess(field); ok {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		for _, object := range objects {
			if value := firstValue(object, []string{key}); value != nil {
				return *value, true
			}
		}
	}
	return "", false
}

func idKeyGuess(field IDField) (string, bool) {
	switch field {
	case IDSessionHeaderID, IDFileStemUUID:
		return "", false
	default:
		return string(field), true
	}
}

func firstValue(object map[string]any, fields []string) *string {
	for _, field := range fields {
		switch value := object[field].(type) {
		case string:
			if value != "" {
				return &value
			}
		case float64:
			rendered := strconv.FormatFloat(value, 'f', -1, 64)
			return &rendered
		}
	}
	// Some agents nest the id under meta/info.
	for _, field := range fields {
		for _, nestedKey := range []string{"meta", "info"} {
			nested, ok := object[nestedKey].(map[string]any)
			if !ok {
				continue
			}
			if value, ok := nested[field].(string); ok {
				return &value
			}
		}
	}
	return nil
}

func firstUserText(object map[string]any) *string {
	messages, ok := object["messages"].([]any)
	if !ok {
		return nil
	}
	for _, raw := range messages {
		message, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := message["role"].(string); role != "user" {
			continue
		}
		if content, ok := message["content"].(string); ok {
			return &content
		}
		blocks, ok := message["content"].([]any)
		if !ok {
			continue
		}
		for _, raw := range blocks {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := block["text"].(string); ok {
				return &text
			}
		}
	}
	return nil
}

var timestampKeys = []string{
	"timestamp", "updatedAt", "updated_at", "lastActiveAt",
	"createdAt", "created_at", "mtime",
}

func extractTimestamp(object map[string]any, prefs []TimestampField) *time.Time {
	// Declared Unix timestamps take precedence: several CLIs emit those, not ISO.
	if value, ok := numberIn(object, timestampKeys); ok && hasUnixPref(prefs) {
		when := UnixTimestamp(value)
		return &when
	}
	for _, key := range timestampKeys {
		if raw, ok := object[key].(string); ok {
			if when, ok := ParseTimestamp(raw); ok {
				return &when
			}
		}
	}
	return nil
}

func hasUnixPref(prefs []TimestampField) bool {
	for _, pref := range prefs {
		if pref == TimestampUnixMilli || pref == TimestampUnixSeconds {
			return true
		}
	}
	return false
}

func numberIn(object map[string]any, keys []string) (float64, bool) {
	for _, key := range keys {
		switch value := object[key].(type) {
		case float64:
			return value, true
		case string:
			if number, err := strconv.ParseFloat(value, 64); err == nil {
				return number, true
			}
		}
	}
	return 0, false
}

func extractMessageCount(object map[string]any, prefs []MessageCountField) *int {
	keys := make([]string, 0, len(prefs)+3)
	for _, pref := range prefs {
		keys = append(keys, string(pref))
	}
	keys = append(keys, "message_count", "num_messages", "count")
	for _, key := range keys {
		switch value := object[key].(type) {
		case float64:
			count := int(value)
			return &count
		case string:
			if count, err := strconv.Atoi(value); err == nil {
				return &count
			}
		}
	}
	if messages, ok := object["messages"].([]any); ok {
		count := len(messages)
		return &count
	}
	return nil
}

func cleanTitle(title *string, fallback string) string {
	if title == nil {
		return fallback
	}
	trimmed := *title
	if lines := strings.FieldsFunc(trimmed, isNewline); len(lines) > 0 {
		trimmed = lines[0]
	}
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

func fileStem(path string) string {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	if ext == base {
		return base
	}
	return strings.TrimSuffix(base, ext)
}

func isNewline(r rune) bool {
	switch r {
	case '\n', '\r', '\v', '\f', 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}
