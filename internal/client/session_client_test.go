package client

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type ptyTestServer struct {
	t       *testing.T
	conn    net.Conn
	writeMu sync.Mutex
}

func newPTYTestServer(t *testing.T, onFrame func(*ptyTestServer, ipc.Frame)) (*ptyTestServer, net.Conn) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	s := &ptyTestServer{t: t, conn: serverConn}
	go func() {
		for {
			f, err := ipc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			onFrame(s, f)
		}
	}()
	t.Cleanup(func() { _ = serverConn.Close() })
	return s, clientConn
}

func (s *ptyTestServer) write(f ipc.Frame) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := ipc.WriteFrame(s.conn, f); err != nil {
		s.t.Logf("write frame: %v", err)
	}
}

func welcomeFrame() ipc.Frame {
	return ipc.Frame{Type: ipc.TypeWelcome, Payload: []byte(`{"version":2,"epoch":1}`)}
}

func encodeOutput(epoch uint32, offset int64, body string) []byte {
	out := make([]byte, OutputHeader+len(body))
	binary.BigEndian.PutUint32(out[0:4], epoch)
	binary.BigEndian.PutUint64(out[4:12], uint64(offset))
	copy(out[OutputHeader:], body)
	return out
}

func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func TestNewIdempotencyKeyUnique(t *testing.T) {
	seen := make(map[string]struct{})
	for i := 0; i < 64; i++ {
		key := NewIdempotencyKey()
		if key == "" {
			t.Fatal("NewIdempotencyKey returned an empty key")
		}
		if _, dup := seen[key]; dup {
			t.Fatalf("NewIdempotencyKey repeated %q", key)
		}
		seen[key] = struct{}{}
	}
}

func TestSessionClientListSpawnKill(t *testing.T) {
	spawnCh := make(chan SpawnRequest, 1)
	killCh := make(chan string, 1)
	_, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		switch f.Type {
		case ipc.TypeHello:
			s.write(welcomeFrame())
		case ipc.TypeList:
			s.write(ipc.Frame{Type: ipc.TypeList, Payload: []byte(`[{"id":"s1","pid":42,"title":"demo","running_seconds":5}]`)})
		case ipc.TypeSpawn:
			var req SpawnRequest
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				t.Errorf("spawn payload: %v", err)
			}
			spawnCh <- req
			s.write(ipc.Frame{Type: ipc.TypeSpawn, Payload: []byte(`{"id":"s2","pid":99}`)})
		case ipc.TypeKill:
			killCh <- string(f.Payload)
			s.write(ipc.Frame{Type: ipc.TypeKill, Payload: f.Payload})
		}
	})

	c, err := NewSessionClient(context.Background(), conn)
	if err != nil {
		t.Fatalf("NewSessionClient: %v", err)
	}
	list, err := c.List(context.Background())
	if err != nil || len(list) != 1 || list[0].ID != "s1" || list[0].Pid != 42 || list[0].Title != "demo" {
		t.Fatalf("List = %+v, err = %v", list, err)
	}
	id, err := c.Spawn(context.Background(), []string{"/bin/sh", "-c", "echo hi"}, "/tmp", []string{"A=B"}, 0, 0)
	if err != nil || id != "s2" {
		t.Fatalf("Spawn = %q, err = %v", id, err)
	}
	req := waitFor(t, spawnCh, "spawn request")
	if len(req.Argv) != 3 || req.Cwd != "/tmp" || len(req.Env) != 1 || req.Cols != DefaultCols || req.Rows != DefaultRows || req.Agent != "" {
		t.Fatalf("spawn request = %+v", req)
	}
	if err := c.Kill(context.Background(), "s2"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if got := waitFor(t, killCh, "kill payload"); got != "s2" {
		t.Fatalf("kill payload = %q", got)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitFor(t, c.Done(), "Done after Close")
}

func TestSessionClientHandshakeRejectsVersionMismatch(t *testing.T) {
	_, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		if f.Type == ipc.TypeHello {
			s.write(ipc.Frame{Type: ipc.TypeWelcome, Payload: []byte(`{"version":1,"epoch":1}`)})
		}
	})
	c, err := NewSessionClient(context.Background(), conn)
	if !errors.Is(err, ErrProtocolVersion) || c != nil {
		t.Fatalf("NewSessionClient = (%v, %v), want ErrProtocolVersion", c, err)
	}
}

