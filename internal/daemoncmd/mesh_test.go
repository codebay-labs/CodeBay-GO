package daemoncmd

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/mesh"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestMeshAutoJoinThroughHostRouter(t *testing.T) {
	remote := newMetaTestHandler(t)
	env := newHostsE2EEnv(t)
	desktop := env.h
	for _, h := range []*handler{desktop, remote} {
		h.pairing = newPairingController(pairingDeps{enabled: h == desktop, backend: h.mobileBackend(), sessionFile: filepath.Join(t.TempDir(), "phone.json"), listen: func(string, string) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }, lanAddrs: func() []string { return []string{"192.168.1.30"} }})
		t.Cleanup(func() { h.mesh.close(); h.pairing.Shutdown(); h.channels.Close() })
	}
	desktop.mesh.desktop = true
	env.fake.meshPeer = remote
	env.setMachineHosts(t, "dev-server")
	mustCallTestRPC(t, desktop, localRPCContext(), protocol.MethodHostsConnect, map[string]any{"host": "dev-server"}, nil)
	desktop.mesh.reconcile(context.Background())
	if remote.mesh.current.Load() != nil {
		t.Fatal("legacy machine autojoined")
	}
	ch, err := desktop.channels.Store().CreateChannel(channels.Channel{Name: "group", ProjectKey: "backend/api"})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := desktop.channels.Store().AppendMessage(channels.Message{ChannelID: ch.ID, Text: strings.Repeat("a", 600<<10), SenderType: channels.SenderUser})
	if err != nil {
		t.Fatal(err)
	}
	p, err := chatbridge.NewPairing(chatbridge.PairingConfig{Standalone: true, SessionFile: desktop.pairing.sessionFile})
	if err != nil {
		t.Fatal(err)
	}
	token, err := p.IssueSession("phone")
	if err != nil {
		t.Fatal(err)
	}
	mustCallTestRPC(t, desktop, localRPCContext(), protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{protocol.SettingMeshHosts: []string{"dev-server"}}}, nil)
	for range 5 {
		desktop.mesh.reconcile(context.Background())
	}
	cfg := desktop.mesh.snapshot()
	other := remote.mesh.snapshot()
	if cfg == nil || other == nil || other.PrivateKey == cfg.PrivateKey || cfg.Workspace != other.Workspace || other.Node != 2 {
		state, _ := desktop.mesh.states.Load("dev-server")
		t.Fatalf("node identity not enrolled: %v", state)
	}
	if got, err := remote.channels.Store().GetMessage(msg.ID); err != nil || got.Text != msg.Text {
		t.Fatalf("incomplete message: %v", err)
	}
	var topology protocol.MeshTopology
	mustCallTestRPC(t, desktop, localRPCContext(), protocol.MethodMeshTopology, map[string]any{}, &topology)
	if !topology.Active || topology.LocalSlot != 1 || len(topology.Nodes) != 2 || topology.Nodes[1].Host != "dev-server" || topology.Nodes[1].Slot != 2 || topology.Nodes[1].ObservedRoute != "" {
		t.Fatalf("invalid topology for SSH-only fixture: %+v", topology)
	}
	if topology.Nodes[1].RelayConfigured || topology.Nodes[1].DirectConfigured {
		t.Fatal("topology fabricated autonomous paths in an SSH-only fixture")
	}
	status, err := desktop.mesh.mobile(ch.ID)
	if err != nil || len(status.Directory["2"].LAN) == 0 {
		t.Fatalf("missing phone route: %v", err)
	}
	digest := sha256.Sum256([]byte(token))
	mac := hmac.New(sha256.New, digest[:])
	fmt.Fprintf(mac, "codebay-mesh-v1/%s/2", cfg.Workspace)
	delegated := hex.EncodeToString(mac.Sum(nil))
	if _, ok, _ := remote.pairing.pairing.AuthenticateDevice(token); ok {
		t.Fatal("desktop token accepted on peer")
	}
	if _, ok, _ := remote.pairing.pairing.AuthenticateDevice(delegated); !ok {
		t.Fatal("delegated phone not authorized")
	}
	remote.pairing.Shutdown()
	remote.pairing = newPairingController(pairingDeps{enabled: true, sessionFile: remote.pairing.sessionFile, backend: remote.mobileBackend(), listen: func(string, string) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }, lanAddrs: func() []string { return []string{"192.168.1.30"} }})
	remote.pairing.Resume()
	if remote.pairing.pairing == nil {
		t.Fatal("missing pairing after restart")
	}
	if _, ok, _ := remote.pairing.pairing.AuthenticateDevice(delegated); !ok {
		t.Fatal("server restart invalidated the saved grant")
	}
	if _, err := desktop.pairing.pairing.UnpairDevice(p.Snapshot().Devices[0].ID); err != nil {
		t.Fatal(err)
	}
	desktop.mesh.reconcile(context.Background())
	if _, ok, _ := remote.pairing.pairing.AuthenticateDevice(delegated); ok {
		t.Fatal("revoked phone remains authorized")
	}

	mustCallTestRPC(t, desktop, localRPCContext(), protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{protocol.SettingMeshHosts: []string{}}}, nil)
	desktop.mesh.reconcile(context.Background())
	if remote.pairing.available() || len(desktop.mesh.snapshot().Peers) != 1 {
		t.Fatal("membership still active after removal")
	}
	mustCallTestRPC(t, desktop, localRPCContext(), protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{protocol.SettingMeshHosts: []string{"dev-server"}}}, nil)
	desktop.mesh.reconcile(context.Background())
	if !remote.pairing.available() || desktop.mesh.snapshot().Hosts["dev-server"] != 2 {
		t.Fatal("rejoin lost the original identity")
	}
}

