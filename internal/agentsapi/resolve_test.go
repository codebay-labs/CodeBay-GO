package agentsapi

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

// TestResolveTerminalUsesServerDirectory proves the daemon resolves the
// executable and validates the working directory on the server, not the client.
func TestResolveTerminalUsesServerDirectory(t *testing.T) {
	dir := t.TempDir()
	req := launch.Request{
		Agent: launch.CustomAgent("custom:probe", "Probe", launch.Template{
			Executable:      "sh",
			NewArguments:    []string{"-c", "echo {prompt}"},
			ResumeArguments: []string{"-c", "true"},
		}),
		Project:   launch.Project{Name: "probe", Path: dir},
		Directory: dir,
	}
	raw, err := json.Marshal(ResolveParams{Request: req, Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}

	out, err := (&Service{}).Resolve(context.Background(), raw)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	spec, ok := out.(map[string]any)["spec"].(launch.Spec)
	if !ok {
		t.Fatalf("resolve returned %T, want spec", out)
	}
	if spec.Cwd != dir {
		t.Errorf("cwd = %q, want %q", spec.Cwd, dir)
	}
	if len(spec.Argv) == 0 || spec.Argv[0] == "sh" {
		t.Errorf("argv = %q, want a resolved executable path", spec.Argv)
	}
	if spec.Prompt != "hello" {
		t.Errorf("prompt = %q, want hello", spec.Prompt)
	}
}

func TestResolveACPStripsRemoteSSH(t *testing.T) {
	agent, err := launch.Builtin(launch.Claude)
	if err != nil {
		t.Fatal(err)
	}
	req := launch.Request{
		Agent:    agent,
		Settings: launch.Settings{RemoteHost: "cc", RemoteCwd: "/srv/app"},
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
	if !ok || len(argv) == 0 {
		t.Fatalf("resolve returned %T, want argv", out)
	}
	if argv[0] == "ssh" {
		t.Errorf("argv = %q, want no ssh wrapper", argv)
	}
}
