package hostrouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

func TestRemoteHelpers(t *testing.T) {
	if got := safeHost("user@host:2222"); got != "user-host-2222" {
		t.Fatalf("safeHost = %q", got)
	}
	if got := remoteDaemonResourceName("arm64"); got != "codebay-linux-arm64" {
		t.Fatalf("remoteDaemonResourceName(aarch64) = %q", got)
	}
	if got := remoteDaemonResourceName("x86_64"); got != "codebay-linux" {
		t.Fatalf("remoteDaemonResourceName(x86_64) = %q", got)
	}
	startScript := remoteStartScript()
	if !strings.Contains(startScript, "--daemon") || strings.Contains(startScript, "CODEBAY_WS_ADDR") {
		t.Fatalf("remoteStartScript unexpected: %s", startScript)
	}
	if !strings.Contains(startScript, "pgrep -u") {
		t.Fatal("remoteStartScript missing live-daemon pgrep guard")
	}
	if strings.Index(startScript, "pgrep -u") > strings.Index(startScript, "tmux kill-session") {
		t.Fatal("remoteStartScript must check pgrep before tmux kill-session")
	}
	for _, script := range []string{startScript, remoteRestartScript()} {
		if !strings.Contains(script, "[c]odebay-go (--daemon|daemon)($| --socket( |$))") {
			t.Fatal("daemon process matcher must accept old and new commands without matching stdio/exec helpers")
		}
	}
	if !sshNeedsPassword("Permission denied (publickey,password).") {
		t.Fatal("expected password refusal detected")
	}
	if sshNeedsPassword("ssh_askpass: exec failed: Permission denied (password)") {
		t.Fatal("expected broken askpass ignored")
	}
	wt, br := remoteWorktreePath("/srv/repo/", "top-1", "dev")
	if wt != "/srv/repo/.codebay-worktrees/top-1-dev" || br != "cb/top-1/dev" {
		t.Fatalf("remoteWorktreePath = (%q, %q)", wt, br)
	}
	b := New(Options{PulseInterval: -1})
	defer b.Close()
	args := b.sshArgs("devbox:2222", sshConfig{hostKeyPolicy: "accept-new", connectTimeout: 30 * time.Second})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "ControlPath=") || !strings.Contains(joined, "-p 2222") || args[len(args)-1] != "devbox" {
		t.Fatalf("unexpected sshArgs: %v", args)
	}
	if strings.Contains(joined, "ControlMaster=yes") || strings.Contains(joined, "-L ") {
		t.Fatalf("sshArgs must not create a master or local forward: %v", args)
	}
}

func TestValidateHostAndKnownHostSet(t *testing.T) {
	valid := []string{"devbox", " devbox ", "user@devbox", "user@devbox:2222", "10.0.0.5:22"}
	for _, in := range valid {
		if _, err := ValidateHost(in); err != nil {
			t.Fatalf("ValidateHost(%q) = %v", in, err)
		}
	}
	invalid := []string{"", "-oProxyCommand=x", "user@", "@devbox", "a@b@c", "dev box", "devbox;rm", "devbox:0", "devbox:70000", "devbox:abc", "host/path", "host:22:23"}
	for _, in := range invalid {
		if _, err := ValidateHost(in); err == nil {
			t.Fatalf("ValidateHost(%q) accepted", in)
		}
	}
	known, disabled := KnownHostSet(HostSources{
		Settings: map[string]any{
			SettingMachineHosts:         []any{"devbox", "user@devbox", "bad host"},
			SettingDisabledMachineHosts: []string{"devbox"},
		},
		ProjectRemotes: []string{"buildbox:2222"},
		ChannelRemotes: []string{"devbox", "agentbox"},
	})
	if strings.Join(known, ",") != "agentbox,buildbox:2222,devbox,user@devbox" {
		t.Fatalf("known = %v", known)
	}
	if strings.Join(disabled, ",") != "devbox" {
		t.Fatalf("disabled = %v", disabled)
	}
}

type fakeRemoteDaemon struct {
	mu               sync.Mutex
	methods          []string
	startCount       int
	promptCount      int
	holdReady        bool
	sessions         map[string]bool
	approved         acpservice.ApproveParams
	mcpResp          string
	worktrees        []string
	worktreeBranches map[string]string
	removed          bool
	evClients        []*ipc.Client
	allConns         []net.Conn
	connSeq          atomic.Int64
	lastStart        acpservice.StartParams
	lastPrompt       acpservice.PromptParams
	settings         map[string]any
	settingsFail     bool
	settingsNoMethod bool
	capabilities     []string
	lastPreview      files.PreviewRequest
	preview          files.Preview
	echoErr          *protocol.Error
}

func newFakeRemoteDaemon() *fakeRemoteDaemon {
	return &fakeRemoteDaemon{
		worktrees:        []string{"/srv/app"},
		worktreeBranches: map[string]string{},
		sessions:         map[string]bool{},
		settings:         map[string]any{},
	}
}

func (f *fakeRemoteDaemon) dial() (*ipc.Client, error) {
	cConn, sConn := net.Pipe()
	f.mu.Lock()
	f.allConns = append(f.allConns, sConn)
	f.mu.Unlock()
	sc := ipc.NewClient(sConn)
	go f.serve(sc)
	return ipc.NewClient(cConn), nil
}