func TestMeshManagedSSHBoundedExistingWorkspaceJoin(t *testing.T) {
	remote := newMetaTestHandler(t)
	env := newHostsE2EEnv(t)
	desktop := env.h
	for _, h := range []*handler{desktop, remote} {
		h.pairing = newPairingController(pairingDeps{enabled: h == desktop, backend: h.mobileBackend(), sessionFile: filepath.Join(t.TempDir(), "phone.json"), listen: func(string, string) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }, lanAddrs: func() []string { return []string{"192.168.1.30"} }})
		t.Cleanup(func() { h.mesh.close(); h.pairing.Shutdown(); h.channels.Close() })
	}
	desktop.mesh.desktop = true
	env.fake.meshPeer = remote
	env.setMachineHosts(t, "dev-server")
	mustCallTestRPC(t, desktop, localRPCContext(), protocol.MethodHostsConnect, map[string]any{"host": "dev-server"}, nil)
	s := desktop.channels.Store()
	ch, err := s.CreateChannel(channels.Channel{Name: "existing full", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "old historical payload", CreatedAt: time.Now().AddDate(0, 0, -30)})
	if err != nil {
		t.Fatal(err)
	}
	noise := make([]byte, 850<<10)
	_, _ = rand.New(rand.NewSource(42)).Read(noise)
	recent, err := s.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: strings.Repeat("compressible snapshot prefix", 16<<10) + base64.StdEncoding.EncodeToString(noise)})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := mesh.Identity("", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg.LastSlot = 1
	cfg.Hosts = map[string]int{}
	if _, err = s.EnableMeshWithHistory(cfg.Workspace, 1, 365); err != nil {
		t.Fatal(err)
	}
	if err = desktop.mesh.save(cfg); err != nil {
		t.Fatal(err)
	}
	mustCallTestRPC(t, desktop, localRPCContext(), protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{protocol.SettingMeshHosts: []string{"dev-server"}}}, nil)
	for range 8 {
		desktop.mesh.reconcile(context.Background())
	}
	n := remote.mesh.current.Load()
	if n == nil {
		t.Fatal("no managed remote")
	}
	cutoff, err := n.Store.HistoryCutoff()
	if err != nil || cutoff == 0 {
		t.Fatal("managed SSH did not apply snapshot", cutoff, err)
	}
	if ready, err := n.Store.Ready(); err != nil || !ready {
		t.Fatal(ready, err)
	}
	if _, err = remote.channels.Store().GetMessage(old.ID); err == nil {
		t.Fatal("old body transferred")
	}
	if got, err := remote.channels.Store().GetMessage(recent.ID); err != nil || got.Text != recent.Text {
		t.Fatal("recent body missing", err)
	}
	if _, err = s.GetMessage(old.ID); err != nil {
		t.Fatal("source old row lost", err)
	}
	env.fake.mu.Lock()
	fragments := 0
	compressed := 0
	for _, call := range env.fake.calls {
		if call.Method == protocol.MethodMeshExchange {
			var q protocol.MeshExchange
			if json.Unmarshal(call.Params, &q) == nil && q.Snapshot {
				fragments++
				if q.AcceptGzip && q.Encoding == "gzip" {
					compressed++
				}
			}
		}
	}
	env.fake.mu.Unlock()
	if fragments < 2 || compressed != fragments {
		t.Fatalf("snapshot not sent via actual compressed chunked hostrouter RPC: %d/%d", compressed, fragments)
	}
	thread, err := s.FindOrCreateMessageThread(ch.ID, old)
	if err != nil {
		t.Fatal(err)
	}
	for range 8 {
		desktop.mesh.reconcile(context.Background())
	}
	if _, err = remote.channels.Store().GetMessage(old.ID); err != nil {
		t.Fatal("managed old dependency absent", err)
	}
	if _, err = remote.channels.Store().GetTopic(thread.ID); err != nil {
		t.Fatal(err)
	}
}
