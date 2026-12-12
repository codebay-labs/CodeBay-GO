package agentsession

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// swiftSession is shaped exactly like a real session-cache.json row, including
// the URL string and the escaped slashes Foundation writes.
const swiftSession = `{
  "agent" : "openCode",
  "fileURL" : "file:\/\/\/Users\/wu\/.local\/share\/opencode\/opencode.db",
  "id" : "ses_f655fc712ffekWNAS5p6cbLbpZ",
  "lastActiveAt" : "2026-09-13T11:56:29Z",
  "messageCount" : 2,
  "projectID" : "2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E",
  "rawMeta" : {
    "cwd" : "\/Users\/wu\/xiaoduo\/01.workspace\/keban",
    "format" : "opencode-sqlite"
  },
  "title" : "New session - 2026-09-13T11:56:26.733Z"
}`

func TestSwiftJSONRoundTrip(t *testing.T) {
	var session AgentSession
	if err := json.Unmarshal([]byte(swiftSession), &session); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if session.ID != "ses_f655fc712ffekWNAS5p6cbLbpZ" || session.Agent != OpenCode {
		t.Fatalf("id/agent = %q/%q", session.ID, session.Agent)
	}
	if got := session.LastActiveAt.UTC().Format(time.RFC3339); got != "2026-09-13T11:56:29Z" {
		t.Fatalf("lastActiveAt = %s", got)
	}
	if session.MessageCount == nil || *session.MessageCount != 2 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	wantPath := "/Users/wu/.local/share/opencode/opencode.db"
	if session.FileURL == nil || session.FileURL.Path() != wantPath {
		t.Fatalf("fileURL = %v", session.FileURL)
	}
	if session.FileURLIsSharedStore() {
		t.Fatal("a transcript is not a shared store")
	}
	if session.RawMeta["format"] != "opencode-sqlite" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}

	encoded, err := json.Marshal(session)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"agent":"openCode","fileURL":"file:///Users/wu/.local/share/opencode/opencode.db","id":"ses_f655fc712ffekWNAS5p6cbLbpZ","lastActiveAt":"2026-09-13T11:56:29Z","messageCount":2,"projectID":"2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E","rawMeta":{"cwd":"/Users/wu/xiaoduo/01.workspace/keban","format":"opencode-sqlite"},"title":"New session - 2026-09-13T11:56:26.733Z"}`
	if string(encoded) != want {
		t.Fatalf("marshal mismatch:\n got %s\nwant %s", encoded, want)
	}
}

func TestNilOptionalsAreOmitted(t *testing.T) {
	session := AgentSession{
		ID: "s", Agent: ClaudeCode, ProjectID: "2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E",
		Title: "t", LastActiveAt: time.Date(2026, 9, 14, 11, 13, 33, 0, time.UTC),
	}
	encoded, err := json.Marshal(session)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{"messageCount", "fileURL"} {
		if strings.Contains(string(encoded), key) {
			t.Fatalf("%s should be omitted: %s", key, encoded)
		}
	}
	if !strings.Contains(string(encoded), `"rawMeta":{}`) {
		t.Fatalf("empty rawMeta must be an object: %s", encoded)
	}
}

func TestKindJSON(t *testing.T) {
	for _, kind := range []AgentKind{ClaudeCode, Codex, OpenCode, DeepSeek, Antigravity, OMP, Pi} {
		encoded, err := json.Marshal(kind)
		if err != nil || string(encoded) != `"`+string(kind)+`"` {
			t.Fatalf("%s encoded as %s (%v)", kind, encoded, err)
		}
	}
	var custom AgentKind
	if err := json.Unmarshal([]byte(`"custom:demo"`), &custom); err != nil {
		t.Fatalf("custom: %v", err)
	}
	if id, ok := custom.CustomID(); !ok || id != "demo" || custom != CustomKind("demo") {
		t.Fatalf("custom kind = %q, %q", custom, id)
	}
	var empty AgentKind
	if err := json.Unmarshal([]byte(`""`), &empty); err == nil {
		t.Fatal("empty kind must fail")
	}
	if (AgentKind("")).Valid() {
		t.Fatal("empty kind is not valid")
	}
}

func TestIdentityAndSharedStore(t *testing.T) {
	session := AgentSession{ID: "abc", Agent: Codex, ProjectID: "2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E"}
	if got, want := session.StableIdentity(), "codex:2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E:abc"; got != want {
		t.Fatalf("stable identity = %q", got)
	}
	session.RawMeta = map[string]string{StorageScopeKey: SharedStorageScope}
	if !session.FileURLIsSharedStore() {
		t.Fatal("shared-store scope not honored")
	}
}

func TestFileURLEncoding(t *testing.T) {
	path := "/tmp/a b/中文/x.jsonl"
	url := FileURLForPath(path)
	want := "file:///tmp/a%20b/%E4%B8%AD%E6%96%87/x.jsonl"
	if string(url) != want {
		t.Fatalf("url = %q, want %q", url, want)
	}
	if got := url.Path(); got != path {
		t.Fatalf("path = %q", got)
	}
	if got := FileURL("/already/a/path").Path(); got != "/already/a/path" {
		t.Fatalf("plain path = %q", got)
	}
}

func TestJSONRejections(t *testing.T) {
	cases := []string{
		`{"agent":"codex","id":"a","lastActiveAt":"not-a-date","projectID":"2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E"}`,
		`{"agent":"codex","id":"a","lastActiveAt":"2026-09-13T11:56:29Z","projectID":"nope"}`,
		`{"agent":"","id":"a","lastActiveAt":"2026-09-13T11:56:29Z","projectID":"2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E"}`,
	}
	for _, raw := range cases {
		var session AgentSession
		if err := json.Unmarshal([]byte(raw), &session); err == nil {
			t.Fatalf("accepted invalid session: %s", raw)
		}
	}
}