func (f *fakeRemoteDaemon) dropAll() {
	f.mu.Lock()
	conns := append([]net.Conn(nil), f.allConns...)
	f.allConns = nil
	f.evClients = nil
	f.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (f *fakeRemoteDaemon) emit(kind string, payload any) {
	body, _ := json.Marshal(protocol.Event{Type: kind, Payload: mustJSON(payload)})
	f.mu.Lock()
	clients := append([]*ipc.Client(nil), f.evClients...)
	f.mu.Unlock()
	for _, c := range clients {
		_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: body})
	}
}

func (f *fakeRemoteDaemon) serve(c *ipc.Client) {
	defer c.Close()
	for {
		frame, err := c.Read()
		if err != nil {
			return
		}
		if frame.Type != ipc.TypeRPC {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(frame.Payload, &req) != nil {
			continue
		}
		f.mu.Lock()
		f.methods = append(f.methods, req.Method)
		f.mu.Unlock()
		var res any = map[string]any{"ok": true}
		switch req.Method {
		case "events.subscribe":
			f.mu.Lock()
			f.evClients = append(f.evClients, c)
			f.mu.Unlock()
			_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, res, nil)})
			continue
		case protocol.MethodPing:
			res = map[string]bool{"pong": true}
		case "describe":
			f.mu.Lock()
			caps := append([]string(nil), f.capabilities...)
			f.mu.Unlock()
			res = protocol.DescribeResult{Capabilities: caps}
		case protocol.MethodSettingsGet:
			f.mu.Lock()
			fail := f.settingsFail
			noMethod := f.settingsNoMethod
			vals := map[string]any{}
			for k, v := range f.settings {
				vals[k] = v
			}
			f.mu.Unlock()
			if noMethod {
				_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeMethodNotFound, "method not found"))})
				continue
			}
			if fail {
				_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeInternal, "settings load failed"))})
				continue
			}
			res = map[string]any{"settings": vals}
		case protocol.MethodAgentsResolve:
			res = map[string]any{"argv": []string{"fake-agent", "acp"}}
		case "test.echo":
			var p struct {
				Value string `json:"value"`
			}
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			echoErr := f.echoErr
			f.mu.Unlock()
			if echoErr != nil {
				_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, echoErr)})
				continue
			}
			res = map[string]any{"value": p.Value}
		case protocol.MethodFilesPreview:
			var p files.PreviewRequest
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			f.lastPreview = p
			result := f.preview
			f.mu.Unlock()
			res = result
		case protocol.MethodAgentStart:
			var p acpservice.StartParams
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			f.startCount++
			f.lastStart = p
			f.sessions[p.ID] = true
			f.mu.Unlock()
			_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, res, nil)})
			f.emit(protocol.EventAgentEntry, acpservice.EntryEvent{
				ChannelAttempt: p.ChannelAttempt,
				ID:             p.ID,
				Index:          0,
				Entry:          acp.Entry{Kind: acp.EntryAgent, Text: "remote-start-reply"},
			})
			f.emit(protocol.EventAgentStatus, acpservice.StatusEvent{
				ChannelAttempt: p.ChannelAttempt,
				ID:             p.ID,
				Context:        &acp.TurnContext{Used: 81, Size: 100, Compact: "compacted", AfterUsed: 23, AfterSize: 100},
				Status:         acpservice.StatusReady,
			})
			continue
		case protocol.MethodAgentPrompt:
			var p acpservice.PromptParams
			_ = json.Unmarshal(req.Params, &p)
			var hold bool
			f.mu.Lock()
			exists := f.sessions[p.ID]
			hold = f.holdReady
			if exists {
				f.promptCount++
				f.lastPrompt = p
			}
			f.mu.Unlock()
			if !exists {
				_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, protocol.Errorf(protocol.CodeNotFound, "session not found"))})
				continue
			}
			_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, res, nil)})
			if !hold {
				f.emit(protocol.EventAgentEntry, acpservice.EntryEvent{
					ChannelAttempt: p.ChannelAttempt,
					ID:             p.ID,
					Index:          1,
					Entry:          acp.Entry{Kind: acp.EntryAgent, Text: "remote-prompt-reply"},
				})
				f.emit(protocol.EventAgentStatus, acpservice.StatusEvent{
					ChannelAttempt: p.ChannelAttempt,
					ID:             p.ID,
					Status:         acpservice.StatusReady,
				})
			}
			continue
		case channelmcp.Method:
			var fIn channelmcp.Frame
			_ = json.Unmarshal(req.Params, &fIn)
			if fIn.Push {
				f.mu.Lock()
				f.mcpResp = string(fIn.Bytes)
				f.mu.Unlock()
				res = channelmcp.Frame{Ticket: fIn.Ticket, Final: true}
			} else {
				callBytes, _ := json.Marshal(channelmcp.Call{Name: "workspace_get"})
				res = channelmcp.Frame{Ticket: fIn.Ticket, Bytes: callBytes, Final: true}
			}
		case protocol.MethodAgentApprove:
			var p acpservice.ApproveParams
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			f.approved = p
			f.mu.Unlock()
		case protocol.MethodWorkspacesList:
			var params struct{ Directory string }
			_ = json.Unmarshal(req.Params, &params)
			if params.Directory == "/srv/shared" {
				failure := protocol.Errorf(protocol.CodeInvalidParams, "gitread: worktree list: fatal: not a git repository")
				_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, failure)})
				continue
			}
			var list []map[string]string
			f.mu.Lock()
			for _, w := range f.worktrees {
				list = append(list, map[string]string{"path": w, "branch": f.worktreeBranches[w]})
			}
			f.mu.Unlock()
			res = map[string]any{"worktrees": list}
		case "workspaces.create":
			var p struct {
				RepositoryRoot string `json:"repository_root"`
				Path           string `json:"path"`
				Branch         string `json:"branch"`
			}
			_ = json.Unmarshal(req.Params, &p)
			f.mu.Lock()
			f.worktrees = append(f.worktrees, p.Path)
			if f.worktreeBranches == nil {
				f.worktreeBranches = map[string]string{}
			}
			f.worktreeBranches[p.Path] = p.Branch
			f.mu.Unlock()
			res = map[string]string{"RepositoryRoot": p.RepositoryRoot, "Path": p.Path, "Branch": p.Branch}
		case "workspaces.remove.plan":
			res = map[string]string{"token": "tok-1"}
		case "git.plan.apply":
			f.mu.Lock()
			f.removed = true
			f.mu.Unlock()
		}
		_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, res, nil)})
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func waitUntil(t *testing.T, label string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", label)
}

