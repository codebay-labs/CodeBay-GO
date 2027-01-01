package mesh

import (
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/relay"
)

func TestMeshNetworkRecovery(t *testing.T) {
	var addrs []string
	for range 2 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addrs = append(addrs, l.Addr().String())
		l.Close()
	}
	cfg, err := Provision(addrs)
	if err != nil {
		t.Fatal(err)
	}
	open := func() *channels.Store {
		s, err := channels.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	a, b := open(), open()
	ch, err := a.CreateChannel(channels.Channel{Name: "group", ProjectKey: "backend/api"})
	if err != nil {
		t.Fatal(err)
	}
	start := func(index int, s *channels.Store) *Network {
		n, err := Start(cfg[index], s, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(n.Close)
		return n
	}
	wait := func(f func() bool) {
		deadline := time.Now().Add(6 * time.Second)
		for !f() {
			if time.Now().After(deadline) {
				t.Fatal("mesh sync timed out")
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	first := start(0, a)
	start(1, b)
	wait(func() bool { _, e := b.GetChannel(ch.ID); return e == nil })
	first.Close()
	msg, err := b.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "offline"})
	if err != nil {
		t.Fatal(err)
	}
	start(0, a)
	wait(func() bool { got, e := a.GetMessage(msg.ID); return e == nil && got.Text == msg.Text })
}

func TestMeshMembership(t *testing.T) {
	cfg, err := Provision([]string{"127.0.0.1:9201", "127.0.0.1:9202"})
	if err != nil {
		t.Fatal(err)
	}
	next, err := cfg[0].Extend([]string{"127.0.0.1:9203"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg[0].Peers) != 2 || next[0].Node != 3 || next[0].Workspace != cfg[0].Workspace || next[0].Peers[2] != cfg[1].Peers[2] || next[0].PrivateKey == cfg[0].PrivateKey {
		t.Fatal("membership changed existing identities")
	}
	for _, addr := range []string{"0.0.0.0:443", "127.0.0.1:9201", "192.0.2.1:9000"} {
		if _, err := cfg[0].Extend([]string{addr}); err == nil {
			t.Fatalf("invalid address accepted: %s", addr)
		}
	}
}

func TestMeshExistingRelayNoDirectNetwork(t *testing.T) {
	srv := httptest.NewServer(relay.NewServer("integration-test"))
	defer srv.Close()
	one, err := Identity("", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	two, err := Identity(one.Workspace, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	one.Peers[2] = two.Peers[2]
	two.Peers[1] = one.Peers[1]
	open := func(c Config) *channels.Store {
		store, err := channels.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		network, err := StartWithRelay(c, store, nil, Relay{URL: srv.URL, Key: "integration-test"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(network.Close)
		return store
	}
	a, b := open(one), open(two)
	ch, err := a.CreateChannel(channels.Channel{Name: "group", ProjectKey: "backend/api"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(9 * time.Second)
	for time.Now().Before(deadline) {
		if _, err = b.GetChannel(ch.ID); err == nil {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("relay replication timed out")
}
