package app

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestAppChannelEnsureWorktreeRejectsBranchMismatch(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	var mu sync.Mutex
	var methods []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer serverConn.Close()
		for {
			frame, err := ipc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if frame.Type != ipc.TypeRPC {
				continue
			}
			req, err := protocol.DecodeRequest(frame.Payload)
			if err != nil {
				return
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()
			var result any
			switch req.Method {
			case protocol.MethodWorkspacesList:
				result = map[string]any{"worktrees": []map[string]any{
					{"path": "/srv/app", "branch": "main"},
					{"path": "/srv/app/.codebay-worktrees/topic-x-dev", "branch": "other-branch"},
				}}
			default:
				result = map[string]any{}
			}
			if err := ipc.WriteFrame(serverConn, ipc.Frame{
				Type:    ipc.TypeRPC,
				Payload: protocol.EncodeResponse(req.ID, result, nil),
			}); err != nil {
				return
			}
		}
	}()
	defer func() {
		_ = clientConn.Close()
		<-done
	}()

	a := &App{agentRPC: newAgentClientForTest(ipc.NewClient(clientConn))}
	d := &appChannelDriver{app: a}
	if _, _, _, err := d.EnsureWorktree(context.Background(), "", "/srv/app/.worktrees/linked", "topic-x", "dev"); !errors.Is(err, gitwrite.ErrPathExists) {
		t.Fatalf("branch mismatch error = %v, want ErrPathExists", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, method := range methods {
		if method == "workspaces.create" {
			t.Fatal("branch mismatch called workspaces.create")
		}
	}
}
