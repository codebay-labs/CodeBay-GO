package app

import (
	"context"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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
			a := New()
			h := mountChannelsDaemon(t, a, nil)
			svc, store := h.svc, h.store
			bridge := &deletionBridge{closed: make(chan string, 2)}
			svc.SetRemoteBridge(bridge)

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
			if _, err := h.hub.SendUserMessage(context.Background(), c.ID, top.ID, "@dev edit"); err != nil {
				t.Fatal(err)
			}
			h.settle()
			req := bridge.turn
			active := func() bool { return h.hub.IsActiveAttempt(req.SessionKey, req.Attempt) }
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
			h.settle()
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
	h := newChannelsDaemon(t)
	a, svc := h.app, h.svc

	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "daemon-group"})
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	mem, err := a.channelAddMember(channels.Member{
		ChannelID: ch.ID, DisplayName: "Dev", AgentKind: "codex", WorkDir: workDir, Avatar: "portrait:2", Enabled: true,
		SkillMode: channels.SkillOff,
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
		if h.count(want) == 0 {
			t.Errorf("expected RPC %s to be called, calls=%+v", want, h.callCounts())
		}
	}
}
