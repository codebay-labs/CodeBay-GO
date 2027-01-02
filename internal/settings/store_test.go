package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/paths"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	return Open(filepath.Join(t.TempDir(), "settings.json"))
}

func copyFixture(t *testing.T, name string) *Store {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return Open(path)
}

// jsonText is how a value would be written, so a filled default and a value
// read back from the file compare equal whatever Go type carries them.
func jsonText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLoadSwiftFile(t *testing.T) {
	doc, err := copyFixture(t, "swift-settings.json").Load()
	if err != nil {
		t.Fatal(err)
	}
	if doc.NeedsClientMigration() {
		t.Fatalf("markers reported missing: %v", doc.MissingMigrations)
	}
	if doc.Values["appearance"] != "light" || doc.Values["language"] != "zh-Hans" {
		t.Fatalf("known values changed: %v", doc.Values)
	}
	// Absent keys are filled with the Swift decoder's own defaults.
	if doc.Values["logLevel"] != "info" {
		t.Fatalf("logLevel %v", doc.Values["logLevel"])
	}
	terminal := doc.Values["terminal"].(map[string]any)
	if jsonText(t, terminal["fontSize"]) != "13" {
		t.Fatalf("terminal.fontSize %v", terminal["fontSize"])
	}
	if terminal["shell"] != nil {
		t.Fatalf("a null field was not left nil: %v", terminal["shell"])
	}
	agents := doc.Values["agents"].([]any)
	if len(agents) != 4 || agents[0] != "pi" || agents[2] != "claudeCode" {
		t.Fatalf("agents %v", agents)
	}
	// An unknown key keeps its shape and its number's precision.
	future := doc.Values["futureFeature"].(map[string]any)
	if future["enabled"] != true {
		t.Fatalf("unknown key %v", future)
	}
	if future["sequence"] != json.Number("123456789012345678") {
		t.Fatalf("unknown number drifted: %v", future["sequence"])
	}
}

func TestLoadLegacyFileAsksForMigration(t *testing.T) {
	doc, err := copyFixture(t, "legacy-settings.json").Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agentOptInMigrated", "sidePanelWidthMigrated", "terminalLineHeightMigrated"}
	if fmt.Sprint(doc.MissingMigrations) != fmt.Sprint(want) {
		t.Fatalf("missing %v", doc.MissingMigrations)
	}
	if !doc.NeedsClientMigration() {
		t.Fatal("legacy file did not ask for a migration")
	}
	terminal := doc.Values["terminal"].(map[string]any)
	// The single-palette key still means something to the client, so a default
	// themes object here would shadow it.
	if _, ok := terminal["themes"]; ok {
		t.Fatalf("themes filled over the legacy key: %v", terminal)
	}
	if terminal["theme"] != "solarized-dark" {
		t.Fatalf("legacy theme lost: %v", terminal["theme"])
	}
	if jsonText(t, terminal["lineHeight"]) != "1.2" {
		t.Fatalf("lineHeight %v", terminal["lineHeight"])
	}
	if doc.Values["clientExtension"] != "keep-me" {
		t.Fatalf("unknown key lost: %v", doc.Values["clientExtension"])
	}
}

func TestMissingFileIsDefaults(t *testing.T) {
	doc, err := openStore(t).Load()
	if err != nil {
		t.Fatal(err)
	}
	if doc.Values["appearance"] != "light" || doc.Values["logLevel"] != "info" {
		t.Fatalf("values %v", doc.Values)
	}
	terminal := doc.Values["terminal"].(map[string]any)
	if terminal["scrollbackLines"] != 10000 {
		t.Fatalf("scrollbackLines %v", terminal["scrollbackLines"])
	}
	if len(doc.MissingMigrations) != 3 {
		t.Fatalf("missing %v", doc.MissingMigrations)
	}
}

func TestUnknownKeysSurviveAPatch(t *testing.T) {
	s := copyFixture(t, "swift-settings.json")
	if _, err := s.Patch(map[string]any{"appearance": "dark"}); err != nil {
		t.Fatal(err)
	}
	written, err := DecodeObject(readFile(t, s.Path()))
	if err != nil {
		t.Fatal(err)
	}
	future, ok := written["futureFeature"].(map[string]any)
	if !ok || future["enabled"] != true {
		t.Fatalf("unknown key lost on disk: %v", written)
	}
	if written["appearance"] != "dark" {
		t.Fatalf("patch not written: %v", written["appearance"])
	}
}

func TestPatchNeverAddsMarkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := Open(path)
	if err := os.WriteFile(path, []byte(`{"appearance":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := s.Patch(map[string]any{"language": "en"})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.MissingMigrations) != 3 {
		t.Fatalf("missing %v", doc.MissingMigrations)
	}
	written, err := DecodeObject(readFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range migrationMarkers {
		if _, ok := written[marker]; ok {
			t.Fatalf("patch invented %s", marker)
		}
	}
}

func TestPatchMergesLikeRFC7386(t *testing.T) {
	s := copyFixture(t, "swift-settings.json")
	doc, err := s.Patch(map[string]any{
		"terminal":      map[string]any{"fontSize": 15},
		"futureFeature": map[string]any{"rollout": nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	terminal := doc.Values["terminal"].(map[string]any)
	if terminal["fontSize"] != 15 {
		t.Fatalf("fontSize %v", terminal["fontSize"])
	}
	if terminal["cursorStyle"] != "blinkBlock" {
		t.Fatalf("merge dropped a sibling: %v", terminal)
	}
	future := doc.Values["futureFeature"].(map[string]any)
	if _, ok := future["rollout"]; ok {
		t.Fatalf("null did not remove: %v", future)
	}
	if future["enabled"] != true {
		t.Fatalf("merge dropped a sibling: %v", future)
	}
}

func TestPatchRejectsKnownTypeChange(t *testing.T) {
	s := copyFixture(t, "swift-settings.json")
	for name, patch := range map[string]map[string]any{
		"object": {"terminal": "not an object"},
		"nested": {"terminal": map[string]any{"fontSize": "big"}},
		"bool":   {"autoScan": "yes"},
		"pairs":  {"agents": []any{"pi"}},
	} {
		if _, err := s.Patch(patch); err == nil {
			t.Fatalf("%s: wrong type accepted", name)
		} else if !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

func TestMarkersAreNotPatchable(t *testing.T) {
	s := copyFixture(t, "swift-settings.json")
	if _, err := s.Patch(map[string]any{"agentOptInMigrated": true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err %v", err)
	}
}

func TestMarkMigratedTouchesOneKeyOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := Open(path)
	if err := os.WriteFile(path, []byte(`{"appearance":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.MarkMigrated("sidePanelWidthMigrated"); err != nil {
			t.Fatal(err)
		}
	}
	written, err := DecodeObject(readFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if written["sidePanelWidthMigrated"] != true || written["appearance"] != "dark" {
		t.Fatalf("written %v", written)
	}
	for _, marker := range []string{"agentOptInMigrated", "terminalLineHeightMigrated"} {
		if _, ok := written[marker]; ok {
			t.Fatalf("MarkMigrated wrote %s", marker)
		}
	}
	if _, err := s.MarkMigrated("nope"); !errors.Is(err, ErrUnknownMigration) {
		t.Fatalf("err %v", err)
	}
}

func TestUnreadableFilesAreLeftAlone(t *testing.T) {
	for name, body := range map[string]string{
		"empty":     "",
		"truncated": "{ not json",
		"array":     `[1,2,3]`,
		"trailing":  `{"appearance":"dark"} {}`,
		"badType":   `{"terminal":{"fontSize":"big"}}`,
	} {
		path := filepath.Join(t.TempDir(), "settings.json")
		s := Open(path)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Patch(map[string]any{"language": "en"}); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: err %v", name, err)
		}
		if _, err := s.MarkMigrated("agentOptInMigrated"); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: mark err %v", name, err)
		}
		if string(readFile(t, path)) != body {
			t.Fatalf("%s: corrupt file was rewritten", name)
		}
	}
}

func TestConcurrentPatchesDoNotLoseUpdates(t *testing.T) {
	s := openStore(t)
	var wg sync.WaitGroup
	// Distinct keys, not one growing array: replacing an array is a legitimate
	// merge result, and this test is about the store's mutex.
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprintf("clientFlag%d", i)
			if _, err := s.Patch(map[string]any{key: i}); err != nil {
				t.Errorf("patch %d: %v", i, err)
			}
		}(i)
	}
	for _, marker := range migrationMarkers {
		wg.Add(1)
		go func(marker string) {
			defer wg.Done()
			if _, err := s.MarkMigrated(marker); err != nil {
				t.Errorf("mark %s: %v", marker, err)
			}
		}(marker)
	}
	wg.Wait()
	doc, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if doc.NeedsClientMigration() {
		t.Fatalf("missing %v", doc.MissingMigrations)
	}
	for i := 0; i < 20; i++ {
		key := fmt.Sprintf("clientFlag%d", i)
		if _, ok := doc.Values[key]; !ok {
			t.Fatalf("lost %s", key)
		}
	}
}

func TestWriteHasSwiftShape(t *testing.T) {
	s := openStore(t)
	if _, err := s.Patch(map[string]any{"language": "zh-Hans", "aKeySwiftDrops": "<&>"}); err != nil {
		t.Fatal(err)
	}
	data := string(readFile(t, s.Path()))
	if !strings.HasPrefix(data, "{\n  \"aKeySwiftDrops\"") {
		t.Fatalf("keys not sorted or not pretty printed:\n%s", data)
	}
	if strings.HasSuffix(data, "\n") {
		t.Fatal("trailing newline differs from Foundation")
	}
	if strings.Contains(data, "\\u003c") {
		t.Fatal("HTML escaped, unlike Foundation's encoder")
	}
	info, err := os.Stat(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	// A settings file holds preferences, not secrets: the AI key has its own file.
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(s.Path()), ".settings-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temp files left: %v", leftovers)
	}
}

