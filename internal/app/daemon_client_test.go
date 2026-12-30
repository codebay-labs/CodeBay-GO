package app

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
)

// fakeDaemon answers the client's frames over a net.Pipe: one goroutine reads
// requests, another writes replies, as the real server's peer does.
type fakeDaemon struct {
	conn    net.Conn
	out     chan ipc.Frame
	spawns  chan daemonSpawnRequest
	acks    chan int
	inputs  chan []byte
	sizes   chan [2]int
	stopped chan struct{}
	// gotInput and gotResize let the scripted exit wait for the client's own
	// writes: sending it right after the attach is a race against them.
	gotInput  bool
	gotResize bool
	sentExit  bool
	// deferExit holds the scripted exit until the client has driven the session;
	// the flow test wants it immediately, the transport test writes afterwards.
	deferExit bool
	// listAgent overrides the agent reported by LIST ("claude" by default).
	listAgent string
}

func newFakeDaemon(conn net.Conn) *fakeDaemon {
	return &fakeDaemon{
		conn: conn, out: make(chan ipc.Frame, 16),
		spawns: make(chan daemonSpawnRequest, 4), acks: make(chan int, 8),
		inputs: make(chan []byte, 4), sizes: make(chan [2]int, 4),
		stopped: make(chan struct{}),
	}
}

func fakeJSON(t *testing.T, value any) []byte {
	payload, err := json.Marshal(value)
	if err != nil {
		t.Errorf("fake daemon: %v", err)
		return nil
	}
	return payload
}

func (d *fakeDaemon) send(frame ipc.Frame) {
	select {
	case d.out <- frame:
	case <-d.stopped:
	}
}

func (d *fakeDaemon) run(t *testing.T) {
	defer close(d.stopped)
	go func() {
		for frame := range d.out {
			if err := ipc.WriteFrame(d.conn, frame); err != nil {
				return
			}
		}
	}()
	for {
		frame, err := ipc.ReadFrame(d.conn)
		if err != nil {
			close(d.out)
			return
		}
		switch frame.Type {
		case ipc.TypeHello:
			d.send(ipc.Frame{Type: ipc.TypeWelcome,
				Payload: fakeJSON(t, map[string]any{"version": ipc.ProtocolVersion, "epoch": 7})})
		case ipc.TypeList:
			agent := d.listAgent
			if agent == "" {
				agent = "claude"
			}
			d.send(ipc.Frame{Type: ipc.TypeList, Payload: fakeJSON(t, []map[string]any{{
				"id": "sess-1", "title": "demo", "agent": agent,
				"cwd": "/tmp/work", "activity": "working",
				"needs_attention": false, "running_seconds": 42,
			}})})
		case ipc.TypeSpawn:
			var spec daemonSpawnRequest
			if err := json.Unmarshal(frame.Payload, &spec); err != nil {
				t.Errorf("spawn payload: %v", err)
			}
			d.spawns <- spec
			d.send(ipc.Frame{Type: ipc.TypeSpawn,
				Payload: fakeJSON(t, map[string]any{"id": "sess-1", "pid": 123})})
		case ipc.TypeKill:
			d.send(ipc.Frame{Type: ipc.TypeKill, Payload: frame.Payload})
		case ipc.TypeAttach:
			d.send(ipc.Frame{Type: ipc.TypeSnapshot, Payload: fakeJSON(t, map[string]any{
				"epoch": 7, "offset": 5, "cols": 80, "rows": 24,
				"alt_screen": false, "vt": "screen",
			})})
			d.send(ipc.Frame{Type: ipc.TypeOutput, Payload: fakeOutput(7, 5, []byte("more"))})
			d.send(ipc.Frame{Type: ipc.TypeTitle, Payload: fakeJSON(t, map[string]any{
				"id": "sess-1", "title": "demo", "activity": "working",
			})})
			// The exit follows the client's input and resize, so a test that writes
			// after attaching never finds the connection already gone.
			d.exitWhenDriven(t)
		case ipc.TypeAck:
			var ack daemonAck
			if err := json.Unmarshal(frame.Payload, &ack); err != nil {
				t.Errorf("ack payload: %v", err)
				continue
			}
			if ack.ID != "sess-1" {
				t.Errorf("ack names %q", ack.ID)
			}
			d.acks <- ack.Bytes
		case ipc.TypeInput:
			id, body := fakeSplitID(frame.Payload)
			if id != "sess-1" {
				t.Errorf("input names %q", id)
			}
			d.inputs <- body
			d.gotInput = true
			d.exitWhenDriven(t)
		case ipc.TypeResize:
			id, body := fakeSplitID(frame.Payload)
			if id != "sess-1" || len(body) != 4 {
				t.Errorf("resize names %q with %d bytes", id, len(body))
				continue
			}
			d.sizes <- [2]int{int(binary.BigEndian.Uint16(body[0:2])), int(binary.BigEndian.Uint16(body[2:4]))}
			d.gotResize = true
			d.exitWhenDriven(t)
		}
	}
}

func fakeOutput(epoch uint32, offset int64, body []byte) []byte {
	payload := make([]byte, 12+len(body))
	binary.BigEndian.PutUint32(payload[0:4], epoch)
	binary.BigEndian.PutUint64(payload[4:12], uint64(offset))
	copy(payload[12:], body)
	return payload
}