func TestBridgeRemoteTurnMCPApprovalWorktreeAndReconnect(t *testing.T) {
	fake := newFakeRemoteDaemon()
	var eventsMu sync.Mutex
	var broadcasts []string

	svc, err := channelsapi.New(channelsapi.Options{
		DBPath: filepath.Join(t.TempDir(), "channels.sqlite"),
		Broadcast: func(kind string, _ any) {
			eventsMu.Lock()
			broadcasts = append(broadcasts, kind)
			eventsMu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var notifiedTopics []string
	var notifyMu sync.Mutex
	bridge := New(Options{
		OnEvent: svc.OnAgentEvent,
		OnTool:  svc.Hub().ChannelTool,
		OnInputChanged: func(topicID string) {
			notifyMu.Lock()
			notifiedTopics = append(notifiedTopics, topicID)
			notifyMu.Unlock()
			svc.NotifyTopic(topicID)
		},
		DialHost: func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
			return fake.dial, nil, nil
		},
		PulseInterval: -1,
	})
	svc.SetRemoteBridge(bridge)
	defer svc.Close()

	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo", Name: "remote-ch"})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := svc.Store().AddMember(channels.Member{
		ChannelID:      ch.ID,
		Handle:         "linux",
		AgentKind:      "codex",
		Remote:         "devbox",
		WorkDir:        "/srv/app",
		CompactPercent: 80,
		Enabled:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	topID := ch.Topics[0].ID

	// 1. First turn uses agents.resolve + agent.start and stores streamed reply.
	if _, err := svc.Hub().SendUserMessageWithMentions(context.Background(), ch.ID, topID, "first", []string{mem.ID}, nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "first remote reply", func() bool {
		msgs, _ := svc.Store().ListTopicMessages(topID, 20)
		for _, m := range msgs {
			if m.SenderType == channels.SenderMember && m.Status == channels.MessageDone && m.Text == "remote-start-reply" && m.Context != nil && m.Context.AfterUsed == 23 {
				return true
			}
		}
		return false
	})
	fake.mu.Lock()
	starts, prompts := fake.startCount, fake.promptCount
	lastStart := fake.lastStart
	fake.mu.Unlock()
	if lastStart.CompactPercent != 80 {
		t.Fatal("remote threshold missing", lastStart.CompactPercent)
	}
	if !lastStart.RemoteChannel {
		t.Fatal("remote session must use owner MCP router")
	}
	if starts != 1 || prompts != 0 {
		t.Fatalf("expected 1 start and 0 prompts, got starts=%d prompts=%d", starts, prompts)
	}

	mem.CompactPercent = 90
	if _, _, err := svc.Store().UpdateMember(mem); err != nil {
		t.Fatal(err)
	}
	// 2. Second turn reuses remote session via agent.prompt (no second agent.start).
	if _, err := svc.Hub().SendUserMessageWithMentions(context.Background(), ch.ID, topID, "second", []string{mem.ID}, nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "second remote reply", func() bool {
		msgs, _ := svc.Store().ListTopicMessages(topID, 20)
		for _, m := range msgs {
			if m.SenderType == channels.SenderMember && m.Status == channels.MessageDone && m.Text == "remote-prompt-reply" {
				return true
			}
		}
		return false
	})
	fake.mu.Lock()
	starts, prompts = fake.startCount, fake.promptCount
	limit := fake.lastPrompt.CompactPercent
	fake.mu.Unlock()
	if limit != 90 {
		t.Fatal("stale remote threshold", limit)
	}
	if starts != 1 || prompts != 1 {
		t.Fatalf("expected 1 start and 1 prompt, got starts=%d prompts=%d", starts, prompts)
	}

	// 2b. Enabling BillionContext restarts the remote session with BillionContext=true and CompactPercent=0.
	mem.BillionContext = true
	if _, _, err := svc.Store().UpdateMember(mem); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Hub().SendUserMessageWithMentions(context.Background(), ch.ID, topID, "bili-turn", []string{mem.ID}, nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "remote restart for billion-context", func() bool {
		fake.mu.Lock()
		ok := fake.startCount == 2 && fake.lastStart.BillionContext
		fake.mu.Unlock()
		if !ok {
			return false
		}
		msgs, _ := svc.Store().ListTopicMessages(topID, 20)
		doneCount := 0
		for _, m := range msgs {
			if m.SenderType == channels.SenderMember && m.Status == channels.MessageDone {
				doneCount++
			}
		}
		return doneCount >= 3
	})
	fake.mu.Lock()
	biliStart := fake.lastStart
	fake.mu.Unlock()
	if !biliStart.BillionContext || biliStart.CompactPercent != 0 {
		t.Fatalf("expected remote start with BillionContext=true CompactPercent=0, got %+v", biliStart)
	}
	lastStart = biliStart

	// 3. Remote MCP exchange routes through bridge -> hub.ChannelTool -> remote RPC.
	fake.emit(channelmcp.Event, channelmcp.Ticket{
		ID:   lastStart.ID,
		Key:  "mcp-key-1",
		Turn: lastStart.ChannelTurn,
	})
	waitUntil(t, "mcp response RPC", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.mcpResp != ""
	})
	fake.mu.Lock()
	mcpResp := fake.mcpResp
	fake.mu.Unlock()
	if !strings.Contains(mcpResp, `"Error":""`) || !strings.Contains(mcpResp, `"Text"`) {
		t.Fatalf("unexpected mcp response: %s", mcpResp)
	}

	// 4. Remote approval populates PendingInputs, broadcasts EventChannelApproval,
	// forwards agent.approve, and clears state + broadcasts EventChannelInputClosed.
	fake.mu.Lock()
	fake.holdReady = true
	fake.mu.Unlock()
	if _, err := svc.Hub().SendUserMessageWithMentions(context.Background(), ch.ID, topID, "approval-turn", []string{mem.ID}, nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "third turn prompt received", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.promptCount >= 2
	})
	fake.mu.Lock()
	activeAttempt := fake.lastPrompt.ChannelAttempt
	fake.mu.Unlock()
	reqEvt := acpservice.RequestEvent{
		ChannelAttempt: activeAttempt,
		ID:             lastStart.ID,
		RequestID:      42,
		Request:        acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "run ls"}},
	}
	fake.emit(protocol.EventAgentRequest, reqEvt)
	waitUntil(t, "remote pending input", func() bool {
		return len(bridge.PendingInputs(lastStart.ID)) == 1
	})
	handled, _, err := svc.Approve(context.Background(), mustJSON(acpservice.ApproveParams{
		ID:        lastStart.ID,
		RequestID: 42,
		OptionID:  "allow_once",
	}))
	if err != nil || !handled {
		t.Fatalf("Approve = (handled=%v, err=%v)", handled, err)
	}
	if len(bridge.PendingInputs(lastStart.ID)) != 0 {
		t.Fatal("expected pending input cleared after approve")
	}
	fake.mu.Lock()
	approved := fake.approved
	fake.mu.Unlock()
	if approved.RequestID != 42 || approved.OptionID != "allow_once" {
		t.Fatalf("unexpected forwarded approve: %+v", approved)
	}
	waitUntil(t, "EventChannelApproval broadcast", func() bool {
		eventsMu.Lock()
		defer eventsMu.Unlock()
		hasApproval, hasClosed := false, false
		for _, k := range broadcasts {
			if k == protocol.EventChannelApproval {
				hasApproval = true
			}
			if k == protocol.EventChannelInputClosed {
				hasClosed = true
			}
		}
		return hasApproval && hasClosed
	})

	if !bridge.NonGitDirectory(context.Background(), "devbox", "/srv/shared") || bridge.NonGitDirectory(context.Background(), "devbox", "/srv/app") {
		t.Fatal("remote repository probe returned wrong isolation mode")
	}
	// 5. Worktree creation and removal use POSIX paths on remote daemon.
	root, wt, br, err := bridge.EnsureWorktree(context.Background(), "devbox", "/srv/app", topID, "linux")
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if root != "/srv/app" || !strings.HasPrefix(wt, "/srv/app/.codebay-worktrees/") || !strings.HasPrefix(br, "cb/") {
		t.Fatalf("unexpected worktree: (%q, %q, %q)", root, wt, br)
	}
	if err := bridge.RemoveWorktree(context.Background(), "devbox", root, wt, true); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
	fake.mu.Lock()
	removed := fake.removed
	fake.mu.Unlock()
	if !removed {
		t.Fatal("expected git.plan.apply called for RemoveWorktree")
	}

	// 6. Drop dead tunnel and verify subsequent turn reconnects seamlessly.
	fake.dropAll()
	waitUntil(t, "disconnected host dropped", func() bool {
		return bridge.getLink("devbox") == nil
	})
	if err := bridge.SendTurn(context.Background(), channels.TurnRequest{
		Channel:    ch,
		Topic:      ch.Topics[0],
		Member:     mem,
		SessionKey: lastStart.ID,
		Attempt:    "att-reconnect",
		Prompt:     "after drop",
	}); err != nil {
		t.Fatalf("SendTurn after reconnect: %v", err)
	}
}

