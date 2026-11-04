package app

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"github.com/codebay-labs/codebay-go/internal/paths"
)

// legacyDaemonWarning reports the old macOS daemon when its socket is alive: it
// writes the same JSON and index files, so two writers would lose updates.
func legacyDaemonWarning() string {
	if _, err := os.Stat(paths.DaemonSocket()); err != nil {
		return ""
	}
	return "旧版后台服务仍在运行，两个进程同时写会丢数据。"
}

// stopLegacyDaemon unloads the old LaunchAgent and waits for its socket to go.
func (a *App) stopLegacyDaemon() {
	if runtime.GOOS != "darwin" {
		a.status = "这个平台没有旧的 launchd 服务"
		return
	}
	cmd := exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/com.codebay.daemon", os.Getuid()))
	if output, err := cmd.CombinedOutput(); err != nil {
		a.status = "停用失败：" + string(output)
		return
	}
	if remaining := legacyDaemonWarning(); remaining != "" {
		a.status = "已卸载服务，但 socket 还在（旧版应用可能仍开着）"
		return
	}
	a.legacy = ""
	a.status = "旧版后台服务已停用"
}