func TestDefaultPathIsTheSharedFile(t *testing.T) {
	want := paths.SettingsFile()
	if DefaultPath() != want {
		t.Fatalf("path %s, want %s", DefaultPath(), want)
	}
}
func TestPluginInstallsAndCustomAgentsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := `{
  "customAgents" : [
    {
      "executableName" : "mine",
      "id" : "mine",
      "name" : "Mine",
      "sqlite" : {
        "database" : "~/db.sqlite",
        "idColumn" : "id",
        "table" : "sessions"
      }
    }
  ],
  "pluginInstalls" : {
    "mine" : {
      "installedAt" : "2026-10-21T10:00:00Z",
      "origin" : "https://example.com/mine.codebayagent",
      "version" : "1.2.0"
    }
  }
}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(path)
	doc, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	install := doc.Values["pluginInstalls"].(map[string]any)["mine"].(map[string]any)
	if install["installedAt"] != "2026-10-21T10:00:00Z" || install["version"] != "1.2.0" {
		t.Fatalf("install %v", install)
	}
	agent := doc.Values["customAgents"].([]any)[0].(map[string]any)
	sqlite := agent["sqlite"].(map[string]any)
	if sqlite["table"] != "sessions" {
		t.Fatalf("sqlite %v", sqlite)
	}
	if _, err := s.Patch(map[string]any{"logLevel": "debug"}); err != nil {
		t.Fatal(err)
	}
	again, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Values["pluginInstalls"], doc.Values["pluginInstalls"]) {
		t.Fatalf("pluginInstalls changed: %v", again.Values["pluginInstalls"])
	}
}

func TestLegacyKeysPassThrough(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	legacy := `{"acpMode":true,"dshEmbeddedView":true,"pluginInstalls":{"mine":{"installedAt":"yesterday"}}}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path).Load(); err != nil {
		t.Fatalf("legacy keys should pass through cleanly: %v", err)
	}
	if _, err := Open(path).Patch(map[string]any{"logLevel": "debug"}); err != nil {
		t.Fatalf("patch with legacy keys failed: %v", err)
	}
}

// TestRemoteDefaults guards the remote settings: an object written before a
// key existed must fill that key's default on load.
func TestRemoteDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"remote":{"connectTimeoutSeconds":30}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := Open(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	remote, ok := doc.Values["remote"].(map[string]any)
	if !ok {
		t.Fatalf("remote not an object: %v", doc.Values["remote"])
	}
	if remote["hostKeyPolicy"] != "accept-new" {
		t.Fatalf("hostKeyPolicy default %v", remote["hostKeyPolicy"])
	}
}

func TestUpdatesDefaultsAndPatch(t *testing.T) {
	store := openStore(t)
	doc, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	updates, ok := doc.Values["updates"].(map[string]any)
	if !ok {
		t.Fatalf("updates not an object: %v", doc.Values["updates"])
	}
	if updates["source"] != "auto" || updates["customProxy"] != "" {
		t.Fatalf("unexpected updates defaults: %v", updates)
	}
	if _, err := store.Patch(map[string]any{
		"updates": map[string]any{
			"source":      "custom",
			"customProxy": "https://ghfast.top/",
		},
	}); err != nil {
		t.Fatal(err)
	}
	again, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	updates = again.Values["updates"].(map[string]any)
	if updates["source"] != "custom" || updates["customProxy"] != "https://ghfast.top/" {
		t.Fatalf("updates patch not persisted: %v", updates)
	}
}

// Retired appearance variants are not part of fresh settings. The settings
// store still round-trips old client extension keys on unrelated patches; the
// current UI never consumes them and older clients can read their own data.
func TestRetiredAppearanceVariantsNotDefaulted(t *testing.T) {
	doc, err := openStore(t).Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"channelIcon", "trayIcon", "channelFooterStyle"} {
		if _, ok := doc.Values[key]; ok {
			t.Fatalf("retired variant %q on fresh settings", key)
		}
	}
	ui := doc.Values["ui"].(map[string]any)
	if _, ok := ui["channelFooterStyle"]; ok {
		t.Fatal("retired nested variant on fresh settings")
	}
	for _, key := range []string{"compactConversations", "chatFontSize", "openReading"} {
		if _, ok := ui[key]; !ok {
			t.Fatalf("active chat preference %q missing", key)
		}
	}
	store := openStore(t)
	_, err = store.Patch(map[string]any{
		"channelIcon": "A5", "trayIcon": "wave", "channelFooterStyle": "minimal",
		"ui": map[string]any{"channelFooterStyle": "minimal", "chatFontSize": 16},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err = store.Patch(map[string]any{"appearance": "dark"})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Values["channelIcon"] != "A5" || doc.Values["trayIcon"] != "wave" ||
		doc.Values["channelFooterStyle"] != "minimal" ||
		doc.Values["ui"].(map[string]any)["channelFooterStyle"] != "minimal" ||
		jsonText(t, doc.Values["ui"].(map[string]any)["chatFontSize"]) != "16" ||
		doc.Values["appearance"] != "dark" {
		t.Fatal("unrelated patch should preserve old extension data and active preferences")
	}
}
