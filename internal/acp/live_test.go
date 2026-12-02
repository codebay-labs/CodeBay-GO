package acp

import (
	"context"
	"os"
	"testing"
	"time"
)

// liveAgents are the official ACP entry points CodeBay can drive. The test is
// skipped unless CODEBAY_ACP_LIVE names one of them (or "1" for dsh), because
// it needs a signed-in agent and spends a model call.
var liveAgents = map[string][]string{
	"dsh":      {"dsh", "--profile", "acp"},
	"opencode": {"opencode", "acp"},
	"omp":      {"omp", "acp"},
}

func TestLiveACP(t *testing.T) {
	name := os.Getenv("CODEBAY_ACP_LIVE")
	if name == "" {
		t.Skip("set CODEBAY_ACP_LIVE=<dsh|opencode|omp> to run against an installed agent")
	}
	if name == "1" {
		name = "dsh"
	}
	argv, ok := liveAgents[name]
	if !ok {
		t.Fatalf("unknown agent %q", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	var text string
	client, err := Start(ctx, Config{
		Argv: argv,
		Dir:  os.TempDir(),
		OnUpdate: func(u Update) {
			if u.SessionUpdate == "agent_message_chunk" {
				text += contentText(u.Content)
			}
		},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	init, err := client.Initialize(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("agent: %v capabilities: %+v", init.AgentInfo, init.AgentCapabilities)
	sessInfo, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	session := sessInfo.SessionID
	result, err := client.Prompt(ctx, session, []ContentBlock{{Type: "text", Text: "Reply with the single word: pong"}})
	if err != nil {
		t.Fatalf("%v (stderr: %s)", err, client.Stderr())
	}
	t.Logf("stop: %s reply: %q", result.StopReason, text)
	if text == "" {
		t.Fatal("the agent answered no text")
	}
}

// TestLiveResume reopens a session through the capability the agent advertises
// (session/load or session/resume) and asks a follow-up that leans on the
// earlier turn.
func TestLiveResume(t *testing.T) {
	if os.Getenv("CODEBAY_ACP_LIVE") == "" {
		t.Skip("set CODEBAY_ACP_LIVE=<dsh|opencode|omp> to run against an installed agent")
	}
	argv := liveAgents["dsh"]
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	start := func(onUpdate func(Update)) (*Client, InitializeResult) {
		client, err := Start(ctx, Config{
			Argv: argv, Dir: os.TempDir(),
			OnUpdate:     onUpdate,
			OnPermission: func(PermissionRequest) (string, bool) { return "", false },
		})
		if err != nil {
			t.Fatal(err)
		}
		init, err := client.Initialize(ctx, "test")
		if err != nil {
			t.Fatal(err)
		}
		return client, init
	}

	var first string
	client, init := start(func(u Update) {
		if u.SessionUpdate == "agent_message_chunk" {
			first += contentText(u.Content)
		}
	})
	sessInfo, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	session := sessInfo.SessionID
	if _, err := client.Prompt(ctx, session, []ContentBlock{{Type: "text", Text: "Remember the word: pineapple. Reply ok."}}); err != nil {
		t.Fatal(err)
	}
	client.Close()
	t.Logf("first session %s reply %q", session, first)

	if !init.AgentCapabilities.CanLoadSession() {
		t.Skip("the agent does not advertise reopening a session")
	}
	var second string
	reopened, _ := start(func(u Update) {
		if u.SessionUpdate == "agent_message_chunk" {
			second += contentText(u.Content)
		}
	})
	defer reopened.Close()
	if _, err := reopened.LoadSession(ctx, session, os.TempDir(), nil, init.AgentCapabilities); err != nil {
		t.Fatalf("%v (stderr: %s)", err, reopened.Stderr())
	}
	if _, err := reopened.Prompt(ctx, session, []ContentBlock{{Type: "text", Text: "What word did I ask you to remember? Reply with just the word."}}); err != nil {
		t.Fatalf("%v (stderr: %s)", err, reopened.Stderr())
	}
	t.Logf("resumed reply %q", second)
	if second == "" {
		t.Fatal("the resumed session answered no text")
	}
}