func TestBridgeAutoReconnectsAfterUnexpectedDrop(t *testing.T) {
	fake := newFakeRemoteDaemon()
	var dialCount atomic.Int32
	bridge := New(Options{
		DialHost: func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
			dialCount.Add(1)
			return fake.dial, nil, nil
		},
		PulseInterval:  50 * time.Millisecond,
		ReconnectDelay: 20 * time.Millisecond,
	})
	defer bridge.Close()

	bridge.Prewarm([]string{"devbox"})
	waitUntil(t, "initial prewarm connected", func() bool {
		stMap := bridge.Status().(map[string]HostStatus)
		return stMap["devbox"].Connected
	})

	initialDials := dialCount.Load()
	fake.dropAll()

	waitUntil(t, "auto-reconnect after drop", func() bool {
		stMap := bridge.Status().(map[string]HostStatus)
		st := stMap["devbox"]
		return dialCount.Load() > initialDials && st.Connected && st.Error == ""
	})
}

func TestBridgePulseRetriesFailedInitialPrewarm(t *testing.T) {
	fake := newFakeRemoteDaemon()
	var attempts atomic.Int32
	bridge := New(Options{
		DialHost: func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
			if attempts.Add(1) == 1 {
				return nil, nil, errors.New("temporary ssh failure")
			}
			return fake.dial, nil, nil
		},
		PulseInterval:  40 * time.Millisecond,
		ReconnectDelay: 15 * time.Millisecond,
	})
	defer bridge.Close()

	bridge.Prewarm([]string{"devbox"})
	waitUntil(t, "initial failure recorded", func() bool {
		stMap := bridge.Status().(map[string]HostStatus)
		st := stMap["devbox"]
		return !st.Connected && strings.Contains(st.Error, "temporary ssh failure")
	})

	waitUntil(t, "pulseLoop recovered failed prewarm", func() bool {
		stMap := bridge.Status().(map[string]HostStatus)
		st := stMap["devbox"]
		return st.Connected && st.Error == "" && attempts.Load() >= 2
	})
}