func TestSessionClientTimeoutClosesConnection(t *testing.T) {
	_, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		if f.Type == ipc.TypeHello {
			s.write(welcomeFrame())
		}
		// LIST is intentionally ignored to exercise the deadline path.
	})
	c, err := NewSessionClient(context.Background(), conn)
	if err != nil {
		t.Fatalf("NewSessionClient: %v", err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.List(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("List = %v, want deadline exceeded", err)
	}
	waitFor(t, c.Done(), "Done after timed-out call")
}

func TestSessionClientRPCAndIdempotencyKey(t *testing.T) {
	var gotKey atomic.Value
	_, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		switch f.Type {
		case ipc.TypeHello:
			s.write(welcomeFrame())
		case ipc.TypeRPC:
			var req rpcRequest
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				t.Errorf("rpc payload: %v", err)
				return
			}
			gotKey.Store(req.IdempotencyKey)
			if req.Method == "boom" {
				body, _ := json.Marshal(map[string]any{
					"id": req.ID,
					"error": map[string]any{
						"code":    "forbidden_scope",
						"message": "denied",
					},
				})
				s.write(ipc.Frame{Type: ipc.TypeRPC, Payload: body})
				return
			}
			body, _ := json.Marshal(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"ok": true, "method": req.Method},
			})
			s.write(ipc.Frame{Type: ipc.TypeRPC, Payload: body})
		}
	})
	c, err := NewSessionClient(context.Background(), conn)
	if err != nil {
		t.Fatalf("NewSessionClient: %v", err)
	}
	defer c.Close()

	var out struct {
		OK     bool   `json:"ok"`
		Method string `json:"method"`
	}
	if err := c.RPC(context.Background(), "daemon.ping", nil, &out); err != nil {
		t.Fatalf("RPC: %v", err)
	}
	if !out.OK || out.Method != "daemon.ping" || gotKey.Load() != "" {
		t.Fatalf("RPC out = %+v key = %v", out, gotKey.Load())
	}
	if err := c.RPCWithIdempotencyKey(context.Background(), "daemon.write", map[string]any{"n": 1}, "key-123", &out); err != nil {
		t.Fatalf("RPCWithIdempotencyKey: %v", err)
	}
	if gotKey.Load() != "key-123" || out.Method != "daemon.write" {
		t.Fatalf("key = %v out = %+v", gotKey.Load(), out)
	}
	raw, err := c.RPCResponse(context.Background(), "daemon.ping", nil, "")
	if err != nil {
		t.Fatalf("RPCResponse: %v", err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope["result"]) == 0 {
		t.Fatalf("raw envelope = %s, err = %v", raw, err)
	}
	err = c.RPC(context.Background(), "boom", nil, nil)
	var coded *protocol.Error
	if !errors.As(err, &coded) {
		t.Fatalf("RPC error = %T %v, want protocol error", err, err)
	}
	if coded.Code != "forbidden_scope" || coded.Message != "denied" {
		t.Fatalf("coded error = %+v", coded)
	}
}

