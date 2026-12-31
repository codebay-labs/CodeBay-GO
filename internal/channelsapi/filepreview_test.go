package channelsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fakeFileBridge struct {
	remote  string
	reqs    []files.PreviewRequest
	preview files.Preview
	err     error
}

func (f *fakeFileBridge) SendTurn(context.Context, channels.TurnRequest) error { return nil }
func (f *fakeFileBridge) CancelMember(string, string)                          {}
func (f *fakeFileBridge) CloseMember(string, string)                           {}
func (f *fakeFileBridge) EnsureWorktree(context.Context, string, string, string, string) (string, string, string, error) {
	return "", "", "", nil
}
func (f *fakeFileBridge) RemoveWorktree(context.Context, string, string, string, bool) error {
	return nil
}
func (f *fakeFileBridge) PreviewFile(_ context.Context, remote string, req files.PreviewRequest) (files.Preview, error) {
	f.remote = remote
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return files.Preview{}, f.err
	}
	return f.preview, nil
}

func writePreviewFixture(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFilePreviewLocalScopedToMemberWorkDir(t *testing.T) {
	dir := t.TempDir()
	store, err := channels.Open(filepath.Join(dir, "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := filepath.Join(dir, "workspace")
	var body strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&body, "row %d\n", i)
	}
	writePreviewFixture(t, root, "backend/api/handler.go", body.String())
	writePreviewFixture(t, dir, "outside.txt", "secret\n")

	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", Enabled: true, WorkDir: root}); err != nil {
		t.Fatal(err)
	}
	topicID := ch.Topics[0].ID
	msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topicID, SenderType: channels.SenderUser, Text: "see `backend/api/handler.go:10`"})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: store}

	raw, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "topic_id": topicID, "message_id": msg.ID,
		"path": "backend/api/handler.go", "line": 10,
	})
	out, err := svc.filePreview(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	preview, ok := out.(files.Preview)
	if !ok {
		t.Fatalf("unexpected result type %T", out)
	}
	if preview.Kind != "text" || preview.Path != "backend/api/handler.go" || preview.Name != "handler.go" {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if preview.StartLine != 1 || preview.EndLine != 40 || !strings.Contains(preview.Text, "row 10") || preview.Remote != "" {
		t.Fatalf("unexpected text preview: %+v", preview)
	}

	escape, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "message_id": msg.ID, "path": "../outside.txt",
	})
	if _, err := svc.filePreview(context.Background(), escape); protocolCode(err) != protocol.CodeInvalidParams {
		t.Fatalf("escape: got %v, want invalid params", err)
	}

	absolute, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "message_id": msg.ID, "path": filepath.Join(dir, "outside.txt"),
	})
	if _, err := svc.filePreview(context.Background(), absolute); protocolCode(err) != protocol.CodeInvalidParams {
		t.Fatalf("absolute escape: got %v, want invalid params", err)
	}

	missing, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "message_id": msg.ID, "path": "backend/api/missing.go",
	})
	if _, err := svc.filePreview(context.Background(), missing); protocolCode(err) != protocol.CodeNotFound {
		t.Fatalf("missing: got %v, want not found", err)
	}

	// A message from another channel cannot be used to read this channel's roots.
	other, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	wrong, _ := json.Marshal(map[string]any{
		"channel_id": other.ID, "message_id": msg.ID, "path": "backend/api/handler.go",
	})
	if _, err := svc.filePreview(context.Background(), wrong); protocolCode(err) != protocol.CodeNotFound {
		t.Fatalf("cross-channel: got %v, want not found", err)
	}

	// Topic mismatch is rejected before any root lookup.
	topicMismatch, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "topic_id": "another-topic", "message_id": msg.ID, "path": "backend/api/handler.go",
	})
	if _, err := svc.filePreview(context.Background(), topicMismatch); protocolCode(err) != protocol.CodeInvalidParams {
		t.Fatalf("topic mismatch: got %v, want invalid params", err)
	}
}