func TestBridgeIgnoresStaleInputs(t *testing.T) {
	b := New(Options{PulseInterval: -1})
	defer b.Close()
	id := channels.SessionKey("ch", "topic", "member")
	b.mu.Lock()
	b.hosts["host"] = &hostState{attempt: 1}
	b.mu.Unlock()
	b.ensureSessionLocked(id, "host", "topic").attempt = "current"
	request := acpservice.RequestEvent{ID: id, ChannelAttempt: "current", RequestID: 1}
	b.handleRemoteEvent("host", 1, protocol.EventAgentRequest, mustJSON(request))
	b.handleRemoteEvent("host", 1, protocol.EventAgentStatus, mustJSON(acpservice.StatusEvent{ID: id, ChannelAttempt: "old", Status: acpservice.StatusReady}))
	request.RequestID = 2
	b.handleRemoteEvent("other", 1, protocol.EventAgentRequest, mustJSON(request))
	request.ChannelAttempt = "old"
	b.handleRemoteEvent("host", 1, protocol.EventAgentRequest, mustJSON(request))
	// A late event from a replaced attempt must be dropped before touching state.
	request.ChannelAttempt = "current"
	b.handleRemoteEvent("host", 2, protocol.EventAgentRequest, mustJSON(request))
	if got := b.PendingInputs(id); len(got) != 1 || got[0].RequestID != 1 {
		t.Fatalf("current approval lost: %+v", got)
	}
	b.handleRemoteEvent("host", 1, protocol.EventChannelInputClosed, mustJSON(map[string]any{"id": id, "channel_attempt": "current", "request_id": 1}))
	if len(b.PendingInputs(id)) != 0 {
		t.Fatal("stale approval queued")
	}
}

func TestBridgePromptFallback(t *testing.T) {
	for _, e := range []error{protocol.Errorf(protocol.CodeBusy, "the agent is working"), errors.New("connection lost"), protocol.Errorf(protocol.CodeInvalidParams, "bad input")} {
		if missingRemoteSession(e) {
			t.Fatalf("would replace session on %v", e)
		}
	}
	if !missingRemoteSession(protocol.Errorf(protocol.CodeInvalidParams, "no agent session %q", "chan:c:t:m")) {
		t.Fatal("missing session must start")
	}
}

