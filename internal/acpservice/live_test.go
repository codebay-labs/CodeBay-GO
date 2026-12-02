package acpservice

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestLiveMetaAndChanges runs a real signed-in agent in a throwaway git repo,
// asks it to edit a file, and checks that the session's settings, commands and
// the turn's git statistics actually flow. Skipped unless CODEBAY_ACP_LIVE=omp
// (or dsh), because it needs a signed-in agent and spends a model call.
func TestLiveMetaAndChanges(t *testing.T) {
	agent := os.Getenv("CODEBAY_ACP_LIVE")
	if agent == "" {
		t.Skip("set CODEBAY_ACP_LIVE=omp|dsh to run against an installed agent")
	}
	argv := map[string][]string{
		"omp": {"omp", "acp"},
		"dsh": {"dsh", "--profile", "acp"},
	}[agent]
	if argv == nil {
		t.Fatalf("unknown agent %q", agent)
	}
	if _, err := exec.LookPath(argv[0]); err != nil {
		t.Skipf("%s not on PATH", argv[0])
	}

	dir := t.TempDir()
	run := func(name string, args ...string) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	run("git", "init", "-q")
	run("git", "config", "user.email", "test@example.com")
	run("git", "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", ".")
	run("git", "commit", "-qm", "init")

	type ev struct {
		kind    string
		payload json.RawMessage
	}
	events := make(chan ev, 1024)
	service := New(func(kind string, payload any) {
		body, _ := json.Marshal(payload)
		select {
		case events <- ev{kind: kind, payload: body}:
		default:
		}
	})
	defer service.CloseAll()

	start, _ := json.Marshal(map[string]any{
		"id": "live1", "agent": agent, "cwd": dir, "argv": argv,
		"prompt": "Append the line 'world' to hello.txt using your edit tool, then stop. Do not run anything else.",
	})
	if _, err := service.Start(context.Background(), start); err != nil {
		t.Fatal(err)
	}

	var meta MetaEvent
	var changes ChangesEvent
	gotMeta, gotChanges := false, false
	deadline := time.After(120 * time.Second)
	for !(gotMeta && gotChanges) {
		select {
		case e := <-events:
			switch e.kind {
			case protocol.EventAgentMeta:
				_ = json.Unmarshal(e.payload, &meta)
				gotMeta = true
				t.Logf("meta: config=%d commands=%d usage=%+v image=%v",
					len(meta.Config), len(meta.Commands), meta.Usage, meta.ImagePrompt)
			case protocol.EventAgentChanges:
				_ = json.Unmarshal(e.payload, &changes)
				gotChanges = true
				t.Logf("changes: %+v added=%d removed=%d", changes.Files, changes.Added, changes.Removed)
			case protocol.EventAgentStatus:
				var s StatusEvent
				_ = json.Unmarshal(e.payload, &s)
				if s.Status == StatusFailed {
					t.Fatalf("agent failed: %s", s.Error)
				}
			case protocol.EventAgentRequest:
				// Auto-allow so the edit can proceed without a human.
				var r RequestEvent
				_ = json.Unmarshal(e.payload, &r)
				option := ""
				for _, o := range r.Request.Options {
					if o.Kind == "allow_once" || o.Kind == "allow_always" {
						option = o.OptionID
						break
					}
				}
				body, _ := json.Marshal(map[string]any{"id": "live1", "request_id": r.RequestID, "option_id": option})
				_, _ = service.Approve(context.Background(), body)
			}
		case <-deadline:
			t.Fatalf("timed out: meta=%v changes=%v", gotMeta, gotChanges)
		}
	}
	if len(changes.Files) == 0 {
		t.Fatal("the turn reported no changed files")
	}
	var found bool
	for _, f := range changes.Files {
		if f.Path == "hello.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("hello.txt not among changes: %+v", changes.Files)
	}

	// Switch a session setting and confirm the service reflects it.
	var target acp.ConfigOption
	for _, o := range meta.Config {
		if o.Category == "thought_level" && len(o.Options) >= 2 {
			target = o
			break
		}
	}
	if target.ID != "" {
		next := target.Options[0].Value
		if next == target.CurrentValue {
			next = target.Options[1].Value
		}
		body, _ := json.Marshal(map[string]any{"id": "live1", "config_id": target.ID, "value": next})
		if _, err := service.SetConfig(context.Background(), body); err != nil {
			t.Fatalf("setConfig: %v", err)
		}
		listed, err := service.List(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(listed)
		var parsed struct {
			Sessions []struct {
				Config []acp.ConfigOption `json:"config"`
			} `json:"sessions"`
		}
		_ = json.Unmarshal(raw, &parsed)
		changed := false
		for _, s := range parsed.Sessions {
			for _, o := range s.Config {
				if o.ID == target.ID && o.CurrentValue == next {
					changed = true
				}
			}
		}
		if !changed {
			t.Fatalf("setConfig did not take: wanted %s=%s", target.ID, next)
		}
		t.Logf("setConfig ok: %s -> %s", target.ID, next)
	}
	_ = acp.Entry{}
}

// TestLiveAutoApprove checks that client-side auto-approval answers an agent's
// permission request itself: no request reaches the client, yet the edit lands.
func TestLiveAutoApprove(t *testing.T) {
	if os.Getenv("CODEBAY_ACP_LIVE") != "omp" {
		t.Skip("set CODEBAY_ACP_LIVE=omp")
	}
	if _, err := exec.LookPath("omp"); err != nil {
		t.Skip("omp not on PATH")
	}
	dir := t.TempDir()
	run := func(name string, args ...string) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	run("git", "init", "-q")
	run("git", "config", "user.email", "t@e.com")
	run("git", "config", "user.name", "T")
	_ = os.WriteFile(filepath.Join(dir, "f.txt"), []byte("a\n"), 0o644)
	run("git", "add", ".")
	run("git", "commit", "-qm", "init")

	type ev struct {
		kind    string
		payload json.RawMessage
	}
	events := make(chan ev, 1024)
	service := New(func(kind string, payload any) {
		body, _ := json.Marshal(payload)
		select {
		case events <- ev{kind: kind, payload: body}:
		default:
		}
	})
	defer service.CloseAll()

	start, _ := json.Marshal(map[string]any{
		"id": "auto1", "agent": "omp", "cwd": dir, "argv": []string{"omp", "acp"},
	})
	if _, err := service.Start(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	// Wait until ready, then turn auto-approval on.
	ready := false
	for !ready {
		select {
		case e := <-events:
			if e.kind == protocol.EventAgentStatus {
				var s StatusEvent
				_ = json.Unmarshal(e.payload, &s)
				ready = s.Status == StatusReady
			}
		case <-time.After(60 * time.Second):
			t.Fatal("never ready")
		}
	}
	body, _ := json.Marshal(map[string]any{"id": "auto1", "enabled": true})
	if _, err := service.SetAutoApprove(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	prompt, _ := json.Marshal(map[string]any{
		"id": "auto1", "text": "Append the line 'b' to f.txt with your edit tool, then stop.",
	})
	if _, err := service.Prompt(context.Background(), prompt); err != nil {
		t.Fatal(err)
	}
	sawRequest, sawChanges := false, false
	deadline := time.After(120 * time.Second)
	for !sawChanges {
		select {
		case e := <-events:
			switch e.kind {
			case protocol.EventAgentRequest:
				sawRequest = true
			case protocol.EventAgentChanges:
				var ch ChangesEvent
				_ = json.Unmarshal(e.payload, &ch)
				if len(ch.Files) > 0 {
					sawChanges = true
				}
			case protocol.EventAgentStatus:
				var s StatusEvent
				_ = json.Unmarshal(e.payload, &s)
				if s.Status == StatusFailed {
					t.Fatalf("failed: %s", s.Error)
				}
			}
		case <-deadline:
			t.Fatalf("timed out: request=%v changes=%v", sawRequest, sawChanges)
		}
	}
	if sawRequest {
		t.Fatal("auto-approve still surfaced a permission request")
	}
	t.Log("auto-approve answered the permission itself; edit landed")
}
