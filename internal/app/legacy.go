package app

import (
	"fmt"
	"os"

	"github.com/codebay-labs/codebay-go/internal/paths"
)

// legacyDaemonWarning reports the old macOS daemon when its socket is alive: it
// writes the same JSON and index files, so two writers would lose updates.
func legacyDaemonWarning() string {
	if _, err := os.Stat(paths.DaemonSocket()); err != nil {
		return ""
	}
	return fmt.Sprintf("旧版后台服务仍在运行（%s）。请先退出旧版 CodeBay 或停用 launchd 服务，避免两个进程同时写数据。", paths.DaemonSocket())
}