func TestBridgeHandshake(t *testing.T) {
	for _, mode := range []string{"early", "denied", "hello", "wrong-version", "timeout", "wrong-id"} {
		t.Run(mode, func(t *testing.T) {
			a, b := net.Pipe()
			client, server := ipc.NewClient(a), ipc.NewClient(b)
			defer client.Close()
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			go func() {
				defer server.Close()
				if _, err := server.Read(); err != nil {
					return
				}
				if mode == "timeout" {
					<-ctx.Done()
					return
				}
				if mode == "wrong-version" {
					_ = server.Send(ipc.Frame{Type: ipc.TypeWelcome, Payload: []byte(`{"version":0}`)})
					return
				}
				if mode == "hello" {
					_ = server.Send(ipc.Frame{Type: ipc.TypeError, Payload: []byte("version mismatch")})
					return
				}
				id := json.RawMessage(`"daemon-remote-events"`)
				var err error
				switch mode {
				case "early":
					_ = server.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: mustJSON(protocol.Event{Type: protocol.EventAgentRequest})})
				case "denied":
					err = protocol.Errorf(protocol.CodeInvalidParams, "denied")
				case "wrong-id":
					id = json.RawMessage(`"other"`)
				}
				_ = server.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(id, protocol.SubscribeResult{}, err)})
			}()
			if mode == "hello" || mode == "wrong-version" {
				if client.ProbeHello(ctx) == nil {
					t.Fatal("hello rejection ignored")
				}
				return
			}
			events, err := subscribeRemote(ctx, client)
			if mode == "early" {
				if err != nil || len(events) != 1 || events[0].Type != protocol.EventAgentRequest {
					t.Fatalf("early event lost: %v %v", events, err)
				}
			} else if err == nil {
				t.Fatal("invalid subscription accepted")
			}
		})
	}
}

func TestBridgeMCPReplayAcrossReconnect(t *testing.T) {
	fake := newFakeRemoteDaemon()
	var calls atomic.Int32
	bridge := New(Options{
		DialHost:      func(context.Context, string) (func() (*ipc.Client, error), func(), error) { return fake.dial, nil, nil },
		PulseInterval: time.Second, ReconnectDelay: 20 * time.Millisecond,
		OnTool: func(host string, tk channelmcp.Ticket, c channelmcp.Call) channelmcp.Result {
			if calls.Add(1) == 1 {
				fake.dropAll()
			}
			return channelmcp.Result{Text: "committed"}
		},
	})
	defer bridge.Close()
	first, err := bridge.ensureLink(context.Background(), "orb")
	if err != nil {
		t.Fatal(err)
	}
	tk := channelmcp.Ticket{ID: "chan:c:t:m", Key: "retry", Turn: 7}
	bridge.bindSessionMCP(first, "orb", tk.ID)
	fake.emit(channelmcp.Event, tk)
	waitUntil(t, "new tunnel", func() bool {
		link := bridge.getLink("orb")
		return link != nil && link != first
	})
	fake.emit(channelmcp.Event, tk)
	waitUntil(t, "replayed MCP response", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return strings.Contains(fake.mcpResp, "committed")
	})
	if calls.Load() != 1 {
		t.Fatalf("operation executed %d times", calls.Load())
	}
}

func TestBridgeSkipsAndDisconnectsDisabledHost(t *testing.T) {
	fake := newFakeRemoteDaemon()
	var dials atomic.Int32
	bridge := New(Options{
		DialHost: func(context.Context, string) (func() (*ipc.Client, error), func(), error) {
			dials.Add(1)
			return fake.dial, nil, nil
		},
		PulseInterval:  time.Second,
		ReconnectDelay: 20 * time.Millisecond,
	})
	defer bridge.Close()

	// Disable cem before connecting -> ensureLink & Prewarm must skip it.
	bridge.SyncDisabledHosts([]string{"cem"})
	if _, err := bridge.ensureLink(context.Background(), "cem"); err == nil {
		t.Fatal("expected disabled host ensureLink to fail")
	}
	bridge.Prewarm([]string{"cem"})
	time.Sleep(40 * time.Millisecond)
	if dials.Load() != 0 {
		t.Fatalf("expected 0 dials for disabled host, got %d", dials.Load())
	}
	stMap := bridge.Status().(map[string]HostStatus)
	if _, ok := stMap["cem"]; ok {
		t.Fatalf("disabled host appeared in Status: %+v", stMap)
	}

	// Re-enable vm121, connect it, then disable it -> tunnel must be dropped & hidden.
	if _, err := bridge.ensureLink(context.Background(), "vm121"); err != nil {
		t.Fatalf("connect vm121: %v", err)
	}
	if bridge.getLink("vm121") == nil {
		t.Fatal("expected active link for vm121")
	}
	bridge.SyncDisabledHosts([]string{"cem", "vm121"})
	if bridge.getLink("vm121") != nil {
		t.Fatal("expected vm121 link closed after disabling")
	}
	stMap = bridge.Status().(map[string]HostStatus)
	if _, ok := stMap["vm121"]; ok {
		t.Fatalf("disabled vm121 still present in Status: %+v", stMap)
	}
}

