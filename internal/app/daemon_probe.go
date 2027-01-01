package app

import (
	"context"
	"errors"
	"fmt"
	"net"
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

var channelDeliverableMethods = []string{
	protocol.MethodChannelsDeliverablesList,
	protocol.MethodChannelsDeliverablesBlob,
	protocol.MethodChannelsDeliverablesArtifactBlob,
}

// localRequiredMethods are the ACP daemon methods this build relies on. A
// running daemon missing any of them belongs to an older build and must not be
// adopted blindly (otherwise calls fail with method_not_found).
var localRequiredMethods = []string{
	// Require the actual owner-lock implementation, not merely the same business RPCs.
	protocol.MethodDaemonSingleWriter,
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
	protocol.MethodAgentsList,
	protocol.MethodHostsList,
	protocol.MethodGitStatus,
	protocol.MethodFilesList,
	protocol.MethodLSPStatus,
	protocol.MethodVFSStatus,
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
	// A live socket that speaks an unknown protocol is still an owner. The
	// handshake may fail, but launching a second writer is never a fallback.
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			if _, statErr := os.Stat(socket); statErr == nil {
				return daemonProbe{running: true}
			}
		}
		return daemonProbe{}
	}
	client, err := newDaemonClient(ctx, conn)
	if err != nil {
		return daemonProbe{running: true}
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

// chooseLocalDaemon never starts a second business daemon or retires an
// unknown legacy process. A single compatible historical socket can be used,
// but incompatible or multiple live owners leave the window safely offline.
func chooseLocalDaemon(runtimeDir string, probe func(string) daemonProbe) (string, bool, error) {
	defaultSocket := filepath.Join(runtimeDir, "daemon.sock")
	candidates := []string{defaultSocket}
	entries, err := os.ReadDir(runtimeDir)
	if err != nil && !os.IsNotExist(err) {
		return defaultSocket, false, fmt.Errorf(t("无法检查后台服务：%v", "Cannot inspect daemon services: %v"), err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "daemon-") && strings.HasSuffix(name, ".sock") {
			candidates = append(candidates, filepath.Join(runtimeDir, name))
		}
	}
	var selected string
	var result daemonProbe
	for _, candidate := range candidates {
		if p := probe(candidate); p.running {
			if selected != "" {
				return defaultSocket, false, errors.New(t("检测到多个本地 Daemon 正在运行。为保护共享数据和正在执行的任务，已暂停连接。请安全结束旧任务、仅保留一个兼容的后台服务后重试。", "Multiple local daemons are running. To protect shared data and ongoing tasks, connection is paused. Finish old tasks safely, leave only one compatible service running, and retry."))
			}
			selected, result = candidate, p
		}
	}
	if selected == "" {
		return defaultSocket, false, nil
	}
	if !result.acp || result.legacyFeishu || result.staleChannels {
		return selected, false, errors.New(t("旧版 Daemon 仍在运行，无法安全接管。请先等待并保存旧任务，通过旧版本正常停止后台服务，再重试启动。不会自动停止旧服务或打开第二个数据写入进程。", "An older daemon is still running and cannot be safely adopted. Finish and save its tasks, stop the old service normally, then retry. CodeBay will not terminate it or start a second data writer automatically."))
	}
	return selected, true, nil
}

func (a *App) chooseLocalDaemon() (string, bool, error) {
	return chooseLocalDaemon(paths.RuntimeDir(), a.probeDaemonFor)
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
// predates the deliverables methods, so it cannot be adopted by this build.
func staleChannelsDaemon(methods []string) bool {
	if !hasAllMethods(methods, []string{protocol.MethodChannelsList}) {
		return false
	}
	required := append(append([]string(nil), channelDeliverableMethods...), protocol.MethodChannelsRemoteStatus)
	return !hasAllMethods(methods, required)
}
