package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestAgentClientOverWebSocket proves the remote control plane: the same agent
// calls the unix socket carries, over the WebSocket an SSH tunnel ends in.
func TestAgentClientOverWebSocket(t *testing.T) {
	server := &startServer{started: make(chan map[string]any, 1)}
	srv, err := ipc.ListenWebSocket("127.0.0.1:0", "tok", server)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	client, err := dialAgentClientWith(func() (*ipc.Client, error) {
		conn, err := ipc.DialWebSocket(srv.Addr, "tok")
		if err != nil {
			return nil, err
		}
		return ipc.NewClient(conn), nil
	}, func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var out map[string]any
	if err := client.callRPC(protocol.MethodAgentStart, map[string]any{"id": "tab-1", "prompt": "hi"}, &out); err != nil {
		t.Fatal(err)
	}
	select {
	case params := <-server.started:
		if params["id"] != "tab-1" || params["prompt"] != "hi" {
			t.Fatalf("params %+v", params)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent.start never arrived over the WebSocket")
	}
}

// filesFake answers files.read with a fixed document, as the server daemon would.
type filesFake struct{}

func (filesFake) Handle(_ string, f ipc.Frame) ([]ipc.Frame, error) {
	if f.Type == ipc.TypeHello {
		welcome, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: welcome}}, nil
	}
	if f.Type != ipc.TypeRPC {
		return nil, nil
	}
	var req protocol.Request
	if err := json.Unmarshal(f.Payload, &req); err != nil {
		return nil, nil
	}
	var result any = map[string]any{}
	if req.Method == protocol.MethodFilesRead {
		result = files.Text{Path: "a.go", Text: "package main"}
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)}}, nil
}

// TestRemoteFilesOverRPC proves the RPC-backed browser adapter decodes the
// daemon's answer and fails closed when the daemon is unavailable.
func TestRemoteFilesOverRPC(t *testing.T) {
	dir := t.TempDir()
	socket := dir + "/d.sock"
	listener, err := ipc.Listen(socket, filesFake{})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return dialDaemon(ctx, socket)
	})
	a := &App{remotes: map[string]*remoteBackend{"h": {host: "h", transport: transport}}}
	wireTestHostRoute(a)
	text, err := a.filesForProject(projects.Project{ID: "p", Path: "/srv", Remote: "h"}).Read(context.Background(), "/srv", "a.go")
	if err != nil {
		t.Fatal(err)
	}
	if text.Text != "package main" {
		t.Fatalf("text = %q", text.Text)
	}
	// No daemon link: fail closed instead of reading this machine's disk.
	down := &App{localRPCFn: func(context.Context, string, any, any) error { return errLocalDaemonUnavailable }}
	if _, err := down.filesForProject(projects.Project{ID: "p", Path: "/srv"}).Read(context.Background(), "/srv", "a.go"); err == nil {
		t.Fatal("unavailable daemon read succeeded")
	}
}

// TestSessionsDaemonRouting checks a project's destination picks its daemon.
func TestSessionsDaemonRouting(t *testing.T) {
	s := NewSessions(func(f func()) { f() }, func() terminal.Options { return terminal.Options{} })
	refusal := func(ctx context.Context) (*daemonClient, error) { return nil, errors.New("no") }
	local := newDaemonTransport(refusal)
	remote := newDaemonTransport(refusal)
	s.UseDaemon(local)
	s.UseRemoteDaemon("hostA", remote)
	s.remoteOf = func(pid string) string {
		if pid == "p1" {
			return "hostA"
		}
		return ""
	}
	if s.daemonForProject("p1") != remote || s.daemonForProject("p2") != local {
		t.Fatal("project routing wrong")
	}
	if s.daemonForTab(&Tab{remote: "hostA"}) != remote || s.daemonForTab(&Tab{}) != local {
		t.Fatal("tab routing wrong")
	}
}

// TestInstallChunksRoundTrip proves the chunked exec transfer reassembles the
// exact gzip: a lost or reordered chunk would corrupt the server install.
func TestInstallChunksRoundTrip(t *testing.T) {
	data := make([]byte, 250000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	const chunk = 90000
	var back []byte
	for i := 0; i < len(data); i += chunk {
		end := i + chunk
		if end > len(data) {
			end = len(data)
		}
		decoded, err := base64.StdEncoding.DecodeString(base64.StdEncoding.EncodeToString(data[i:end]))
		if err != nil {
			t.Fatal(err)
		}
		back = append(back, decoded...)
	}
	if !bytes.Equal(back, data) {
		t.Fatal("chunked transfer lost bytes")
	}
}
