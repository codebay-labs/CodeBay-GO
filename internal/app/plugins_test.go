package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAgentPluginAcceptsBothShapes(t *testing.T) {
	bare := `{"id":"demo","name":"Demo","executableName":"demo","resumeArguments":["--resume","{id}"]}`
	definition, err := parseAgentPlugin([]byte(bare))
	if err != nil || definition.ID != "demo" || definition.ExecutableName != "demo" {
		t.Fatalf("bare definition = %+v, %v", definition, err)
	}
	envelope := `{"schemaVersion":1,"author":"me","definition":{"name":"Envelope Demo","executableName":"demo"}}`
	definition, err = parseAgentPlugin([]byte(envelope))
	if err != nil || definition.ID != "envelope-demo" || definition.Scope != "perProject" {
		t.Fatalf("envelope definition = %+v, %v", definition, err)
	}
	if _, err := parseAgentPlugin([]byte(`{not json}`)); err == nil {
		t.Fatal("broken JSON must be refused")
	}
	if _, err := parseAgentPlugin([]byte(`{"name":"No Executable"}`)); err == nil {
		t.Fatal("a plugin without an executable must be refused")
	}
	if _, err := parseAgentPlugin([]byte(`{"schemaVersion":2,"name":"New","executableName":"new"}`)); err == nil {
		t.Fatal("a newer schema must be refused")
	}
}

func TestValidatePluginAlwaysReportsSevenChecks(t *testing.T) {
	report := ValidatePlugin(context.Background(), `{not json}`, "")
	if len(report.Checks) != 7 {
		t.Fatalf("checks = %d, want 7", len(report.Checks))
	}
	if report.Checks[0].OK || report.Installable {
		t.Fatalf("broken JSON passed: %+v", report)
	}
	for _, check := range report.Checks[1:] {
		if check.Detail == "" {
			t.Fatalf("check %q has no detail", check.Name)
		}
	}
}

func TestFetchPluginURLRefusesPlainHTTP(t *testing.T) {
	if _, _, err := fetchPluginURL(context.Background(), "http://example.com/a.codebayagent"); err == nil ||
		!strings.Contains(err.Error(), "https") {
		t.Fatalf("http fetch error = %v", err)
	}
	if _, _, err := fetchPluginURL(context.Background(), "ftp://example.com/a.codebayagent"); err == nil {
		t.Fatal("a non-http scheme must be refused")
	}
}

func TestAddDraftAttachmentsDedupesAndMakesAbsolute(t *testing.T) {
	a := &App{}
	dir := t.TempDir()
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.addDraftAttachments([]string{file, file, " "})
	if len(a.draftAttachments) != 1 || a.draftAttachments[0] != file {
		t.Fatalf("attachments = %q", a.draftAttachments)
	}
	if !filepath.IsAbs(a.draftAttachments[0]) {
		t.Fatalf("attachment is not absolute: %q", a.draftAttachments[0])
	}
}

func TestResolvePluginDirectorySubstitutesPlaceholders(t *testing.T) {
	resolved := resolvePluginDirectory("~/{project-name}/sessions", "/tmp/My App")
	if !strings.HasSuffix(resolved, filepath.Join("My App", "sessions")) {
		t.Fatalf("resolved = %q", resolved)
	}
	if got := resolvePluginDirectory("{project-slug}", "/tmp/My App"); got == "" ||
		strings.Contains(got, "{project-slug}") {
		t.Fatalf("slug not substituted: %q", got)
	}
}