func TestAttachmentOutputGapResyncResizeAndDetach(t *testing.T) {
	attachCh := make(chan AttachRequest, 4)
	ackCh := make(chan int, 8)
	inputCh := make(chan string, 4)
	resizeCh := make(chan []byte, 4)
	var attachments atomic.Int32
	srv, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		switch f.Type {
		case ipc.TypeHello:
			s.write(welcomeFrame())
		case ipc.TypeAttach:
			var req AttachRequest
			if err := json.Unmarshal(f.Payload, &req); err != nil {
				t.Errorf("attach payload: %v", err)
			}
			attachCh <- req
			n := attachments.Add(1)
			if n == 1 {
				s.write(ipc.Frame{Type: ipc.TypeSnapshot, Payload: []byte(`{"epoch":1,"offset":0,"cols":80,"rows":24,"vt":"SNAP1"}`)})
			} else {
				s.write(ipc.Frame{Type: ipc.TypeSnapshot, Payload: []byte(`{"epoch":2,"offset":10,"cols":80,"rows":24,"vt":"SNAP2"}`)})
			}
		case ipc.TypeAck:
			var ack Ack
			if err := json.Unmarshal(f.Payload, &ack); err == nil {
				ackCh <- ack.Bytes
			}
		case ipc.TypeInput:
			inputCh <- string(f.Payload)
		case ipc.TypeResize:
			resizeCh <- append([]byte(nil), f.Payload...)
		}
	})

	c, err := NewSessionClient(context.Background(), conn)
	if err != nil {
		t.Fatalf("NewSessionClient: %v", err)
	}
	outputs := make(chan string, 8)
	snaps := make(chan string, 4)
	att, err := c.AttachWithSize(context.Background(), "s1", -1, RoleWriter, 80, 24, Events{
		Snapshot: func(vt []byte, _, _ int) { snaps <- string(vt) },
		Output:   func(raw []byte) { outputs <- string(raw) },
	})
	if err != nil {
		t.Fatalf("AttachWithSize: %v", err)
	}
	if req := waitFor(t, attachCh, "first attach request"); req.ID != "s1" || req.Role != RoleWriter || req.Cols != 80 || req.Rows != 24 {
		t.Fatalf("first attach request = %+v", req)
	}
	if got := waitFor(t, snaps, "first snapshot"); got != "SNAP1" {
		t.Fatalf("first snapshot = %q", got)
	}

	srv.write(ipc.Frame{Type: ipc.TypeOutput, Payload: encodeOutput(1, 0, "hello")})
	if got := waitFor(t, outputs, "first output"); got != "hello" {
		t.Fatalf("first output = %q", got)
	}
	if got := waitFor(t, ackCh, "first ack"); got != 5 {
		t.Fatalf("first ack = %d", got)
	}

	// A gap (offset 99 while 5 is expected) must trigger a fresh snapshot
	// instead of splicing bytes at the wrong place.
	srv.write(ipc.Frame{Type: ipc.TypeOutput, Payload: encodeOutput(1, 99, "gap")})
	if got := waitFor(t, snaps, "resync snapshot"); got != "SNAP2" {
		t.Fatalf("resync snapshot = %q", got)
	}
	if req := waitFor(t, attachCh, "resync attach request"); req.ID != "s1" || req.Role != RoleWriter {
		t.Fatalf("resync attach request = %+v", req)
	}

	srv.write(ipc.Frame{Type: ipc.TypeOutput, Payload: encodeOutput(2, 10, "world")})
	if got := waitFor(t, outputs, "post-resync output"); got != "world" {
		t.Fatalf("post-resync output = %q", got)
	}
	if got := waitFor(t, ackCh, "second ack"); got != 5 {
		t.Fatalf("second ack = %d", got)
	}

	if err := att.Input([]byte("ls\n")); err != nil {
		t.Fatalf("Input: %v", err)
	}
	if got := waitFor(t, inputCh, "input payload"); got != "s1\x00ls\n" {
		t.Fatalf("input payload = %q", got)
	}
	if err := att.Resize(100, 30); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if got := waitFor(t, resizeCh, "resize payload"); len(got) != len("s1")+1+4 ||
		string(got[:3]) != "s1\x00" ||
		binary.BigEndian.Uint16(got[3:5]) != 30 ||
		binary.BigEndian.Uint16(got[5:7]) != 100 {
		t.Fatalf("resize payload = %v", got)
	}

	if err := att.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if err := att.Wait(); err != nil {
		t.Fatalf("Wait after Detach = %v", err)
	}
	waitFor(t, c.Done(), "Done after Detach")
}

