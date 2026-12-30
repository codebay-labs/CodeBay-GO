package app

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

type deletionBridge struct {
	channelsapi.RemoteBridge
	turn   channels.TurnRequest
	closed chan string
}

func (b *deletionBridge) SendTurn(_ context.Context, req channels.TurnRequest) error {
	b.turn = req
	return nil
}
func (b *deletionBridge) CloseMember(remote, key string) { b.closed <- remote + ":" + key }

func TestChannelDaemonDeleteStopsTurns(t *testing.T) {
	for _, target := range []string{"member", "topic", "channel", "disconnected"} {
		t.Run(target, func(t *testing.T) {
			settingsTestHome(t)
			db := filepath.Join(t.TempDir(), "channels.sqlite")
			svc, err := channelsapi.New(channelsapi.Options{DBPath: db})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			bridge := &deletionBridge{closed: make(chan string, 2)}
			svc.SetRemoteBridge(bridge)
			a := New()
			a.initChannelsAt(db)
			defer a.closeChannels()
			a.channels.daemonBacked = true
			registry := rpc.NewRegistry()
			svc.Register(registry)
			client, server := net.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				for {
					f, err := ipc.ReadFrame(server)
					if err != nil {
						return
					}
					if err := ipc.WriteFrame(server, ipc.Frame{Type: ipc.TypeRPC, Payload: registry.Handle(context.Background(), f.Payload)}); err != nil {
						return
					}
				}
			}()
			defer func() { client.Close(); <-done }()
			a.agentRPC = newAgentClientForTest(ipc.NewClient(client))
			store := svc.Store()
			c, err := store.CreateChannel(channels.Channel{ProjectKey: "p", Name: "test"})
			if err != nil {
				t.Fatal(err)
			}
			m, err := store.AddMember(channels.Member{ChannelID: c.ID, Handle: "dev", AgentKind: "codex", Remote: "host", WorkDir: "/repo", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			top, err := store.CreateTopic(channels.Topic{ChannelID: c.ID, Title: "test"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Hub().SendUserMessage(context.Background(), c.ID, top.ID, "@dev edit"); err != nil {
				t.Fatal(err)
			}
			req := bridge.turn
			active := func() bool { return svc.Hub().IsActiveAttempt(req.SessionKey, req.Attempt) }
			if !active() {
				t.Fatal("missing active attempt")
			}
			switch target {
			case "member":
				// The UI may have already persisted a new host for the next turn.
				moved := m
				moved.Remote = "other-host"
				if _, _, err := store.UpdateMember(moved); err != nil {
					t.Fatal(err)
				}
				a.deleteChannelMember(c.ID, m.ID)
				_, err = store.GetMember(m.ID)
			case "topic":
				a.deleteTopic(top.ID)
				_, err = store.GetTopic(top.ID)
			case "channel":
				a.deleteChannel(c.ID)
				_, err = store.GetChannel(c.ID)
			case "disconnected":
				a.agentRPC = nil
				a.deleteChannel(c.ID)
				if _, err := store.GetChannel(c.ID); err != nil || a.err == "" {
					t.Fatal("must not delete behind the daemon's back")
				}
				return
			}
			if err != channels.ErrNotFound || active() {
				t.Fatalf("deletion err=%v active=%t app err=%s", err, active(), a.err)
			}
			select {
			case key := <-bridge.closed:
				if key != m.Remote+":"+req.SessionKey {
					t.Fatal(key)
				}
			default:
				t.Fatal("remote session not closed")
			}
		})
	}
}

func TestDaemonBackedMemberAndProfileWritesUseRPC(t *testing.T) {
	settingsTestHome(t)
	db := filepath.Join(t.TempDir(), "channels.sqlite")
	svc, err := channelsapi.New(channelsapi.Options{DBPath: db})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	a := New()
	a.initChannelsAt(db)
	defer a.closeChannels()

	registry := rpc.NewRegistry()
	svc.Register(registry)
	var mu sync.Mutex
	seenMethods := map[string]int{}

	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		for {
			f, err := ipc.ReadFrame(server)
			if err != nil {
				return
			}
			var head struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(f.Payload, &head) == nil && head.Method != "" {
				mu.Lock()
				seenMethods[head.Method]++
				mu.Unlock()
			}
			if err := ipc.WriteFrame(server, ipc.Frame{Type: ipc.TypeRPC, Payload: registry.Handle(context.Background(), f.Payload)}); err != nil {
				return
			}
		}
	}()
	defer func() { client.Close(); <-done }()

	a.agentRPC = newAgentClientForTest(ipc.NewClient(client))
	a.channels.daemonBacked = true
	a.channels.daemonMethods = map[string]bool{
		protocol.MethodChannelsMemberAdd:         true,
		protocol.MethodChannelsMemberUpdate:      true,
		protocol.MethodChannelsMemberDelete:      true,
		protocol.MethodChannelsMemberSetEnabled:  true,
		protocol.MethodChannelsProfilesSave:      true,
		protocol.MethodChannelsProfilesDelete:    true,
		protocol.MethodChannelsProfilesSync:      true,
		protocol.MethodChannelsProfilesUnlinkAll: true,
		protocol.MethodChannelsProfilesPromote:   true,
		protocol.MethodChannelsProfilesDuplicate: true,
		protocol.MethodChannelsOpenDM:            true,
	}

	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "daemon-group"})
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	mem, err := a.channelAddMember(channels.Member{
		ChannelID: ch.ID, DisplayName: "Dev", AgentKind: "codex", WorkDir: workDir, Avatar: "portrait:2", Enabled: true,
	})
	if err != nil || mem.Avatar != "portrait:2" {
		t.Fatalf("channelAddMember via RPC failed: %+v err=%v", mem, err)
	}
	mem.DisplayName = "Dev2"
	mem, _, err = a.channelUpdateMember(mem)
	if err != nil || mem.DisplayName != "Dev2" || mem.Avatar != "portrait:2" {
		t.Fatalf("channelUpdateMember via RPC failed: %+v err=%v", mem, err)
	}
	if err := a.channelSetMemberEnabledWrite(ch.ID, mem.ID, false); err != nil {
		t.Fatal(err)
	}
	prof, promoted, err := a.channelPromoteMemberToProfile(mem.ID, "DevProf")
	if err != nil || promoted.ProfileID != prof.ID {
		t.Fatalf("channelPromoteMemberToProfile via RPC failed: %+v %+v err=%v", prof, promoted, err)
	}
	prof.Role = "updated role"
	prof, err = a.channelSaveProfile(prof)
	if err != nil || prof.Role != "updated role" {
		t.Fatalf("channelSaveProfile via RPC failed: %+v err=%v", prof, err)
	}
	if _, cnt, err := a.channelSyncProfileToLinked(prof); err != nil || cnt != 1 {
		t.Fatalf("channelSyncProfileToLinked via RPC failed: cnt=%d err=%v", cnt, err)
	}
	dup, err := a.channelDuplicateProfile(prof.ID)
	if err != nil || dup.ID == prof.ID {
		t.Fatalf("channelDuplicateProfile via RPC failed: %+v err=%v", dup, err)
	}
	if _, err := a.channelOpenDMByProfile(prof); err != nil {
		t.Fatalf("channelOpenDMByProfile via RPC failed: %v", err)
	}
	if cnt, err := a.channelUnlinkAllProfileMembers(prof.ID); err != nil || cnt != 2 {
		t.Fatalf("channelUnlinkAllProfileMembers via RPC failed: cnt=%d err=%v", cnt, err)
	}
	if err := a.channelDeleteProfile(dup.ID); err != nil {
		t.Fatalf("channelDeleteProfile via RPC failed: %v", err)
	}
	a.botDirRemoveFromGroup(mem.ID)
	if a.err != "" {
		t.Fatalf("botDirRemoveFromGroup via RPC failed: %s", a.err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{
		protocol.MethodChannelsMemberAdd,
		protocol.MethodChannelsMemberUpdate,
		protocol.MethodChannelsMemberDelete,
		protocol.MethodChannelsMemberSetEnabled,
		protocol.MethodChannelsProfilesSave,
		protocol.MethodChannelsProfilesDelete,
		protocol.MethodChannelsProfilesSync,
		protocol.MethodChannelsProfilesUnlinkAll,
		protocol.MethodChannelsProfilesPromote,
		protocol.MethodChannelsProfilesDuplicate,
		protocol.MethodChannelsOpenDM,
	} {
		if seenMethods[want] == 0 {
			t.Errorf("expected RPC %s to be called, saw=%+v", want, seenMethods)
		}
	}
}
