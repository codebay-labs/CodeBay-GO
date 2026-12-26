package app

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/ipc"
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
			a.agentRPC = &agentClient{call: ipc.NewClient(client)}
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