func TestFilePreviewTopicWorktreeAndProjectRoots(t *testing.T) {
	dir := t.TempDir()
	store, err := channels.Open(filepath.Join(dir, "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	member, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", Enabled: true, WorkDir: filepath.Join(dir, "member")})
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(dir, "worktree")
	writePreviewFixture(t, worktree, "internal/app/foo.go", "package app\n")
	mainTopic := ch.Topics[0].ID
	if err := store.UpsertTopicWorktree(channels.TopicWorktree{
		TopicID: mainTopic, MemberID: member.ID, WorktreePath: worktree, Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	projectRoot := filepath.Join(dir, "project")
	writePreviewFixture(t, projectRoot, "docs/notes.md", "# notes\n")
	projectStorePath := filepath.Join(dir, "projects.json")
	if err := projects.Open(projectStorePath).Add(projects.Project{ID: "p1", Name: "proj", Path: projectRoot}); err != nil {
		t.Fatal(err)
	}
	msg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: mainTopic, SenderType: channels.SenderUser, Text: "see internal/app/foo.go#L1",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: store, projects: projects.Open(projectStorePath)}

	raw, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "topic_id": mainTopic, "message_id": msg.ID,
		"path": "internal/app/foo.go", "line": 1,
	})
	out, err := svc.filePreview(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if preview := out.(files.Preview); preview.Text != "package app" || preview.Path != "internal/app/foo.go" {
		t.Fatalf("worktree preview failed: %+v", preview)
	}

	// Project roots are not readable without a topic worktree entry or member workdir
	// only when the project is registered: docs/notes.md lives in projectRoot.
	msg2, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: mainTopic, SenderType: channels.SenderUser, Text: "see docs/notes.md",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw2, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "message_id": msg2.ID, "path": "docs/notes.md",
	})
	out2, err := svc.filePreview(context.Background(), raw2)
	if err != nil {
		t.Fatal(err)
	}
	if preview := out2.(files.Preview); preview.Text != "# notes" {
		t.Fatalf("project root preview failed: %+v", preview)
	}
}

func TestFilePreviewRemoteSenderUsesRemoteBridge(t *testing.T) {
	dir := t.TempDir()
	store, err := channels.Open(filepath.Join(dir, "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", Enabled: true, Remote: "dev-server", WorkDir: "/srv/app",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "local", AgentKind: "codex", Enabled: true, WorkDir: filepath.Join(dir, "local"),
	}); err != nil {
		t.Fatal(err)
	}
	projectStorePath := filepath.Join(dir, "projects.json")
	if err := projects.Open(projectStorePath).Add(projects.Project{
		ID: "p1", Name: "remote", Path: "/srv/other", Remote: "dev-server",
	}); err != nil {
		t.Fatal(err)
	}
	if err := projects.Open(projectStorePath).Add(projects.Project{
		ID: "p2", Name: "local", Path: "/srv/local-only",
	}); err != nil {
		t.Fatal(err)
	}
	topicID := ch.Topics[0].ID
	msg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: topicID, SenderType: channels.SenderMember, SenderHandle: "dev",
		SenderRemote: "dev-server", Text: "see /srv/app/main.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &fakeFileBridge{preview: files.Preview{Path: "main.go", Name: "main.go", Kind: "text", Text: "remote"}}
	svc := &Service{store: store, projects: projects.Open(projectStorePath)}
	svc.driver = &daemonDriver{svc: svc}
	svc.driver.setRemote(remote)

	raw, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "topic_id": topicID, "message_id": msg.ID, "path": "/srv/app/main.go", "line": 3,
	})
	out, err := svc.filePreview(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	preview := out.(files.Preview)
	if preview.Remote != "dev-server" || preview.Text != "remote" {
		t.Fatalf("unexpected remote preview: %+v", preview)
	}
	if remote.remote != "dev-server" || len(remote.reqs) != 1 {
		t.Fatalf("remote bridge not called: %+v", remote)
	}
	req := remote.reqs[0]
	if req.Path != "/srv/app/main.go" || req.Line != 3 {
		t.Fatalf("unexpected remote request: %+v", req)
	}
	roots := strings.Join(req.Roots, "|")
	if !strings.Contains(roots, "/srv/app") || !strings.Contains(roots, "/srv/other") {
		t.Fatalf("missing expected remote roots: %q", roots)
	}
	if strings.Contains(roots, "local") || strings.Contains(roots, "/srv/local-only") {
		t.Fatalf("local roots leaked into remote request: %q", roots)
	}

	// A remote preview that hits the host boundary is surfaced as invalid params.
	remote.err = protocol.Errorf(protocol.CodeInvalidParams, "outside")
	if _, err := svc.filePreview(context.Background(), raw); protocolCode(err) != protocol.CodeInvalidParams {
		t.Fatalf("remote escape mapping: got %v", err)
	}

	// Missing remote bridge yields busy/unavailable.
	svc.driver.setRemote(nil)
	remote.err = nil
	if _, err := svc.filePreview(context.Background(), raw); protocolCode(err) != protocol.CodeBusy {
		t.Fatalf("missing bridge: got %v, want busy", err)
	}
}

