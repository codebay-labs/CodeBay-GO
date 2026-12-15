package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemoteStartScriptCarriesWebSocketPort(t *testing.T) {
	script := remoteStartScript(34567)
	if !strings.Contains(script, "CODEBAY_WS_ADDR=127.0.0.1:34567") {
		t.Fatalf("script does not set the websocket address: %s", script)
	}
	if !strings.Contains(script, "--daemon") {
		t.Fatalf("script does not start the daemon: %s", script)
	}
	if !strings.Contains(script, "tmux new-session") || !strings.Contains(script, "setsid nohup") {
		t.Fatalf("script needs the tmux host and the setsid fallback: %s", script)
	}
	if strings.Index(script, "tmux kill-session") > strings.Index(script, "tmux new-session") {
		t.Fatalf("a stale session must die before the new one starts: %s", script)
	}
	if len(script) > 600 {
		t.Fatalf("start script over the SSH bridge exec ceiling: %d bytes", len(script))
	}
	// The private home must ride its own variable: an XDG_DATA_HOME override
	// leaks into spawned agents and hides the user's real provider store.
	if strings.Contains(script, "XDG_DATA_HOME=") {
		t.Fatalf("start script overrides the agents' XDG data home: %s", script)
	}
	if !strings.Contains(script, `CODEBAY_DATA_DIR="$HOME/.codebay/data"`) {
		t.Fatalf("start script does not isolate the daemon data home: %s", script)
	}
}

func TestSSHControlPathFallback(t *testing.T) {
	// A host with no ssh-config ControlPath must fall back to the temp socket.
	got := sshControlPath("codebay-no-such-host-xyz")
	if !strings.HasPrefix(got, filepath.Join(os.TempDir(), "cb-ssh-")) {
		t.Fatalf("want temp fallback, got %q", got)
	}
}

func TestRemoteDaemonScriptMatchesOldAndNewDataHome(t *testing.T) {
	script := remoteDaemonScript(34567, true)
	for _, marker := range []string{"XDG_DATA_HOME", "CODEBAY_DATA_DIR"} {
		if !strings.Contains(script, marker) {
			t.Fatalf("restart detector misses daemons marked %s: %s", marker, script)
		}
	}
	if len(script) > 700 {
		t.Fatalf("restart script over the SSH bridge exec ceiling: %d bytes", len(script))
	}
}

func TestSSHForwardArgsPutsForwardBeforeDestination(t *testing.T) {
	args := sshForwardArgs("probe@example.com:2222", 45678, 34567)
	last := len(args) - 1
	if strings.HasPrefix(args[last], "-") || !strings.Contains(args[last], "example.com") {
		t.Fatalf("destination is not last: %q", args)
	}
	for i, arg := range args {
		switch arg {
		case "-N":
			if i > last {
				t.Fatalf("-N after destination: %q", args)
			}
		case "-L":
			if i+1 > last {
				t.Fatalf("-L has no value: %q", args)
			}
			want := "127.0.0.1:45678:127.0.0.1:34567"
			if args[i+1] != want {
				t.Fatalf("-L = %q, want %q", args[i+1], want)
			}
		}
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "ExitOnForwardFailure=yes") {
		t.Fatalf("missing ExitOnForwardFailure: %q", args)
	}
	paths := 0
	for _, arg := range args {
		if strings.HasPrefix(arg, "ControlPath=") {
			paths++
			if arg != "ControlPath=none" {
				t.Fatalf("forward must not share the master connection: %q", args)
			}
		}
	}
	if paths != 1 {
		t.Fatalf("forward has %d ControlPath options, want only none: %q", paths, args)
	}
}

func TestRemoteWSPortIsStableAndInRange(t *testing.T) {
	for _, uid := range []int{0, 1, 1000, 65534} {
		port := remoteWSPort(uid)
		if want := 30000 + uid%20000; port != want {
			t.Fatalf("remoteWSPort(%d) = %d, want %d", uid, port, want)
		}
		if port < 30000 || port >= 50000 {
			t.Fatalf("port %d is outside the derived range", port)
		}
	}
}

func TestDaemonRestartScriptTargetsOnlyForeignPorts(t *testing.T) {
	script := remoteDaemonRestartScript(34567)
	for _, want := range []string{
		"pgrep -u",
		"CODEBAY_WS_ADDR=127.0.0.1:34567",
		"RESTARTED:",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script is missing %q: %s", want, script)
		}
	}
	// The SSH bridge stalls exec payloads above ~700 bytes; keep headroom.
	if len(script) > 600 {
		t.Fatalf("restart script grew past the bridge exec ceiling: %d bytes", len(script))
	}
}

func TestSSHOutputDoesNotWaitForChannelClose(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho HELLO\necho CODEBAY_SSH_DONE\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := sshOutput(ctx, "codebay-test-close", "ignored")
	if err != nil || out != "HELLO\n" {
		t.Fatalf("sshOutput = %q, %v; want HELLO without waiting for channel close", out, err)
	}
}

const remoteChunkMarker = "CODEBAY_CHUNK_OK"

