package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// remoteLogMu serializes appends from concurrent bootstraps.
var remoteLogMu sync.Mutex

// remoteLogPath is the local diagnostic log for SSH connections. The daemon's
// own log lives on the server and may be unreachable exactly when it matters,
// so the client keeps its side of the story here.
func remoteLogPath() string { return filepath.Join(dataDir(), "remote.log") }

func logRemote(host, format string, args ...any) {
	remoteLogMu.Lock()
	defer remoteLogMu.Unlock()
	file, err := os.OpenFile(remoteLogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	fmt.Fprintf(file, "%s [%s] %s\n", time.Now().Format(time.RFC3339), host, fmt.Sprintf(format, args...))
}

// logRemote also repaints the connection page: bootstrap runs off the render
// thread, and its log is the progress the page shows while it waits.
func (a *App) logRemote(host, format string, args ...any) {
	logRemote(host, format, args...)
	if a.win != nil {
		a.win.Invalidate()
	}
}

// remoteLogTail is the recent log of one host, continuation lines included.
// The whole file is small and this only runs while the full-page connection
// view is up.
func remoteLogTail(host string) string {
	data, err := os.ReadFile(remoteLogPath())
	if err != nil {
		return ""
	}
	return truncateTail(remoteLogForHost(string(data), host), 12000)
}

// remoteLogForHost keeps the entries of one host. A multiline failure belongs
// to its header line, so only headers switch which host is kept.
func remoteLogForHost(data, host string) string {
	var out strings.Builder
	keep := false
	for _, line := range strings.Split(data, "\n") {
		if remoteLogHeader(line) {
			keep = strings.Contains(line, "["+host+"] ")
		}
		if keep {
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

// remoteLogHeader recognizes the RFC3339 prefix logRemote writes, so a
// continuation line can never be mistaken for another host's entry.
func remoteLogHeader(line string) bool {
	return len(line) > 21 && line[4] == '-' && line[7] == '-' && line[10] == 'T' &&
		line[13] == ':' && line[16] == ':' &&
		(line[19] == '+' || line[19] == '-' || line[19] == 'Z')
}

// truncateTail keeps the end of a log: the failure is almost always there.
func truncateTail(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return "…" + text[len(text)-limit:]
}

// remoteDaemonLogTail reads the end of the server daemon's log for a failed
// bootstrap. It gets its own timeout so it still runs when the main budget is
// already gone.
func (a *App) remoteDaemonLogTail(host string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := sshOutput(ctx, host, `tail -n 40 "$HOME/.codebay/daemon.log" 2>/dev/null`)
	if err != nil {
		a.logRemote(host, "daemon.log tail failed: %v", err)
		return ""
	}
	return truncateTail(out, 4000)
}

// openRemoteLog reveals the log in the platform file manager, creating it on
// first use so the button is never dead.
func openRemoteLog() error {
	path := remoteLogPath()
	if _, err := os.Stat(path); err != nil {
		file, createErr := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if createErr != nil {
			return createErr
		}
		_ = file.Close()
	}
	return exec.Command("open", "-R", path).Start()
}
