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
	if _, err := os.Stat(paths.LegacyDaemonSocket()); err != nil {
		return ""
	}
	return t("旧版后台服务仍在运行，两个进程同时写会丢数据。", "The old background service is still running; two writers would lose data.")
}

// stopLegacyDaemon unloads the old LaunchAgent and waits for its socket to go.
func (a *App) stopLegacyDaemon() {
	if runtime.GOOS != "darwin" {
		a.status = t("这个平台没有旧的 launchd 服务", "This platform has no old launchd service.")
		return
	}
	cmd := exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/com.codebay.daemon", os.Getuid()))
	if output, err := cmd.CombinedOutput(); err != nil {
		a.status = t("停用失败：", "Could not stop it: ") + string(output)
		return
	}
	if remaining := legacyDaemonWarning(); remaining != "" {
		a.status = t("已卸载服务，但 socket 还在（旧版应用可能仍开着）", "Service unloaded, but its socket remains (the old app may still be open).")
		return
	}
	a.legacy = ""
	a.status = t("旧版后台服务已停用", "The old background service is stopped.")
}