func TestBridgeEnsureWorktreeManagedLimitAndReuse(t *testing.T) {
	fake := newFakeRemoteDaemon()
	fake.worktrees = []string{
		"/srv/app",
		"/srv/app/.codebay-worktrees/top-x-dev",
		"/srv/app/.codebay-worktrees/t-a",
		"/srv/app/.codebay-worktrees/t-b",
		"/srv/app/.worktrees/user-ordinary",
	}
	fake.worktreeBranches["/srv/app/.codebay-worktrees/top-x-dev"] = "cb/top-x/dev"
	bridge := New(Options{
		DialHost: func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
			return fake.dial, nil, nil
		},
		PulseInterval: -1,
	})
	defer bridge.Close()
	ctx := context.Background()

	root, wt, br, err := bridge.EnsureWorktree(ctx, "devbox", "/srv/app", "top-x", "dev")
	if err != nil {
		t.Fatalf("reuse EnsureWorktree: %v", err)
	}
	if root != "/srv/app" || wt != "/srv/app/.codebay-worktrees/top-x-dev" || br != "cb/top-x/dev" {
		t.Fatalf("reuse result = (%q, %q, %q)", root, wt, br)
	}
	fake.mu.Lock()
	for _, method := range fake.methods {
		if method == "workspaces.create" {
			fake.mu.Unlock()
			t.Fatal("reused worktree called workspaces.create")
		}
	}
	fake.mu.Unlock()

	if _, _, _, err := bridge.EnsureWorktree(ctx, "devbox", "/srv/app", "top-new", "dev"); !errors.Is(err, gitwrite.ErrManagedWorktreeLimit) {
		t.Fatalf("new managed worktree error = %v, want ErrManagedWorktreeLimit", err)
	}
	fake.mu.Lock()
	creates := 0
	for _, method := range fake.methods {
		if method == "workspaces.create" {
			creates++
		}
	}
	fake.mu.Unlock()
	if creates != 0 {
		t.Fatalf("refused worktree still called workspaces.create %d times", creates)
	}
}

func TestBridgeEnsureWorktreeRejectsBranchMismatch(t *testing.T) {
	fake := newFakeRemoteDaemon()
	fake.worktrees = []string{
		"/srv/app",
		"/srv/app/.codebay-worktrees/top-x-dev",
	}
	fake.worktreeBranches["/srv/app/.codebay-worktrees/top-x-dev"] = "cb/other/dev"
	bridge := New(Options{
		DialHost: func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
			return fake.dial, nil, nil
		},
		PulseInterval: -1,
	})
	defer bridge.Close()

	if _, _, _, err := bridge.EnsureWorktree(context.Background(), "devbox", "/srv/app", "top-x", "dev"); !errors.Is(err, gitwrite.ErrPathExists) {
		t.Fatalf("branch mismatch error = %v, want ErrPathExists", err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, method := range fake.methods {
		if method == "workspaces.create" {
			t.Fatal("branch mismatch called workspaces.create")
		}
	}
}

func newEngineTestBridge(t *testing.T, fake *fakeRemoteDaemon, local *settings.Store) *Router {
	t.Helper()
	b := New(Options{
		Settings: local,
		DialHost: func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
			return fake.dial, nil, nil
		},
		PulseInterval: -1,
	})
	t.Cleanup(b.Close)
	return b
}

func engineTurnRequest(member channels.Member, key string, attempt int64) channels.TurnRequest {
	ch := channels.Channel{ID: "ch-1", Name: "ops"}
	return channels.TurnRequest{
		Channel:          ch,
		Topic:            channels.Topic{ID: "topic-1", Title: "main"},
		Member:           member,
		SessionKey:       key,
		Attempt:          fmt.Sprintf("attempt-%d", attempt),
		MessageID:        attempt,
		Prompt:           "hello",
		EffectiveWorkDir: member.WorkDir,
	}
}

func TestBridgeUsesExecutorContextEngineSetting(t *testing.T) {
	fake := newFakeRemoteDaemon()
	fake.settings = map[string]any{acpservice.ContextEngineSettingKey: acpservice.ContextEngineBillion}
	local := settings.Open(filepath.Join(t.TempDir(), "local.json"))
	if _, err := local.Patch(map[string]any{acpservice.ContextEngineSettingKey: acpservice.ContextEngineBuiltin}); err != nil {
		t.Fatal(err)
	}
	b := newEngineTestBridge(t, fake, local)
	mem := channels.Member{ID: "m1", Remote: "devbox", AgentKind: "codex", WorkDir: "/srv/app", Enabled: true, BillionContext: true}
	if err := b.SendTurn(context.Background(), engineTurnRequest(mem, "k1", 1)); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	got := fake.lastStart.ContextEngine
	fake.mu.Unlock()
	if got != acpservice.ContextEngineBillion {
		t.Fatalf("expected executor legacy engine, got %q", got)
	}
}