func TestSSHOutputUntilStopsAtMarker(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
echo CODEBAY_CHUNK_OK
exec sleep 30
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	out, err := sshOutputUntil(ctx, "codebay-test-marker", "ignored", remoteChunkMarker)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, remoteChunkMarker) {
		t.Fatalf("marker missing from output: %q", out)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("sshOutputUntil waited for ssh to exit: %s", elapsed)
	}
}

func TestEnsureSSHMasterReusesLiveMaster(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "ssh.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> '` + logPath + `'
case " $* " in *" -O check "*) exit 0;; esac
exit 1
`
	sshPath := filepath.Join(dir, "ssh")
	if err := os.WriteFile(sshPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// 5s, not 1s: sshControlPath probes the real system ssh config, which can
	// take seconds while the rest of the suite compiles in parallel.
	if err := ensureSSHMaster(context.Background(), "codebay-test-master-reuse", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	// Only this host's calls count. A connect started by an earlier test runs on
	// its own goroutine and can reach this fake ssh after that test ended, which
	// is production behaviour, not a failure of the reuse being checked here.
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(line, "codebay-test-master-reuse") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "-O check") {
		t.Fatalf("ensureSSHMaster did not reuse the live master: %q", lines)
	}
	for _, line := range lines {
		if strings.Contains(line, "-N") {
			t.Fatalf("ensureSSHMaster started a second master: %s", line)
		}
	}
}

func TestEnsureSSHMasterClearsStaleSocket(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "ssh.log")
	started := filepath.Join(dir, "started")
	script := `#!/bin/sh
printf '%s\n' "$*" >> '` + logPath + `'
case " $* " in
*" -O check "*) [ -f '` + started + `' ] && exit 0; exit 1;;
*" -N "*) touch '` + started + `'; exit 0;;
esac
exit 1
`
	sshPath := filepath.Join(dir, "ssh")
	if err := os.WriteFile(sshPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	host := "codebay-test-master-stale"
	socket := sshControlPath(host)
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(socket) })

	if err := ensureSSHMaster(context.Background(), host, time.Second); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "-N -f") {
		t.Fatalf("ensureSSHMaster did not start a master after a stale socket: %s", raw)
	}
}

// A refused password makes ssh exit at once; ensureSSHMaster must surface the
// full diagnostics immediately instead of polling the connect budget.
func TestEnsureSSHMasterFailsFastWithFullDiagnostics(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case " $* " in
*" -O check "*) exit 1;;
*" -N "*) printf 'Permission denied, please try again.\\nuser@host: Permission denied (publickey,password).\\n' >&2; exit 255;;
esac
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	start := time.Now()
	err := ensureSSHMaster(context.Background(), "codebay-test-master-failfast", 8*time.Second)
	if err == nil {
		t.Fatal("authentication refusal must fail")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ensureSSHMaster waited for the connect budget after ssh exited: %s", elapsed)
	}
	msg := err.Error()
	if !strings.Contains(msg, "Permission denied, please try again.") || !strings.Contains(msg, "Permission denied (publickey,password).") {
		t.Fatalf("diagnostics lost a stderr line: %q", msg)
	}
}

func TestSCPArgsCarryPortAndOwnConnection(t *testing.T) {
	args := scpArgs("user@example.com:2222", "/tmp/local.gz", "/tmp/codebay-install.gz")
	if got := strings.Join(args, " "); !strings.Contains(got, "-P 2222") {
		t.Fatalf("scp args lost the port: %s", got)
	}
	if !strings.Contains(strings.Join(args, " "), "ControlPath=none") {
		t.Fatalf("scp must not ride the shared master: %s", strings.Join(args, " "))
	}
	if last := args[len(args)-1]; last != "user@example.com:"+shellQuote("/tmp/codebay-install.gz") {
		t.Fatalf("destination is not last: %q", last)
	}
}

// TestSSHArgvKeepsConfigAlias pins the destination spelling: ssh must receive
// the alias as typed so its own ~/.ssh/config lookup applies User, IdentityFile
// and ProxyJump. Expanding the alias to HostName here drops the Host block —
// ssh then matches nothing and logs in as the local user.
func TestSSHArgvKeepsConfigAlias(t *testing.T) {
	dir := t.TempDir()
	sshDir := filepath.Join(dir, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := "Host codebay-test-alias\n  HostName 10.0.0.9\n  User someone\n  Port 2222\n"
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)

	if args := sshArgs("codebay-test-alias"); args[len(args)-1] != "codebay-test-alias" {
		t.Fatalf("sshArgs expanded the alias: %q", args)
	}

	logPath := filepath.Join(dir, "ssh.log")
	started := filepath.Join(dir, "started")
	script := `#!/bin/sh
printf '%s\n' "$*" >> '` + logPath + `'
case " $* " in
*" -O check "*) [ -f '` + started + `' ] && exit 0; exit 1;;
*" -N "*) touch '` + started + `'; exit 0;;
esac
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := ensureSSHMaster(context.Background(), "codebay-test-alias", time.Second); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "10.0.0.9") || !strings.Contains(string(raw), "-N -f codebay-test-alias") {
		t.Fatalf("master argv must keep the alias for ssh's own config lookup: %s", raw)
	}
}
