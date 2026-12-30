package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// daemonProbe is what a socket answers before this window adopts it.
type daemonProbe struct {
	legacyFeishu  bool
	staleChannels bool
	running       bool
	acp           bool
	sessions      int
}

var channelSideMethods = []string{
	protocol.MethodChannelsSideStart,
	protocol.MethodChannelsSidePoll,
	protocol.MethodChannelsSideCancel,
}

// localRequiredMethods are the ACP daemon methods this build relies on. A
// running daemon missing any of them belongs to an older build and must not be
// adopted blindly (otherwise calls fail with method_not_found).
var localRequiredMethods = []string{
	protocol.MethodAgentStart,
	protocol.MethodAgentQueue,
	protocol.MethodAgentSteer,
	protocol.MethodAgentElicit,
	protocol.MethodAgentStderr,
	protocol.MethodAgentRevert,
	protocol.MethodAgentTurnDiff,
	channelmcp.Method,
	protocol.MethodAgentPendingPerm,
	// Phase 1 local data RPCs: an older daemon must be retired so desktop
	// state never mixes daemon- and app-owned stores.
	protocol.MethodProjectsSetRemote,
	protocol.MethodProjectsSetSharing,
	protocol.MethodProjectsSetGitRepos,
	protocol.MethodWorkspaceGet,
	protocol.MethodWorkspaceSave,
	protocol.MethodDiffnotesList,
	protocol.MethodDiffnotesAdd,
	protocol.MethodDiffnotesDelete,
	protocol.MethodDiffnotesClear,
}

func hasAllMethods(methods, required []string) bool {
	have := make(map[string]bool, len(methods))
	for _, m := range methods {
		have[m] = true
	}
	for _, req := range required {
		if !have[req] {
			return false
		}
	}
	return true
}

// probeDaemon asks whether a daemon holds this socket and whether it speaks
// every ACP method this build needs.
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
	if hasAllMethods(describe.Methods, localRequiredMethods) {
		return daemonProbe{
			running:       true,
			acp:           true,
			legacyFeishu:  legacyFeishuDaemon(describe.Methods),
			staleChannels: staleChannelsDaemon(describe.Methods),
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
	if err := client.rpc(ctx, "agent.list", nil, &agents); err != nil || len(agents.Sessions) > 0 {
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

// Never start two Feishu consumers for one account to upgrade an active daemon.
func legacyFeishuDaemon(methods []string) bool {
	legacy := false
	for _, m := range methods {
		switch m {
		case protocol.MethodFeishuRPCV4:
			return false
		case "feishu.panel", protocol.MethodFeishuRPC, protocol.MethodFeishuRPCV2, protocol.MethodFeishuRPCV3:
			legacy = true
		}
	}
	return legacy
}

// staleChannelsDaemon reports a daemon that already hosts channels.* RPCs but
// predates the channels.side.* methods, so an idle daemon should be retired on
// startup while an active daemon is kept alive and served via local fallback.
func staleChannelsDaemon(methods []string) bool {
	if !hasAllMethods(methods, []string{protocol.MethodChannelsList}) {
		return false
	}
	required := append(append([]string(nil), channelSideMethods...), protocol.MethodChannelsRemoteStatus)
	return !hasAllMethods(methods, required)
}
