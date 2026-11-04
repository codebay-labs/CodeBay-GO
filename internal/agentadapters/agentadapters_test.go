package agentadapters

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

const testProjectID = "2EDEACF3-CE14-4EA3-8D0A-FE06E7B4ED9E"

type fixture struct {
	t    *testing.T
	root string
	home string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	return &fixture{t: t, root: root, home: home}
}

func (f *fixture) path(elements ...string) string {
	f.t.Helper()
	return filepath.Join(append([]string{f.root}, elements...)...)
}

func (f *fixture) writeFile(path, content string) string {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func (f *fixture) mkdir(path string) string {
	f.t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		f.t.Fatalf("mkdir %s: %v", path, err)
	}
	return path
}

func (f *fixture) touch(path string, when time.Time) {
	f.t.Helper()
	if err := os.Chtimes(path, when, when); err != nil {
		f.t.Fatalf("chtimes %s: %v", path, err)
	}
}

func fileInfo(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info
}

func (f *fixture) settings() Settings {
	return Settings{Home: f.home, Env: map[string]string{"HOME": f.home}}
}

func mustScan(t *testing.T, adapter Adapter, project Project, settings Settings) []agentsession.AgentSession {
	t.Helper()
	sessions, err := adapter.Scan(context.Background(), project, settings)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	return sessions
}

func singleSession(t *testing.T, sessions []agentsession.AgentSession) agentsession.AgentSession {
	t.Helper()
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(sessions))
	}
	return sessions[0]
}
