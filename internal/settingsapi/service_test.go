package settingsapi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

func newService(t *testing.T) (*Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	return New(settings.Open(path)), path
}

func resultOf(t *testing.T, got any) map[string]any {
	t.Helper()
	result, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("result %T", got)
	}
	return result
}

func TestGetReturnsTheWholeTree(t *testing.T) {
	s, _ := newService(t)
	got, err := s.Get(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	result := resultOf(t, got)
	if result["needsClientMigration"] != true {
		t.Fatalf("result %v", result)
	}
	if missing := result["missingMigrations"].([]string); len(missing) != 3 {
		t.Fatalf("missing %v", missing)
	}
	values := result["settings"].(map[string]any)
	for _, key := range []string{"appearance", "terminal", "floating", "notifications", "ai", "agents"} {
		if _, ok := values[key]; !ok {
			t.Fatalf("settings lacks %s", key)
		}
	}
	if _, ok := values["agentOptInMigrated"]; ok {
		t.Fatal("a marker was invented")
	}
}

func TestPatchAppliesAndReports(t *testing.T) {
	s, path := newService(t)
	body := json.RawMessage(`{"patch":{"language":"zh-Hans","terminal":{"fontSize":15},"clientFlag":{"on":true}}}`)
	got, err := s.Patch(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	values := resultOf(t, got)["settings"].(map[string]any)
	if values["language"] != "zh-Hans" {
		t.Fatalf("settings %v", values)
	}
	terminal := values["terminal"].(map[string]any)
	if terminal["fontSize"] != json.Number("15") || terminal["cursorStyle"] != "blinkBlock" {
		t.Fatalf("terminal %v", terminal)
	}
	if _, ok := values["clientFlag"]; !ok {
		t.Fatal("unknown key refused")
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), `"clientFlag"`) {
		t.Fatalf("unknown key not written:\n%s", onDisk)
	}
}

func TestPatchRejectsBadInput(t *testing.T) {
	s, path := newService(t)
	for name, body := range map[string]json.RawMessage{
		"no params":  nil,
		"null":       json.RawMessage(`null`),
		"no patch":   json.RawMessage(`{}`),
		"not an obj": json.RawMessage(`{"patch":[1]}`),
		"wrong type": json.RawMessage(`{"patch":{"autoScan":"yes"}}`),
		"marker":     json.RawMessage(`{"patch":{"sidePanelWidthMigrated":true}}`),
	} {
		got, err := s.Patch(context.Background(), body)
		if err == nil {
			t.Fatalf("%s: accepted → %v", name, got)
		}
		var coded *protocol.Error
		if !errors.As(err, &coded) || coded.Code != protocol.CodeInvalidParams {
			t.Fatalf("%s: err %v", name, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused patch wrote the file")
	}
}

func TestPatchReportsCorruptFile(t *testing.T) {
	s, path := newService(t)
	if err := os.WriteFile(path, []byte("{ broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.Patch(context.Background(), json.RawMessage(`{"patch":{"language":"en"}}`))
	var coded *protocol.Error
	if !errors.As(err, &coded) || coded.Code != protocol.CodeInternal {
		t.Fatalf("err %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != "{ broken" {
		t.Fatalf("corrupt file rewritten: %q", after)
	}
}

func TestMarkMigratedDecreasesMissing(t *testing.T) {
	s, _ := newService(t)
	body := json.RawMessage(`{"name":"terminalLineHeightMigrated"}`)
	got, err := s.MarkMigrated(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	result := resultOf(t, got)
	if len(result["missingMigrations"].([]string)) != 2 {
		t.Fatalf("missing %v", result["missingMigrations"])
	}
	values := result["settings"].(map[string]any)
	if values["terminalLineHeightMigrated"] != true {
		t.Fatalf("marker %v", values["terminalLineHeightMigrated"])
	}
	if _, ok := values["agentOptInMigrated"]; ok {
		t.Fatal("another marker was written")
	}
	for name, body := range map[string]json.RawMessage{
		"no name": json.RawMessage(`{}`),
		"empty":   json.RawMessage(`{"name":""}`),
		"unknown": json.RawMessage(`{"name":"nope"}`),
	} {
		if _, err := s.MarkMigrated(context.Background(), body); err == nil {
			t.Fatalf("%s: accepted", name)
		} else {
			var coded *protocol.Error
			if !errors.As(err, &coded) || coded.Code != protocol.CodeInvalidParams {
				t.Fatalf("%s: err %v", name, err)
			}
		}
	}
}

func TestRegisteredOnTheControlPlane(t *testing.T) {
	store := settings.Open(filepath.Join(t.TempDir(), "settings.json"))
	registry := rpc.NewRegistry()
	Register(registry, store)

	call := func(method, params string) map[string]any {
		t.Helper()
		payload := `{"id":1,"method":"` + method + `","params":` + params + `}`
		var envelope struct {
			Result map[string]any  `json:"result"`
			Error  *protocol.Error `json:"error"`
		}
		if err := json.Unmarshal(registry.Handle(context.Background(), []byte(payload)), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Error != nil {
			t.Fatalf("%s: %v", method, envelope.Error)
		}
		return envelope.Result
	}

	got := call(protocol.MethodSettingsPatch, `{"patch":{"appearance":"dark"}}`)
	if got["needsClientMigration"] != true {
		t.Fatalf("patch result %v", got)
	}
	got = call(protocol.MethodSettingsGet, `{}`)
	if got["settings"].(map[string]any)["appearance"] != "dark" {
		t.Fatalf("get result %v", got)
	}
	got = call(MethodMarkMigrated, `{"name":"agentOptInMigrated"}`)
	if len(got["missingMigrations"].([]any)) != 2 {
		t.Fatalf("mark result %v", got)
	}
}

func TestReplaceWritesTheWholeTreeIncludingMarkers(t *testing.T) {
	s, _ := newService(t)
	body := json.RawMessage(`{"settings":{"appearance":"dark","agentOptInMigrated":true,"futureKey":{"x":1}}}`)
	got, err := s.Replace(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	result := got.(map[string]any)
	values := result["settings"].(map[string]any)
	if values["appearance"] != "dark" || values["agentOptInMigrated"] != true {
		t.Fatalf("settings %v", values)
	}
	if values["futureKey"] == nil {
		t.Fatal("unknown key dropped")
	}
	missing, _ := result["missingMigrations"].([]string)
	if len(missing) != 2 {
		t.Fatalf("missing %v", missing)
	}
}

func TestReplaceRejectsWrongTypes(t *testing.T) {
	s, _ := newService(t)
	body := json.RawMessage(`{"settings":{"terminal":"nope"}}`)
	if _, err := s.Replace(context.Background(), body); err == nil {
		t.Fatal("wrong type accepted")
	}
}

func TestReplaceRefusesAnEmptyDocument(t *testing.T) {
	s, _ := newService(t)
	if _, err := s.Replace(context.Background(), json.RawMessage(`{"settings":{}}`)); err == nil {
		t.Fatal("empty document accepted")
	}
}
