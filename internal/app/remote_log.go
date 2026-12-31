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

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// remoteLogMu serializes appends from concurrent bootstraps and host events.
var remoteLogMu sync.Mutex

// remoteLogPath is the local diagnostic log for SSH connections. The daemon's
// own log lives on the server and may be unreachable exactly when it matters,
// so the client keeps its side of the story here (host.log events are folded
// into the same file so the connection view has one source).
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
	a.invalidateMainWindow()
}

// appendHostLog folds one daemon host.log batch into the per-host log file.
// Each daemon line gets the file's RFC3339 + [host] header so the existing
// block filter keeps hosts separated even when lines are continuation text.
func (a *App) appendHostLog(host string, lines []string) {
	if len(lines) == 0 {
		return
	}
	remoteLogMu.Lock()
	defer remoteLogMu.Unlock()
	file, err := os.OpenFile(remoteLogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	now := time.Now().Format(time.RFC3339)
	for _, line := range lines {
		fmt.Fprintf(file, "%s [%s] %s\n", now, host, line)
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

// remoteDaemonLogTail fetches the end of the server daemon's log through the
// daemon RPC for a failed connection. It gets its own timeout so it still runs
// when the main connect budget is already gone.
func (a *App) remoteDaemonLogTail(host string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var out protocol.HostsLogResult
	if err := a.daemonCall(ctx, protocol.MethodHostsLog, protocol.HostsHostParams{Host: host, Tail: 40}, &out); err != nil {
		a.logRemote(host, "hosts.log failed: %v", err)
		return ""
	}
	text := out.Text
	if strings.TrimSpace(text) == "" {
		text = strings.Join(out.Lines, "\n")
	}
	if strings.TrimSpace(text) == "" {
		return ""
	}
	a.appendHostLog(host, []string{"--- daemon log tail ---"})
	a.appendHostLog(host, strings.Split(strings.TrimRight(text, "\n"), "\n"))
	return truncateTail(text, 4000)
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
