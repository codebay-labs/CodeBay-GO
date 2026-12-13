package acpservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/klauspost/compress/zstd"
)

// writeDshTranscript lays down the on-disk log a resume-only agent replays from.
func writeDshTranscript(t *testing.T, home, id string, events ...string) {
	t.Helper()
	dir := filepath.Join(home, ".dsh", "sessions", "proj", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "session.v4.jsonl.zstd"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw, err := zstd.NewWriter(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if _, err := zw.Write([]byte(e + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// startResumingFake reopens a session on the fake resume-only agent, whose own
// default model is the Magpie route, and returns the config sets it received
// along with the model the session ended up on.
func startResumingFake(t *testing.T, id, resume, model string) (string, string) {
	t.Helper()
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	logPath := filepath.Join(t.TempDir(), "acp.log")
	params := map[string]any{
		"id": id, "agent": "deepSeek", "cwd": os.TempDir(),
		"argv":   []string{os.Args[0]},
		"env":    append(os.Environ(), "CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_RESUME=1", "CODEBAY_FAKE_ACP_MODEL=1", "CODEBAY_FAKE_ACP_LOG="+logPath),
		"resume": resume,
	}
	if model != "" {
		params["model"] = model
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Start(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	meta := waitFor(t, events, protocol.EventAgentMeta, func(p any) bool {
		return p.(MetaEvent).ID == id
	}).(MetaEvent)
	current := ""
	if opt, ok := acp.FindConfig(meta.Config, "model"); ok {
		current = opt.CurrentValue
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", current
		}
		t.Fatal(err)
	}
	return string(data), current
}

// TestResumeKeepsTheConversationsModel pins the reported regression: reopening a
// conversation must stay on the model it ran on, not the profile's default.
func TestResumeKeepsTheConversationsModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeDshTranscript(t, home, "s-model",
		`{"type":"model/selection","data":{"provider":"magpie","model":"xiaoduo/qwen4-max"}}`,
		`{"type":"model/selection","data":{"provider":"xiaoduo","model":"qwen4-max","reasoningEffort":"high"}}`,
	)
	log, _ := startResumingFake(t, "tab-model", "s-model", "")
	if !strings.Contains(log, `session/set_config_option:model=["xiaoduo","qwen4-max"]`) {
		t.Fatalf("resume did not restore the conversation's model; sets = %q", log)
	}
	if !strings.Contains(log, "session/set_config_option:reasoning_effort=high") {
		t.Fatalf("resume did not restore the thinking effort; sets = %q", log)
	}
}

// A model the agent no longer offers must leave the session on its own default
// rather than fail the reopen.
func TestResumeFallsBackWhenTheModelIsGone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeDshTranscript(t, home, "s-gone",
		`{"type":"model/selection","data":{"provider":"xiaoduo","model":"retired-model"}}`,
	)
	if log, current := startResumingFake(t, "tab-gone", "s-gone", ""); strings.Contains(log, "set_config_option:model=") ||
		current != `"[\"magpie\",\"xiaoduo/qwen4-max\"]"` {
		t.Fatalf("a retired model was forced on the session; sets = %q current = %s", log, current)
	}
}

// An explicit pick outranks the transcript: a channel member runs on the model
// its own configuration names.
func TestExplicitModelBeatsTheTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeDshTranscript(t, home, "s-pick",
		`{"type":"model/selection","data":{"provider":"xiaoduo","model":"qwen4-max","reasoningEffort":"high"}}`,
	)
	log, current := startResumingFake(t, "tab-pick", "s-pick", `"[\"magpie\",\"xiaoduo/qwen4-max\"]"`)
	if current != `"[\"magpie\",\"xiaoduo/qwen4-max\"]"` {
		t.Fatalf("explicit model lost to the transcript; current = %s sets = %q", current, log)
	}
	if strings.Contains(log, "reasoning_effort=") {
		t.Fatalf("an explicit pick must not drag the transcript's effort along; sets = %q", log)
	}
}
