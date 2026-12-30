package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/client"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// exitGateControlPlane serves both the control-plane event/call sockets and
// the daemon session-transport sockets over in-memory pipes, forwarding every
// RPC to a real registry. It can drop the live event socket and refuse dials
// to simulate a daemon restart or an event-buffer overflow.
type exitGateControlPlane struct {
	t    *testing.T
	reg  *rpc.Registry
	mu   sync.Mutex
	down bool

	instance          string
	resyncReason      string
	resyncOnReconnect bool

	eventsConns []net.Conn
	conns       []net.Conn
	subscribes  []map[string]any
}

func (p *exitGateControlPlane) currentInstance() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.instance
}

func (p *exitGateControlPlane) encode(v any) []byte {
	p.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		p.t.Fatalf("encode fake control frame: %v", err)
	}
	return raw
}

// dialConn returns the client side of a fresh pipe served by the control plane.
func (p *exitGateControlPlane) dialConn() (net.Conn, error) {
	p.mu.Lock()
	if p.down {
		p.mu.Unlock()
		return nil, errors.New("daemon unreachable")
	}
	p.mu.Unlock()
	clientConn, serverConn := net.Pipe()
	p.mu.Lock()
	p.conns = append(p.conns, serverConn)
	p.mu.Unlock()
	go p.serve(serverConn)
	return clientConn, nil
}

func (p *exitGateControlPlane) dialIPC() (*ipc.Client, error) {
	conn, err := p.dialConn()
	if err != nil {
		return nil, err
	}
	return ipc.NewClient(conn), nil
}

func (p *exitGateControlPlane) serve(conn net.Conn) {
	defer conn.Close()
	for {
		frame, err := ipc.ReadFrame(conn)
		if err != nil {
			return
		}
		switch frame.Type {
		case ipc.TypeHello:
			_ = ipc.WriteFrame(conn, ipc.Frame{
				Type:    ipc.TypeWelcome,
				Payload: p.encode(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1}),
			})
		case ipc.TypeList:
			_ = ipc.WriteFrame(conn, ipc.Frame{Type: ipc.TypeList, Payload: []byte("[]")})
		case ipc.TypeRPC:
			var head struct {
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(frame.Payload, &head); err != nil {
				return
			}
			if head.Method == "events.subscribe" {
				p.mu.Lock()
				p.subscribes = append(p.subscribes, head.Params)
				p.eventsConns = append(p.eventsConns, conn)
				result := map[string]any{"instance_id": p.instance, "head_seq": 0}
				if p.resyncOnReconnect {
					result["resync_required"] = true
					result["resync_reason"] = p.resyncReason
				} else {
					result["events"] = []any{}
				}
				p.mu.Unlock()
				_ = ipc.WriteFrame(conn, ipc.Frame{
					Type:    ipc.TypeRPC,
					Payload: p.encode(map[string]any{"id": head.ID, "result": result}),
				})
				continue
			}
			ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
			_ = ipc.WriteFrame(conn, ipc.Frame{Type: ipc.TypeRPC, Payload: p.reg.Handle(ctx, frame.Payload)})
		}
	}
}

// crash drops every live event socket and keeps refusing new dials until
// recover is called. The next subscribe will answer with resync_required.
func (p *exitGateControlPlane) crash(instance, reason string) {
	p.mu.Lock()
	p.down = true
	p.instance = instance
	p.resyncReason = reason
	p.resyncOnReconnect = true
	conns := p.eventsConns
	p.eventsConns = nil
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (p *exitGateControlPlane) recover() {
	p.mu.Lock()
	p.down = false
	p.mu.Unlock()
}

// pushEvent writes one live event frame to every subscribed event socket.
func (p *exitGateControlPlane) pushEvent(ev protocol.Event) {
	p.mu.Lock()
	conns := append([]net.Conn(nil), p.eventsConns...)
	p.mu.Unlock()
	raw := p.encode(ev)
	for _, c := range conns {
		_ = ipc.WriteFrame(c, ipc.Frame{Type: ipc.TypeRPC, Payload: raw})
	}
}

func (p *exitGateControlPlane) subscribeSnapshots() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]map[string]any, len(p.subscribes))
	copy(out, p.subscribes)
	return out
}

