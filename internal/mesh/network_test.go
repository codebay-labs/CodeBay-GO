package mesh

import (
	"context"
	"encoding/base64"
	"math/rand"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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

func TestMeshBoundedJoinThroughFullReplicaWithFounderOffline(t *testing.T) {
	var addrs []string
	for range 3 {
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
	a, b, c := meshTestStore(t), meshTestStore(t), meshTestStore(t)
	ch, err := a.CreateChannel(channels.Channel{Name: "existing full", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "old body never sent to C", CreatedAt: time.Now().AddDate(0, 0, -30)})
	if err != nil {
		t.Fatal(err)
	}
	recent, err := a.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "recent body"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.EnableMeshWithHistory(cfg[0].Workspace, 1, 365); err != nil {
		t.Fatal(err)
	}
	na, err := Start(cfg[0], a, nil)
	if err != nil {
		t.Fatal(err)
	}
	nb, err := Start(cfg[1], b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer nb.Close()
	meshTestWait(t, func() bool { _, err := b.GetMessage(old.ID); return err == nil })
	// B's authenticated observation proves the existing founder has the
	// sequences. C is an explicitly new member; it has not yet connected.
	meshTestWait(t, func() bool { confirmed, pending := nb.confirmedFor(3); return !pending && confirmed[1] > 0 })
	na.Close()
	cfg[2].BoundedJoin = true
	nc, err := Start(cfg[2], c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	meshTestWait(t, func() bool { ready, _ := nc.Store.Ready(); return ready })
	if cutoff, err := nc.Store.HistoryCutoff(); err != nil || cutoff == 0 {
		t.Fatalf("C fell back, expected B snapshot: %d %v", cutoff, err)
	}
	if _, err = c.GetMessage(old.ID); err == nil {
		t.Fatal("C received old body")
	}
	if _, err = c.GetMessage(recent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = b.GetMessage(old.ID); err != nil {
		t.Fatal("B lost original", err)
	}
	newMsg, err := c.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "new from bounded C"})
	if err != nil {
		t.Fatal(err)
	}
	meshTestWait(t, func() bool { _, err := b.GetMessage(newMsg.ID); return err == nil })
	thread, err := b.FindOrCreateMessageThread(ch.ID, old)
	if err != nil {
		t.Fatal(err)
	}
	meshTestWait(t, func() bool {
		_, e1 := c.GetMessage(old.ID)
		_, e2 := c.GetTopic(thread.ID)
		return e1 == nil && e2 == nil
	})
	// C's receipt-aware reply must not overstate the number of full-history copies.
	p, _ := nb.Store.Progress()
	_, copies := nb.Health(p)
	if copies > 1 {
		t.Fatalf("sparse replica counted as historical full copy: %d", copies)
	}
}

func TestMeshSnapshotSSHTimeoutFallsBackWithoutPrematureReady(t *testing.T) {
	ca, err := Identity("timeout", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	cb, err := Identity("timeout", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	ca.Peers[2] = cb.Peers[2]
	cb.Peers = ca.Peers
	cb.BoundedJoin = true
	a, b := meshTestStore(t), meshTestStore(t)
	ch, err := a.CreateChannel(channels.Channel{Name: "full log", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "old", CreatedAt: time.Now().AddDate(0, 0, -30)})
	if err != nil {
		t.Fatal(err)
	}
	noise := make([]byte, 850<<10)
	_, _ = rand.New(rand.NewSource(42)).Read(noise)
	recent, err := a.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: strings.Repeat("compressible snapshot prefix", 16<<10) + base64.StdEncoding.EncodeToString(noise)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.EnableMeshWithHistory("timeout", 1, 365); err != nil {
		t.Fatal(err)
	}
	na, err := Start(ca, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer na.Close()
	nb, err := Start(cb, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer nb.Close()
	var x Exchange
	lost := false
	call := func(_ context.Context, q protocol.MeshExchange) (protocol.MeshReply, error) {
		r, err := x.Serve(nb, q, nil)
		if err == nil && q.Snapshot && !lost {
			if q.Encoding != gzipEncoding || !q.More {
				t.Fatalf("timeout fixture must be a partial compressed snapshot: encoding=%q bytes=%d more=%t", q.Encoding, len(q.Data), q.More)
			}
			lost = true
			return r, context.DeadlineExceeded
		}
		return r, err
	}
	if _, err = na.SyncSSH(context.Background(), 2, call, nil); err == nil || !lost {
		t.Fatal("snapshot failure not injected", err)
	}
	if ready, err := nb.Store.Ready(); err != nil || ready {
		t.Fatal("partial snapshot made node ready", ready, err)
	}
	if _, err = b.CreateChannel(channels.Channel{Name: "blocked", ProjectKey: "p"}); err == nil {
		t.Fatal("partial bootstrap accepted local write")
	}
	for range 5 {
		if _, err = na.SyncSSH(context.Background(), 2, call, nil); err != nil {
			t.Fatal(err)
		}
	}
	if ready, err := nb.Store.Ready(); err != nil || !ready {
		t.Fatal("normal replay failed to make node ready", ready, err)
	}
	if cutoff, err := nb.Store.HistoryCutoff(); err != nil || cutoff != 0 {
		t.Fatal("failed snapshot was partly committed", cutoff, err)
	}
	for _, msg := range []channels.Message{old, recent} {
		if got, err := b.GetMessage(msg.ID); err != nil || got.Text != msg.Text {
			t.Fatal("full fallback lost data", err)
		}
	}
}