func TestAttachmentResumesFromOffsetAndReaderRole(t *testing.T) {
	attachCh := make(chan AttachRequest, 4)
	ackCh := make(chan int, 8)
	srv, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		switch f.Type {
		case ipc.TypeHello:
			s.write(welcomeFrame())
		case ipc.TypeAttach:
			var req AttachRequest
			_ = json.Unmarshal(f.Payload, &req)
			attachCh <- req
			s.write(ipc.Frame{Type: ipc.TypeSnapshot, Payload: []byte(`{"epoch":1,"offset":0,"cols":80,"rows":24,"vt":"SNAP"}`)})
		case ipc.TypeAck:
			var ack Ack
			if err := json.Unmarshal(f.Payload, &ack); err == nil {
				ackCh <- ack.Bytes
			}
		}
	})
	c, err := NewSessionClient(context.Background(), conn)
	if err != nil {
		t.Fatalf("NewSessionClient: %v", err)
	}
	outputs := make(chan string, 4)
	att, err := c.AttachWithRole(context.Background(), "s1", 5, RoleReader, Events{
		Output: func(raw []byte) { outputs <- string(raw) },
	})
	if err != nil {
		t.Fatalf("AttachWithRole: %v", err)
	}
	if req := waitFor(t, attachCh, "attach request"); req.Role != RoleReader || req.Cols != DefaultCols || req.Rows != DefaultRows {
		t.Fatalf("attach request = %+v", req)
	}
	// Bytes already consumed before the reconnect are acknowledged but not
	// delivered a second time.
	srv.write(ipc.Frame{Type: ipc.TypeOutput, Payload: encodeOutput(1, 0, "hello")})
	if got := waitFor(t, ackCh, "duplicate ack"); got != 5 {
		t.Fatalf("duplicate ack = %d", got)
	}
	srv.write(ipc.Frame{Type: ipc.TypeOutput, Payload: encodeOutput(1, 5, "world")})
	if got := waitFor(t, outputs, "fresh output"); got != "world" {
		t.Fatalf("fresh output = %q", got)
	}
	if got := waitFor(t, ackCh, "fresh ack"); got != 5 {
		t.Fatalf("fresh ack = %d", got)
	}
	select {
	case extra := <-outputs:
		t.Fatalf("unexpected duplicate output %q", extra)
	case <-time.After(50 * time.Millisecond):
	}
	if err := att.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
}

func TestAttachmentExitInfoAndRawFrames(t *testing.T) {
	srv, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		switch f.Type {
		case ipc.TypeHello:
			s.write(welcomeFrame())
		case ipc.TypeAttach:
			s.write(ipc.Frame{Type: ipc.TypeSnapshot, Payload: []byte(`{"epoch":1,"offset":0,"cols":80,"rows":24,"vt":"SNAP"}`)})
		}
	})
	c, err := NewSessionClient(context.Background(), conn)
	if err != nil {
		t.Fatalf("NewSessionClient: %v", err)
	}
	exits := make(chan int, 1)
	infos := make(chan ExitInfo, 1)
	raws := make(chan ipc.Type, 4)
	att, err := c.Attach(context.Background(), "s1", -1, Events{
		Exit:     func(code int) { exits <- code },
		ExitInfo: func(info ExitInfo) { infos <- info },
		RawFrame: func(typ ipc.Type, _ []byte) { raws <- typ },
	})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	srv.write(ipc.Frame{Type: ipc.TypeTitle, Payload: []byte(`{"id":"s1","title":"demo","activity":"idle"}`)})
	srv.write(ipc.Frame{Type: ipc.TypeAttention, Payload: []byte(`{"reason":"needs input"}`)})
	srv.write(ipc.Frame{Type: ipc.TypeExit, Payload: []byte(`{"id":"s1","code":3,"signal":0,"reason":"exit"}`)})
	if info := waitFor(t, infos, "exit info"); info.ID != "s1" || info.Code != 3 {
		t.Fatalf("exit info = %+v", info)
	}
	if code := waitFor(t, exits, "exit code"); code != 3 {
		t.Fatalf("exit code = %d", code)
	}
	if err := att.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	got := map[ipc.Type]bool{}
	for i := 0; i < 3; i++ {
		got[waitFor(t, raws, "raw frame")] = true
	}
	if !got[ipc.TypeTitle] || !got[ipc.TypeAttention] || !got[ipc.TypeExit] {
		t.Fatalf("raw frames = %v", got)
	}
}

func TestSessionClientCallAfterCloseFails(t *testing.T) {
	_, conn := newPTYTestServer(t, func(s *ptyTestServer, f ipc.Frame) {
		if f.Type == ipc.TypeHello {
			s.write(welcomeFrame())
		}
	})
	c, err := NewSessionClient(context.Background(), conn)
	if err != nil {
		t.Fatalf("NewSessionClient: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := c.List(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("List after Close = %v, want ErrClosed", err)
	}
}