func (p *exitGateControlPlane) closeAll() {
	p.mu.Lock()
	conns := append([]net.Conn(nil), p.conns...)
	p.conns = nil
	p.eventsConns = nil
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func channelNames(list []channels.Channel) []string {
	out := make([]string, 0, len(list))
	for _, ch := range list {
		out = append(out, ch.Name)
	}
	return out
}

func messageTexts(msgs []channels.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Text)
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// TestPhase1ExitGateResyncRecoversChannelView proves the desktop window
// recovers its channel view after instance_changed and buffer_overflow resyncs
// without reading or writing a local channels database.
func TestPhase1ExitGateResyncRecoversChannelView(tst *testing.T) {
	settingsTestHome(tst)
	tst.Setenv("CODEBAY_DATA_DIR", tst.TempDir())
	d := testDaemonForDataDir(paths.DataDir())

	cp := &exitGateControlPlane{t: tst, reg: d.reg, instance: "inst-gen-1"}
	svc, err := channelsapi.New(channelsapi.Options{
		DBPath: filepath.Join(tst.TempDir(), "daemon-channels.sqlite"),
		Driver: &stubChannelDriver{},
	})
	if err != nil {
		tst.Fatalf("start channels daemon: %v", err)
	}
	tst.Cleanup(func() {
		cp.closeAll()
		svc.Close()
	})
	svc.Register(d.reg)
	d.reg.RegisterWithMeta(protocol.MethodCronList, rpc.LocalOnlyMeta(false, true), func(context.Context, json.RawMessage) (any, error) {
		return map[string]any{"jobs": []any{}}, nil
	})
	d.reg.RegisterWithMeta("describe", rpc.PublicMeta(true), func(context.Context, json.RawMessage) (any, error) {
		return protocol.DescribeResult{
			Protocol:        uint8(ipc.ProtocolVersion),
			ProtocolVersion: 2,
			SchemaVersion:   "2",
			InstanceID:      cp.currentInstance(),
			Capabilities:    []string{"rpc", "events"},
			Methods:         d.reg.Methods(),
			Events:          []string{},
			Version:         "2.6.55",
			Build:           "test",
		}, nil
	})

	ctx := context.Background()
	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo-project", Name: "初始群聊"})
	if err != nil {
		tst.Fatalf("seed channel: %v", err)
	}
	mainTop, ok := ch.MainTopic()
	if !ok {
		tst.Fatalf("seeded channel has no main topic: %+v", ch.Topics)
	}
	mainID := mainTop.ID
	if _, err := svc.Hub().SendUserMessage(ctx, ch.ID, mainID, "hello one"); err != nil {
		tst.Fatalf("seed message: %v", err)
	}

	state := New()
	state.daemonProbeHook = func(string) daemonProbe { return daemonProbe{running: true, acp: true} }
	state.daemonStartHook = func(string) error { return nil }
	state.daemonDialHook = func(ctx context.Context, _ string) (*daemonClient, error) {
		conn, err := cp.dialConn()
		if err != nil {
			return nil, err
		}
		return newDaemonClient(ctx, conn)
	}
	state.agentDialHook = func(_ string, onEvent func(protocol.Event)) (*agentClient, error) {
		c, err := client.DialControlWith(cp.dialIPC, onEvent, client.WithBackoff(25*time.Millisecond, 80*time.Millisecond))
		if err != nil {
			return nil, err
		}
		return &agentClient{ControlClient: c}, nil
	}
	state.daemonState().probeFn = func(context.Context) daemonSnapshot {
		return daemonSnapshot{Probed: true, Running: true, Socket: state.socket()}
	}

	tt := ui.NewTester(state.View, 1280, 860)
	tt.Frame()
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false
	tt.Frame()
	state.useDaemon()
	tst.Cleanup(func() {
		state.runs.CloseAll()
		if state.agentRPC != nil {
			state.agentRPC.Close()
		}
		if state.daemon != nil {
			state.daemon.closeAll()
		}
	})

	waitAppFrames(tst, tt, func() bool {
		return state.channels != nil && len(state.channels.list) == 1 &&
			containsString(channelNames(state.channels.list), "初始群聊") &&
			containsString(messageTexts(state.channels.messages[mainID]), "hello one")
	}, "initial channel view loaded over daemon RPC", 8*time.Second)
	if !tt.HasText("hello one") {
		tst.Fatalf("initial frame missing channel message; texts=%v", tt.Texts())
	}
	if _, statErr := os.Stat(paths.ChannelsDB()); !errors.Is(statErr, os.ErrNotExist) {
		tst.Fatalf("desktop wrote a local channels database: stat err=%v", statErr)
	}

	// While the app is running, the daemon restarts: it now owns a new channel,
	// a second message, and a paused main topic. Dropping the event connection
	// must show the offline diagnostics first, and the reconnect resync must
	// repaint all of that state over RPC.
	if _, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo-project", Name: "重启后群聊"}); err != nil {
		tst.Fatalf("seed post-restart channel: %v", err)
	}
	if _, err := svc.Hub().SendUserMessage(ctx, ch.ID, mainID, "hello two"); err != nil {
		tst.Fatalf("seed second message: %v", err)
	}
	svc.Hub().SetTopicPaused(ch.ID, mainID, true)

	// Mirror a pending approval card before the restart. The resync snapshot
	// carries no NeedsInput member for it, so recovery must drop the zombie card
	// instead of leaving it on screen forever.
	approvalKey := channels.SessionKey(ch.ID, mainID, "stale-member")
	cp.pushEvent(protocol.Event{
		Type: protocol.EventChannelApproval,
		Payload: cp.encode(acpservice.RequestEvent{
			ID:             approvalKey,
			ChannelAttempt: "stale-turn",
			RequestID:      77,
			Request:        acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "stale approval"}},
		}),
	})
	waitAppFrames(tst, tt, func() bool {
		return len(state.channelPendingApprovals()) == 1
	}, "pending approval mirrored before daemon resync", 5*time.Second)

	cp.crash("inst-gen-2", "instance_changed")
	offlineText := t("无法连接本地 Daemon", "Local daemon unavailable")
	waitAppFrames(tst, tt, func() bool {
		return state.daemonUnavailable && strings.Contains(strings.Join(tt.Texts(), "\n"), offlineText)
	}, "offline diagnostics after instance_changed", 5*time.Second)
	// Keep failing dials for a few frames so the offline state is observable,
	// then let the client reconnect.
	time.Sleep(60 * time.Millisecond)
	cp.recover()
	waitAppFrames(tst, tt, func() bool {
		return !state.daemonUnavailable && state.channels != nil &&
			containsString(channelNames(state.channels.list), "重启后群聊") &&
			containsString(messageTexts(state.channels.messages[mainID]), "hello two") &&
			state.channelTopicPaused(mainID)
	}, "channel view recovered after instance_changed resync", 8*time.Second)
	if pending := state.channelPendingApprovals(); len(pending) != 0 {
		tst.Fatalf("zombie approval card survived daemon resync: %+v", pending)
	}
	state.stateMu.Lock()
	staleSession := state.channels.sessions[approvalKey]
	staleAttempt := ""
	if staleSession != nil {
		staleAttempt = staleSession.attempt
	}
	state.stateMu.Unlock()
	if staleAttempt != "" {
		tst.Fatalf("stale session attempt survived resync: %q", staleAttempt)
	}
	if state.channelRunningCount() != 0 {
		tst.Fatalf("unexpected running count after recovery: %d", state.channelRunningCount())
	}
	subs := cp.subscribeSnapshots()
	if len(subs) < 2 {
		tst.Fatalf("expected a reconnect subscribe, got %d", len(subs))
	}
	if _, ok := subs[0]["instance_id"]; ok {
		tst.Fatalf("initial subscribe must not carry an instance id: %v", subs[0])
	}
	if got := subs[len(subs)-1]["instance_id"]; got != "inst-gen-1" {
		tst.Fatalf("reconnect subscribe instance_id = %v, want inst-gen-1 (resume cursor)", got)
	}

	// A buffer overflow follows the same recovery contract. The subscribe cursor
	// now points at the instance announced by the first resync.
	if _, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo-project", Name: "溢出后群聊"}); err != nil {
		tst.Fatalf("seed overflow channel: %v", err)
	}
	if _, err := svc.Hub().SendUserMessage(ctx, ch.ID, mainID, "hello three"); err != nil {
		tst.Fatalf("seed third message: %v", err)
	}
	cp.crash("inst-gen-3", "buffer_overflow")
	waitAppFrames(tst, tt, func() bool {
		return state.daemonUnavailable && strings.Contains(strings.Join(tt.Texts(), "\n"), offlineText)
	}, "offline diagnostics after buffer_overflow", 5*time.Second)
	time.Sleep(60 * time.Millisecond)
	cp.recover()
	waitAppFrames(tst, tt, func() bool {
		return !state.daemonUnavailable && state.channels != nil &&
			len(state.channels.list) == 3 &&
			containsString(channelNames(state.channels.list), "溢出后群聊") &&
			containsString(messageTexts(state.channels.messages[mainID]), "hello three")
	}, "channel view recovered after buffer_overflow resync", 8*time.Second)
	subs = cp.subscribeSnapshots()
	if got := subs[len(subs)-1]["instance_id"]; got != "inst-gen-2" {
		tst.Fatalf("second reconnect subscribe instance_id = %v, want inst-gen-2", got)
	}
	if _, statErr := os.Stat(paths.ChannelsDB()); !errors.Is(statErr, os.ErrNotExist) {
		tst.Fatalf("resync recovery wrote a local channels database: stat err=%v", statErr)
	}
}