func TestMobileChannelsIncludesEnabledFlag(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "on", AgentKind: "codex", Enabled: true, WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "off", AgentKind: "codex", Enabled: false, WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: store}
	data, err := svc.list(context.Background(), json.RawMessage(`{"mobile":true}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(data)
	if !strings.Contains(string(raw), `"enabled":true`) || !strings.Contains(string(raw), `"enabled":false`) {
		t.Fatalf("mobile channels missing enabled flags: %s", raw)
	}
}

func protocolCode(err error) string {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return perr.Code
	}
	return ""
}

func TestFilePreviewPrefersSenderWorktreeAndWorkdir(t *testing.T) {
	dir := t.TempDir()
	store, err := channels.Open(filepath.Join(dir, "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	senderDir := filepath.Join(dir, "sender-main")
	otherDir := filepath.Join(dir, "other-main")
	writePreviewFixture(t, senderDir, "internal/app/foo.go", "sender main\n")
	writePreviewFixture(t, otherDir, "internal/app/foo.go", "other main\n")
	writePreviewFixture(t, otherDir, "only-other.txt", "other only\n")
	sender, err := store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", Enabled: true, WorkDir: senderDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "reviewer", AgentKind: "codex", Enabled: true, WorkDir: otherDir,
	}); err != nil {
		t.Fatal(err)
	}
	topicID := ch.Topics[0].ID
	worktree := filepath.Join(dir, "sender-worktree")
	writePreviewFixture(t, worktree, "internal/app/foo.go", "worktree version\n")
	if err := store.UpsertTopicWorktree(channels.TopicWorktree{
		TopicID: topicID, MemberID: sender.ID, WorktreePath: worktree, Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	msg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: topicID, SenderType: channels.SenderMember,
		SenderID: sender.ID, SenderHandle: "dev", Text: "see internal/app/foo.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: store}
	raw, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "topic_id": topicID, "message_id": msg.ID,
		"path": "internal/app/foo.go", "line": 1,
	})
	out, err := svc.filePreview(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.(files.Preview); got.Text != "worktree version" {
		t.Fatalf("worktree did not win over main workdir: %+v", got)
	}

	// Other members' workdirs stay readable, but the sender's own workdir wins.
	otherRaw, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "message_id": msg.ID, "path": "only-other.txt",
	})
	otherOut, err := svc.filePreview(context.Background(), otherRaw)
	if err != nil {
		t.Fatal(err)
	}
	if got := otherOut.(files.Preview); got.Text != "other only" {
		t.Fatalf("other member workdir not readable: %+v", got)
	}

	// Without a worktree the sender's own workdir comes before other members'.
	ch2, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "second"})
	if err != nil {
		t.Fatal(err)
	}
	sender2, err := store.AddMember(channels.Member{
		ChannelID: ch2.ID, Handle: "dev", AgentKind: "codex", Enabled: true, WorkDir: senderDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{
		ChannelID: ch2.ID, Handle: "reviewer", AgentKind: "codex", Enabled: true, WorkDir: otherDir,
	}); err != nil {
		t.Fatal(err)
	}
	msg2, err := store.AppendMessage(channels.Message{
		ChannelID: ch2.ID, TopicID: ch2.Topics[0].ID, SenderType: channels.SenderMember,
		SenderID: sender2.ID, SenderHandle: "dev", Text: "see internal/app/foo.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw2, _ := json.Marshal(map[string]any{
		"channel_id": ch2.ID, "message_id": msg2.ID, "path": "internal/app/foo.go", "line": 1,
	})
	out2, err := svc.filePreview(context.Background(), raw2)
	if err != nil {
		t.Fatal(err)
	}
	if got := out2.(files.Preview); got.Text != "sender main" {
		t.Fatalf("sender workdir did not win over other member: %+v", got)
	}
}

func TestFilePreviewRemoteMatchesSenderIDBeforeHandle(t *testing.T) {
	dir := t.TempDir()
	store, err := channels.Open(filepath.Join(dir, "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "alice", AgentKind: "codex", Enabled: true, Remote: "host-a", WorkDir: "/srv/a",
	}); err != nil {
		t.Fatal(err)
	}
	target, err := store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "bob", AgentKind: "codex", Enabled: true, Remote: "host-b", WorkDir: "/srv/b",
	})
	if err != nil {
		t.Fatal(err)
	}
	topicID := ch.Topics[0].ID
	msg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: topicID, SenderType: channels.SenderMember,
		SenderID: target.ID, SenderHandle: "alice", Text: "see /srv/b/main.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &fakeFileBridge{preview: files.Preview{Path: "main.go", Name: "main.go", Kind: "text", Text: "remote"}}
	svc := &Service{store: store}
	svc.driver = &daemonDriver{svc: svc}
	svc.driver.setRemote(remote)
	raw, _ := json.Marshal(map[string]any{
		"channel_id": ch.ID, "topic_id": topicID, "message_id": msg.ID, "path": "/srv/b/main.go",
	})
	if _, err := svc.filePreview(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if remote.remote != "host-b" {
		t.Fatalf("remote = %q, want host-b from sender ID", remote.remote)
	}
	roots := strings.Join(remote.reqs[0].Roots, "|")
	if roots != "/srv/b" {
		t.Fatalf("unexpected roots: %q", roots)
	}
}

func TestFilePreviewDesktopMessageDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := channels.Open(filepath.Join(home, "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(home, "workspace")
	member, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", Enabled: true, WorkDir: workspace})
	if err != nil {
		t.Fatal(err)
	}
	const path = "skills/example/SKILL.md"
	const base = ".example/plugins/cache/my-app/"
	writePreviewFixture(t, workspace, "guide.md", "workspace")
	writePreviewFixture(t, home, base+"1.0.3-old/"+path, "old")
	writePreviewFixture(t, home, base+"1.0.6-abc123/"+path, "# Current")
	svc := &Service{store: store}
	preview := func(kind protocol.CallerKind, body, requested string) (string, error) {
		msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: ch.Topics[0].ID, SenderType: channels.SenderMember, SenderID: member.ID, Text: body, Status: channels.MessageDone})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{"channel_id": ch.ID, "message_id": msg.ID, "path": requested})
		ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: kind})
		out, err := svc.filePreview(ctx, raw)
		if err != nil {
			return "", err
		}
		return out.(files.Preview).Text, nil
	}
	body := "- **缓存**（`~/" + base + "1.0.6-abc…/`）\n  - `guide.md`\n  - `" + path + "` → 文档\n- **其他**（`~/other/`）"
	for _, text := range []string{body, strings.Replace(body, "…", "...", 1), strings.Replace(body, "…", "123", 1)} {
		if got, err := preview(protocol.CallerLocalIPC, text, path); err != nil || got != "# Current" {
			t.Fatalf("context preview %q: %v", got, err)
		}
	}
	if _, err := preview(protocol.CallerPairedDevice, body, path); err == nil {
		t.Fatal("paired device escaped workspace")
	}
	if _, err := preview(protocol.CallerLocalIPC, strings.Replace(body, "  - `"+path, "- `"+path, 1), path); err == nil {
		t.Fatal("sibling inherited unrelated directory")
	}
	if _, err := preview(protocol.CallerLocalIPC, body, "../chat.sqlite"); err == nil {
		t.Fatal("unexpected traversal")
	}
	writePreviewFixture(t, home, base+"1.0.6-abc456/"+path, "other")
	if _, err := preview(protocol.CallerLocalIPC, body, path); protocolCode(err) != protocol.CodeConflict {
		t.Fatal("ambiguous version selected")
	}
}
