package agentsapi

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

// TestResolveACPUsesServerAgentCommand proves the daemon resolves the ACP
// command line on the server side.
func TestResolveACPUsesServerAgentCommand(t *testing.T) {
	dir := t.TempDir()
	agent, err := launch.Builtin(launch.DeepSeek)
	if err != nil {
		t.Fatal(err)
	}
	req := launch.Request{
		Agent:     agent,
		Project:   launch.Project{Name: "probe", Path: dir},
		Directory: dir,
		Settings:  launch.Settings{ExecutablePath: "/bin/sh"},
	}
	raw, err := json.Marshal(ResolveParams{Request: req, ACP: true})
	if err != nil {
		t.Fatal(err)
	}

	out, err := (&Service{}).Resolve(context.Background(), raw)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	argv, ok := out.(map[string]any)["argv"].([]string)
	if !ok || len(argv) < 2 || argv[0] != "/bin/sh" {
		t.Fatalf("argv = %#v, want /bin/sh ...", out)
	}
}

