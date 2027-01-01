package mesh

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/relay"
	"github.com/gorilla/websocket"
)

func meshTestAddresses(t *testing.T, n int) []string {
	t.Helper()
	out := []string{}
	for range n {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, l.Addr().String())
		l.Close()
	}
	return out
}
func meshTestStore(t *testing.T) *channels.Store {
	t.Helper()
	s, err := channels.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func meshTestWait(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("mesh convergence timed out")
		}
		time.Sleep(30 * time.Millisecond)
	}
}
func meshTestRelay(t *testing.T) Relay {
	t.Helper()
	srv := httptest.NewTLSServer(relay.NewServer("integration-test"))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return Relay{URL: srv.URL, Key: "integration-test", Dialer: &websocket.Dialer{TLSClientConfig: &tls.Config{RootCAs: roots}, HandshakeTimeout: 2 * time.Second}}
}
func TestMeshThreeNodesDesktopOffline(t *testing.T) {
	for _, kind := range []string{"direct", "relay", "mixed_tls_failure"} {
		t.Run(kind, func(t *testing.T) {
			addresses := meshTestAddresses(t, 3)
			cfg, err := Provision(addresses)
			if err != nil {
				t.Fatal(err)
			}
			var r Relay
			if kind != "direct" {
				r = meshTestRelay(t)
			}
			for i := range cfg {
				cfg[i].Managed = true
				peers := map[int]Peer{}
				for slot, peer := range cfg[i].Peers {
					if kind == "relay" {
						peer.Address = ""
					}
					peers[slot] = peer
				}
				cfg[i].Peers = peers
			}
			if kind == "mixed_tls_failure" {
				// Node B can reach the configured TCP endpoint for C, but the
				// certificate is not C's identity. It must fall back to Relay.
				fake := httptest.NewTLSServer(nil)
				t.Cleanup(fake.Close)
				p := cfg[1].Peers[3]
				p.Address = fake.Listener.Addr().String()
				cfg[1].Peers[3] = p
			}
			a, b, c := meshTestStore(t), meshTestStore(t), meshTestStore(t)
			start := func(i int, store *channels.Store) *Network {
				n, err := StartWithRelay(cfg[i], store, nil, r)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(n.Close)
				return n
			}
			mac := start(0, a)
			nb := start(1, b)
			start(2, c)
			ch, err := a.CreateChannel(channels.Channel{Name: "group", ProjectKey: "backend/api"})
			if err != nil {
				t.Fatal(err)
			}
			meshTestWait(t, func() bool { _, e1 := b.GetChannel(ch.ID); _, e2 := c.GetChannel(ch.ID); return e1 == nil && e2 == nil })
			mac.Close()
			// C writes after desktop shutdown, exercising B's incoming route.
			msg, err := c.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "from C while desktop off"})
			if err != nil {
				t.Fatal(err)
			}
			meshTestWait(t, func() bool { m, e := b.GetMessage(msg.ID); return e == nil && m.Text == msg.Text })
			reply, err := b.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "B reply"})
			if err != nil {
				t.Fatal(err)
			}
			meshTestWait(t, func() bool { m, e := c.GetMessage(reply.ID); return e == nil && m.Text == reply.Text })
			progress, err := nb.Store.Progress()
			if err != nil {
				t.Fatal(err)
			}
			meshTestWait(t, func() bool { _, copies := nb.Health(progress); return copies >= 2 })
			start(0, a)
			meshTestWait(t, func() bool { _, err := a.GetMessage(reply.ID); return err == nil })
		})
	}
}

func TestMeshSignedRetirementProofAndDataIsolation(t *testing.T) {
	for _, transport := range []string{"direct", "relay"} {
		t.Run(transport, func(t *testing.T) {
			address := meshTestAddresses(t, 3)
			cfg, err := Provision(address)
			if err != nil {
				t.Fatal(err)
			}
			var r Relay
			if transport == "relay" {
				r = meshTestRelay(t)
				for slot, p := range cfg[0].Peers {
					p.Address = ""
					cfg[0].Peers[slot] = p
				}
			}
			initial := &protocol.MeshRoster{Workspace: cfg[0].Workspace, Version: 1, Peers: cfg[0].Peers}
			if err = cfg[0].SignRoster(initial); err != nil {
				t.Fatal(err)
			}
			next := &protocol.MeshRoster{Workspace: initial.Workspace, Version: 2, Peers: map[int]Peer{1: initial.Peers[1], 2: initial.Peers[2]}, Revoked: map[int]string{3: initial.Peers[3].Certificate}}
			if err = cfg[0].SignRoster(next); err != nil {
				t.Fatal(err)
			}
			tampered := *next
			tampered.Version++
			if VerifyRoster(&tampered, next.Workspace, next.Peers[1].Certificate) == nil {
				t.Fatal("unsigned version accepted")
			}
			b, c := meshTestStore(t), meshTestStore(t)
			cfg[1].Managed = true
			cfg[1].Roster = next
			cfg[1].Peers = next.Peers
			cfg[2].Managed = true
			cfg[2].Roster = initial
			cfg[2].Peers = initial.Peers
			nb, err := StartWithRelay(cfg[1], b, nil, r)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(nb.Close)
			ch, err := b.CreateChannel(channels.Channel{Name: "private after revoke", ProjectKey: "backend/api"})
			if err != nil {
				t.Fatal(err)
			}
			updates := make(chan *protocol.MeshRoster, 8)
			nc, err := StartManaged(cfg[2], c, nil, r, func(r *protocol.MeshRoster) {
				select {
				case updates <- r:
				default:
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(nc.Close)
			select {
			case proof := <-updates:
				if proof.Version != 2 || VerifyRoster(proof, initial.Workspace, initial.Peers[1].Certificate) != nil {
					t.Fatal("invalid revocation proof")
				}
			case <-time.After(12 * time.Second):
				t.Fatal("retired peer did not receive retirement proof without desktop")
			}
			if _, err = c.GetChannel(ch.ID); err == nil {
				t.Fatal("retired peer read new history")
			}
		})
	}
}