func TestBridgeUsesExecutorBuiltinWithCapabilityCheck(t *testing.T) {
	fake := newFakeRemoteDaemon()
	fake.settings = map[string]any{acpservice.ContextEngineSettingKey: acpservice.ContextEngineBuiltin}
	fake.capabilities = []string{"context.engine"}
	local := settings.Open(filepath.Join(t.TempDir(), "local.json"))
	if _, err := local.Patch(map[string]any{acpservice.ContextEngineSettingKey: acpservice.ContextEngineBillion}); err != nil {
		t.Fatal(err)
	}
	b := newEngineTestBridge(t, fake, local)
	mem := channels.Member{ID: "m1", Remote: "devbox", AgentKind: "codex", WorkDir: "/srv/app", Enabled: true, BillionContext: true}
	if err := b.SendTurn(context.Background(), engineTurnRequest(mem, "k2", 1)); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	got := fake.lastStart.ContextEngine
	fake.mu.Unlock()
	if got != acpservice.ContextEngineBuiltin {
		t.Fatalf("expected executor builtin engine, got %q", got)
	}
}

func TestBridgeContextEngineSettingsReadFailureAndOldDaemon(t *testing.T) {
	fake := newFakeRemoteDaemon()
	fake.settingsFail = true
	b := newEngineTestBridge(t, fake, nil)
	mem := channels.Member{ID: "m1", Remote: "devbox", AgentKind: "codex", WorkDir: "/srv/app", Enabled: true, BillionContext: true}
	err := b.SendTurn(context.Background(), engineTurnRequest(mem, "k3", 1))
	if err == nil || !strings.Contains(err.Error(), "read executor settings") {
		t.Fatalf("expected executor settings read error, got %v", err)
	}
	fake.mu.Lock()
	starts := fake.startCount
	fake.settingsFail = false
	fake.settings = map[string]any{acpservice.ContextEngineSettingKey: acpservice.ContextEngineBuiltin}
	fake.mu.Unlock()
	if starts != 0 {
		t.Fatalf("must not start agent after settings failure, starts=%d", starts)
	}
	err = b.SendTurn(context.Background(), engineTurnRequest(mem, "k4", 2))
	if err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatalf("expected old daemon capability error, got %v", err)
	}
	fake.mu.Lock()
	fake.settingsNoMethod = true
	fake.mu.Unlock()
	err = b.SendTurn(context.Background(), engineTurnRequest(mem, "k5", 3))
	if err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatalf("expected old daemon upgrade error for missing settings RPC, got %v", err)
	}
}

func TestBridgeResumesWithRecordedContextEngine(t *testing.T) {
	fake := newFakeRemoteDaemon()
	fake.settings = map[string]any{acpservice.ContextEngineSettingKey: acpservice.ContextEngineBuiltin}
	fake.capabilities = []string{"context.engine"}
	b := newEngineTestBridge(t, fake, nil)
	mem := channels.Member{ID: "m1", Remote: "devbox", AgentKind: "codex", WorkDir: "/srv/app", Enabled: true, BillionContext: true}
	req := engineTurnRequest(mem, "k5", 1)
	req.ResumeSessionID = "provider-session-1"
	req.ResumeContextEngine = acpservice.ContextEngineBillion
	if err := b.SendTurn(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	got := fake.lastStart.ContextEngine
	settingsCalls := 0
	for _, m := range fake.methods {
		if m == protocol.MethodSettingsGet {
			settingsCalls++
		}
	}
	fake.mu.Unlock()
	if got != acpservice.ContextEngineBillion {
		t.Fatalf("resume must keep recorded billion engine, got %q", got)
	}
	if settingsCalls != 0 {
		t.Fatalf("resume with recorded engine must not consult fresh settings, calls=%d", settingsCalls)
	}
}

func TestBridgePreviewFile(t *testing.T) {
	fake := newFakeRemoteDaemon()
	fake.preview = files.Preview{
		Path: "internal/app/foo.go", Name: "foo.go", Kind: "text", Text: "package app",
		StartLine: 1, EndLine: 1, TotalLines: 1,
	}
	bridge := New(Options{
		DialHost: func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
			return fake.dial, nil, nil
		},
		PulseInterval: -1,
	})
	defer bridge.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := files.PreviewRequest{Roots: []string{"/srv/app"}, Path: "internal/app/foo.go", Line: 1}
	got, err := bridge.PreviewFile(ctx, "devbox", req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "internal/app/foo.go" || got.Text != "package app" || got.Kind != "text" {
		t.Fatalf("unexpected preview: %+v", got)
	}
	fake.mu.Lock()
	last := fake.lastPreview
	fake.mu.Unlock()
	if last.Path != req.Path || last.Line != 1 || len(last.Roots) != 1 || last.Roots[0] != "/srv/app" {
		t.Fatalf("remote params = %+v", last)
	}
}

func TestReverseForwardValidation(t *testing.T) {
	b := New(Options{PulseInterval: -1})
	defer b.Close()
	if _, err := b.ReverseForward(context.Background(), "unknown-host", "/tmp/x.sock", "127.0.0.1:1234"); err == nil {
		t.Fatal("unknown host must be rejected")
	}
	b.SyncKnownHosts([]string{"devbox"})
	if _, err := b.ReverseForward(context.Background(), "devbox", "", "127.0.0.1:1234"); err == nil {
		t.Fatal("empty remote socket must be rejected")
	}
	if _, err := b.ReverseForward(context.Background(), "devbox", "/tmp/x.sock", "not-an-address"); err == nil {
		t.Fatal("invalid local address must be rejected")
	}
	var _ Forward = (*sshForward)(nil)
}