func fakeSplitID(payload []byte) (string, []byte) {
	for i, b := range payload {
		if b == 0 {
			return string(payload[:i]), payload[i+1:]
		}
	}
	return string(payload), nil
}

func TestDaemonClientFlow(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	fake := newFakeDaemon(serverConn)
	go fake.run(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := newDaemonClient(ctx, clientConn)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	defer client.Close()

	sessions, err := client.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "sess-1" || sessions[0].Title != "demo" ||
		sessions[0].Agent != "claude" || sessions[0].Cwd != "/tmp/work" ||
		sessions[0].Activity != "working" || sessions[0].NeedsAttention ||
		sessions[0].RunningSeconds != 42 {
		t.Fatalf("List = %+v", sessions)
	}

	id, err := client.Spawn(ctx, []string{"claude", "--resume"}, "/tmp/work", []string{"A=1"}, 100, 30)
	if err != nil || id != "sess-1" {
		t.Fatalf("Spawn = %q, %v", id, err)
	}
	spawn := <-fake.spawns
	if spawn.Cwd != "/tmp/work" || len(spawn.Argv) != 2 || spawn.Argv[0] != "claude" ||
		len(spawn.Env) != 1 || spawn.Env[0] != "A=1" || spawn.Cols != 100 || spawn.Rows != 30 {
		t.Fatalf("spawn spec = %+v", spawn)
	}
	if err := client.Kill(ctx, "sess-1"); err != nil {
		t.Fatalf("Kill: %v", err)
	}

	var mu sync.Mutex
	var order []string
	done := make(chan struct{}, 4)
	record := func(text string) {
		mu.Lock()
		order = append(order, text)
		mu.Unlock()
		done <- struct{}{}
	}
	attachment, err := client.Attach(ctx, "sess-1", -1, daemonEvents{
		Snapshot: func(b []byte, cols, rows int) { record("snapshot:" + string(b)) },
		Output:   func(b []byte) { record("output:" + string(b)) },
		Title:    func(s string) { record("title:" + s) },
		Exit:     func(code int) { record("exit:" + strconv.Itoa(code)) },
	})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	for range 4 {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("the snapshot, output, title and exit did not all arrive")
		}
	}
	mu.Lock()
	got := strings.Join(order, ",")
	mu.Unlock()
	if want := "snapshot:screen,output:more,title:demo,exit:3"; got != want {
		t.Fatalf("callbacks = %q, want %q", got, want)
	}
	select {
	case bytes := <-fake.acks:
		if bytes != len("more") {
			t.Fatalf("acknowledged %d bytes", bytes)
		}
	case <-time.After(time.Second):
		t.Fatal("the output was never acknowledged")
	}

	if err := attachment.Input([]byte("ls\n")); err != nil {
		t.Fatalf("Input: %v", err)
	}
	select {
	case input := <-fake.inputs:
		if string(input) != "ls\n" {
			t.Fatalf("input = %q", input)
		}
	case <-time.After(time.Second):
		t.Fatal("the input never arrived")
	}
	if err := attachment.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	select {
	case size := <-fake.sizes:
		if size != [2]int{40, 120} {
			t.Fatalf("resize = rows %d cols %d", size[0], size[1])
		}
	case <-time.After(time.Second):
		t.Fatal("the resize never arrived")
	}

	if err := attachment.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the read loop survived Detach")
	}
	select {
	case <-fake.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the fake daemon is still reading")
	}
	if err := attachment.Detach(); err != nil {
		t.Fatalf("second Detach: %v", err)
	}
}

func TestDaemonClientRefusesAnotherProtocol(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	go func() {
		if _, err := ipc.ReadFrame(serverConn); err != nil {
			return
		}
		payload, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion + 1, "epoch": 1})
		_ = ipc.WriteFrame(serverConn, ipc.Frame{Type: ipc.TypeWelcome, Payload: payload})
		for {
			if _, err := ipc.ReadFrame(serverConn); err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client, err := newDaemonClient(ctx, clientConn)
	if err == nil {
		client.Close()
		t.Fatal("accepted a daemon speaking another protocol")
	}
}

func TestDaemonClientClosesAfterATimedOutCall(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	go func() {
		if _, err := ipc.ReadFrame(serverConn); err != nil {
			return
		}
		payload, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		_ = ipc.WriteFrame(serverConn, ipc.Frame{Type: ipc.TypeWelcome, Payload: payload})
		// Read the LIST and never answer it.
		for {
			if _, err := ipc.ReadFrame(serverConn); err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client, err := newDaemonClient(ctx, clientConn)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	defer client.Close()
	listCtx, listCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer listCancel()
	if _, err := client.List(listCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("List = %v, want the deadline", err)
	}
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the read loop survived a timed-out call")
	}
}

// exitWhenDriven sends the scripted exit once the client has both typed and
// resized: the order a real session ends in, and no race with the test's writes.
func (d *fakeDaemon) exitWhenDriven(t *testing.T) {
	if d.sentExit {
		return
	}
	if d.deferExit && (!d.gotInput || !d.gotResize) {
		return
	}
	d.sentExit = true
	d.send(ipc.Frame{Type: ipc.TypeExit, Payload: fakeJSON(t, map[string]any{
		"id": "sess-1", "code": 3, "signal": 0, "reason": "exited",
	})})
}
