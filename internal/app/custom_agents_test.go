package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/settings"
)

func newSettingsApp(t *testing.T) *App {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	return &App{
		settingsStore:  settings.Open(path),
		settingsValues: map[string]any{},
	}
}

func TestInstallCustomAgentValidatesAndSaves(t *testing.T) {
	a := newSettingsApp(t)

	a.customDraft = `{"id":"aider","name":"Aider","executableName":"aider"}`
	a.installCustomAgent()
	if a.customErr != "" {
		t.Fatalf("install failed: %s", a.customErr)
	}
	definitions := a.customAgents()
	if len(definitions) != 1 || definitions[0].ID != "aider" {
		t.Fatalf("definitions = %+v", definitions)
	}
	doc, err := a.settingsStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := doc.Values["customAgents"].([]any); len(raw) != 1 {
		t.Fatalf("settings did not keep the definition: %v", doc.Values["customAgents"])
	}

	a.customDraft = `{"id":"x","name":"X"}`
	a.installCustomAgent()
	if a.customErr == "" {
		t.Fatal("a definition with neither executable nor sessions directory must be refused")
	}

	a.customDraft = `{not json}`
	a.installCustomAgent()
	if a.customErr == "" {
		t.Fatal("broken JSON must be refused")
	}
}

func TestRemoveCustomAgentKeepsOthers(t *testing.T) {
	a := newSettingsApp(t)
	for _, definition := range []customAgent{
		{ID: "aider", Name: "Aider", ExecutableName: "aider"},
		{ID: "goose", Name: "Goose", ExecutableName: "goose"},
	} {
		if err := a.saveCustomAgent(definition); err != nil {
			t.Fatal(err)
		}
	}
	a.removeCustomAgent("aider")
	if len(a.customAgents()) != 1 || a.customAgents()[0].ID != "goose" {
		t.Fatalf("definitions = %+v", a.customAgents())
	}
	if _, err := os.Stat(a.settingsStore.Path()); err != nil {
		t.Fatal(err)
	}
}