// TestPhase1ExitGateMemberProfileWritesStayOnDaemonRPC proves member and
// profile mutations run through daemon RPCs and keep the postmortem-025
// invariants: immutable handles, copy decoupling, override recomputation, and
// profile-sync cascading.
func TestPhase1ExitGateMemberProfileWritesStayOnDaemonRPC(tst *testing.T) {
	h := newChannelsDaemon(tst)
	a, svc := h.app, h.svc
	ctx := context.Background()
	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo-project", Name: "成员群"})
	if err != nil {
		tst.Fatalf("seed channel: %v", err)
	}
	other, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo-project", Name: "复制目标群"})
	if err != nil {
		tst.Fatalf("seed target channel: %v", err)
	}

	created, err := a.channelAddMember(channels.Member{
		ChannelID: ch.ID, DisplayName: "Dev", AgentKind: "codex",
		WorkDir: tst.TempDir(), Enabled: true, SkillMode: channels.SkillOff,
	})
	if err != nil {
		tst.Fatalf("channelAddMember: %v", err)
	}
	if created.ID == "" || created.Handle == "" {
		tst.Fatalf("created member missing id/handle: %+v", created)
	}
	if got := h.count(protocol.MethodChannelsMemberAdd); got == 0 {
		tst.Fatalf("member add did not go through daemon RPC: %+v", h.callCounts())
	}

	// Handles are immutable: the daemon rejects a rename and the stored handle
	// stays intact.
	renamed := created
	renamed.Handle = "changed-handle"
	if _, _, err := a.channelUpdateMember(renamed); err == nil {
		tst.Fatal("renaming a member handle must be rejected")
	}
	stored, err := svc.Store().GetMember(created.ID)
	if err != nil {
		tst.Fatalf("reload member: %v", err)
	}
	if stored.Handle != created.Handle {
		tst.Fatalf("stored handle changed to %q, want %q", stored.Handle, created.Handle)
	}

	prof, promoted, err := a.channelPromoteMemberToProfile(created.ID, "DevProfile")
	if err != nil {
		tst.Fatalf("channelPromoteMemberToProfile: %v", err)
	}
	if promoted.ProfileID != prof.ID || promoted.ProfileOverrides["compact_percent"] {
		tst.Fatalf("promoted member = %+v, want profile %q without a compact override", promoted, prof.ID)
	}
	if got := h.count(protocol.MethodChannelsProfilesPromote); got == 0 {
		tst.Fatalf("profile promote did not go through daemon RPC: %+v", h.callCounts())
	}

	// A per-member preference diverges from the profile and is recorded as an
	// override instead of mutating the shared profile.
	beforeOverride := h.count(protocol.MethodChannelsMemberUpdate)
	a.channelSetMemberCompactPercent(ch.ID, promoted, 70)
	if a.err != "" {
		tst.Fatalf("channelSetMemberCompactPercent: %s", a.err)
	}
	if got := h.count(protocol.MethodChannelsMemberUpdate); got <= beforeOverride {
		tst.Fatalf("member override did not go through daemon RPC: %+v", h.callCounts())
	}
	overridden, err := svc.Store().GetMember(created.ID)
	if err != nil {
		tst.Fatalf("reload overridden member: %v", err)
	}
	if overridden.CompactPercent != 70 || !overridden.ProfileOverrides["compact_percent"] {
		tst.Fatalf("override not persisted/recomputed: compact=%d overrides=%+v", overridden.CompactPercent, overridden.ProfileOverrides)
	}

	// Saving the profile syncs non-overridden fields; the member's local
	// override survives that sync.
	prof.Role = "Lead"
	prof.RoleKind = "design"
	prof, err = a.channelSaveProfile(prof)
	if err != nil {
		tst.Fatalf("channelSaveProfile: %v", err)
	}
	if got := h.count(protocol.MethodChannelsProfilesSave); got == 0 {
		tst.Fatalf("profile save did not go through daemon RPC: %+v", h.callCounts())
	}
	synced, err := svc.Store().GetMember(created.ID)
	if err != nil {
		tst.Fatalf("reload synced member: %v", err)
	}
	if synced.Role != "Lead" || synced.CompactPercent != 70 || !synced.ProfileOverrides["compact_percent"] {
		tst.Fatalf("profile update sync broke local override: role=%q compact=%d overrides=%+v", synced.Role, synced.CompactPercent, synced.ProfileOverrides)
	}

	// Explicitly syncing to linked members forces the profile values through and
	// drops the local override.
	prof.Role = "Lead2"
	prof.CompactPercent = 25
	prof, count, err := a.channelSyncProfileToLinked(prof)
	if err != nil || count != 1 {
		tst.Fatalf("channelSyncProfileToLinked: count=%d err=%v", count, err)
	}
	if got := h.count(protocol.MethodChannelsProfilesSync); got == 0 {
		tst.Fatalf("profile sync did not go through daemon RPC: %+v", h.callCounts())
	}
	forced, err := svc.Store().GetMember(created.ID)
	if err != nil {
		tst.Fatalf("reload forced member: %v", err)
	}
	if forced.Role != "Lead2" || forced.CompactPercent != 25 || len(forced.ProfileOverrides) != 0 {
		tst.Fatalf("profile sync did not overwrite member: role=%q compact=%d overrides=%+v", forced.Role, forced.CompactPercent, forced.ProfileOverrides)
	}

	// Copying a member to another channel is decoupled: no profile link, no
	// overrides, no session, and a fresh handle.
	clone, err := a.copyMemberToChannel(forced, other.ID)
	if err != nil {
		tst.Fatalf("copyMemberToChannel: %v", err)
	}
	if clone.ID == "" || clone.ID == forced.ID || clone.ChannelID != other.ID {
		tst.Fatalf("copy returned wrong identity: %+v", clone)
	}
	if clone.ProfileID != "" || len(clone.ProfileOverrides) != 0 || clone.SessionID != "" || clone.Handle == "" {
		tst.Fatalf("copy is not decoupled: %+v", clone)
	}
	if clone.Handle == forced.Handle {
		tst.Fatalf("copy reused the source handle %q", clone.Handle)
	}
	if got := h.count(protocol.MethodChannelsMemberAdd); got < 2 {
		tst.Fatalf("copy did not go through daemon RPC: %+v", h.callCounts())
	}
	if _, err := a.channelOpenDMByProfile(prof); err != nil {
		tst.Fatalf("channelOpenDMByProfile: %v", err)
	}
	if got := h.count(protocol.MethodChannelsOpenDM); got == 0 {
		tst.Fatalf("open DM did not go through daemon RPC: %+v", h.callCounts())
	}
	_ = ctx
}
