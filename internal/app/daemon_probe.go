package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// daemonProbe is what a socket answers before this window adopts it.
type daemonProbe struct {
	running  bool
	acp      bool
	sessions int
}

// probeDaemon asks whether a daemon holds this socket and whether it speaks
// the ACP methods this build needs.
func probeDaemon(socket string) daemonProbe {
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	client, err := dialDaemon(ctx, socket)
	if err != nil {
		return daemonProbe{}
	}
	defer client.Close()
	var describe protocol.DescribeResult
	if err := client.rpc(ctx, "describe", nil, &describe); err != nil {
		return daemonProbe{running: true}
	}
	for _, method := range describe.Methods {
		if method == protocol.MethodAgentStart {
			return daemonProbe{running: true, acp: true}
		}
	}
	sessions, _ := client.List(ctx)
	return daemonProbe{running: true, sessions: len(sessions)}
}

// cleanupBuildDaemons stops the daemons of earlier builds that are idle. They
// were left behind by the build-socket fallback, and each one still holds a
// process, a lock and its socket.
func (a *App) cleanupBuildDaemons() {
	own := a.socket()
	entries, err := os.ReadDir(paths.RuntimeDir())
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "daemon-") || !strings.HasSuffix(name, ".sock") {
			continue
		}
		socket := filepath.Join(paths.RuntimeDir(), name)
		if socket == own {
			continue
		}
		stopIdleDaemon(socket)
	}
}

// stopIdleDaemon ends one earlier build's daemon when it holds no session. A
// daemon with a session is left alone: the user's work outranks the cleanup.
func stopIdleDaemon(socket string) {
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	client, err := dialDaemon(ctx, socket)
	if err != nil {
		// A socket file nobody listens on is a crash leftover.
		_ = os.Remove(socket)
		return
	}
	defer client.Close()
	var describe protocol.DescribeResult
	if err := client.rpc(ctx, "describe", nil, &describe); err != nil {
		return
	}
	canStop := false
	for _, method := range describe.Methods {
		if method == "daemon.shutdown" {
			canStop = true
			break
		}
	}
	if !canStop {
		return
	}
	sessions, err := client.List(ctx)
	if err != nil || len(sessions) > 0 {
		return
	}
	var agents struct {
		Sessions []any `json:"sessions"`
	}
	if err := client.rpc(ctx, "agent.list", nil, &agents); err == nil && len(agents.Sessions) > 0 {
		return
	}
	_ = client.rpc(ctx, "daemon.shutdown", nil, nil)
	for range 20 {
		time.Sleep(50 * time.Millisecond)
		if _, err := os.Stat(socket); os.IsNotExist(err) {
			return
		}
	}
	_ = os.Remove(socket)
}
