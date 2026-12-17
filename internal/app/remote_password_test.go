package app

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Tests can bootstrap real project hosts indirectly through the UI.
func init() {
	loadSSHKeychain = func(string) string { return "" }
	saveSSHKeychain = func(string, string) {}
}

func TestSSHPasswordHelperFailureKeepsCache(t *testing.T) {
	const host = "cb-helper"
	setSSHPassword(host, "stored")
	defer clearSSHPassword(host)
	a := &App{}
	err := errors.New("ssh_askpass: exec(/tmp/app.test): No such file or directory Permission denied (password).")
	if a.noteRemoteAuthFailure(host, err) || a.remotePasswordPrompt(host) || sshPasswordFor(host) != "stored" {
		t.Fatal("helper failure must preserve the cache without prompting")
	}
}

// The askpass broker serves the cached password over its local socket, and the
// helper prints exactly what the socket carries: ssh reads that as the password.
func TestSSHAskpassServesCachedPassword(t *testing.T) {
	const host, pw = "codebay-pw-test", "s3cret-one"
	setSSHPassword(host, pw)
	defer clearSSHPassword(host)
	sock := sshAskpassSock(host)
	if sock == "" {
		t.Fatal("no askpass socket for a cached password")
	}
	if info, err := os.Stat(sock); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v, want 0600: another local user could read the password", info.Mode().Perm())
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	conn.Close()
	if err != nil || string(got) != pw+"\n" {
		t.Fatalf("broker served %q, %v", got, err)
	}
	var out bytes.Buffer
	if err := sshAskpassReply(sock, &out); err != nil || out.String() != pw+"\n" {
		t.Fatalf("helper replied %q, %v", out.String(), err)
	}
}

// A cached password drops BatchMode (it forbids password auth) and wires the
// askpass helper into the command environment; without one nothing changes.
func TestSSHPasswordWiresAskpassEnv(t *testing.T) {
	const host = "codebay-pw-env"
	cmd := exec.Command("ssh")
	sshAskpassEnv(cmd, host)
	if cmd.Env != nil {
		t.Fatal("no password cached, env must stay untouched")
	}
	if !strings.Contains(strings.Join(sshArgs(host), " "), "BatchMode=yes") {
		t.Fatal("sshArgs without a password must stay non-interactive")
	}
	setSSHPassword(host, "s3cret")
	defer clearSSHPassword(host)
	cmd = exec.Command("ssh")
	sshAskpassEnv(cmd, host)
	env := strings.Join(cmd.Env, "\n")
	if !strings.Contains(env, "SSH_ASKPASS_REQUIRE=force") || !strings.Contains(env, "CODEBAY_SSH_ASKPASS_SOCK="+sshAskpassSock(host)) {
		t.Fatalf("askpass env missing: %q", env)
	}
	if strings.Contains(env, "s3cret") {
		t.Fatal("the password itself must never travel in the environment")
	}
	for _, args := range [][]string{sshArgs(host), scpArgs(host, "l", "r")} {
		if strings.Contains(strings.Join(args, " "), "BatchMode=yes") {
			t.Fatal("BatchMode must drop once a password is cached")
		}
	}
}

// A password-only refusal raises the view's prompt; a refusal after a password
// was tried drops the stale one so the next attempt asks again.
func TestPasswordRefusalPromptsAndDropsStalePassword(t *testing.T) {
	a := &App{}
	const host = "codebay-pw-state"
	denied := errors.New("SSH master: wujianhua@10.0.0.1: Permission denied (password).")
	if !a.noteRemoteAuthFailure(host, denied) || !a.remotePasswordPrompt(host) {
		t.Fatal("password-only refusal must raise the prompt")
	}
	setSSHPassword(host, "wrong")
	defer clearSSHPassword(host)
	if !a.noteRemoteAuthFailure(host, denied) {
		t.Fatal("a second refusal must prompt again")
	}
	if sshPasswordFor(host) != "" {
		t.Fatal("a refused password must not stay cached")
	}
	if a.noteRemoteAuthFailure(host, errors.New("connection timed out")) {
		t.Fatal("a network failure is not a password prompt")
	}
	if !sshNeedsPassword("SSH master: Permission denied, please try again.") {
		t.Fatal("truncated password retry prompt must be recognized as password auth")
	}
	if sshNeedsPassword("Permission denied (publickey).") {
		t.Fatal("a publickey-only refusal must not ask for a password")
	}
}

// While the view waits for a password, no caller may cold-boot the host again:
// every tick would repeat the same denial and keep the view in "connecting",
// hiding the very field that collects the password.
func TestPasswordPendingParksReconnect(t *testing.T) {
	a := &App{}
	const host = "codebay-pw-park"
	a.noteRemoteAuthFailure(host, errors.New("SSH master: Permission denied (password)."))
	if _, err := a.ensureRemoteBackend(host); err != errSSHPasswordPending {
		t.Fatalf("ensure must park on the pending password, got %v", err)
	}
	a.remotesMu.Lock()
	leaked := a.remoteBoots[host] != nil
	a.remotesMu.Unlock()
	if leaked {
		t.Fatal("parking for a password must not leave a half-open bootstrap")
	}
	a.kickRemoteConnect(host)
	if connecting, _ := a.remoteConnection(host); connecting {
		t.Fatal("a parked host must not flip back to connecting")
	}
}

// A remembered password joins before the first ssh attempt of a run, not
// after a refused round trip; once refused it is forgotten and the modal
// question comes back.
func TestRememberedPasswordJoinsBeforeFirstAttempt(t *testing.T) {
	const host = "codebay-pw-keychain"
	orig := loadSSHKeychain
	defer func() { loadSSHKeychain = orig }()
	loadSSHKeychain = func(string) string { return "stored" }
	preloadSSHPassword(host)
	if sshPasswordFor(host) != "stored" {
		t.Fatal("the remembered password must be cached before any ssh attempt")
	}
	loadSSHKeychain = func(string) string { return "other" }
	preloadSSHPassword(host)
	if sshPasswordFor(host) != "stored" {
		t.Fatal("a cached password must not be overwritten mid-run")
	}
	clearSSHPassword(host)
	loadSSHKeychain = func(string) string { return "" }
	preloadSSHPassword(host)
	if sshPasswordFor(host) != "" {
		t.Fatal("without a stored password nothing may be cached")
	}
	a := &App{}
	setSSHPassword(host, "stored")
	denied := errors.New("SSH master: Permission denied (password).")
	if !a.noteRemoteAuthFailure(host, denied) || !a.remotePasswordPrompt(host) {
		t.Fatal("a refused password must raise the prompt")
	}
	if sshPasswordFor(host) != "" {
		t.Fatal("a refused password must not stay cached")
	}
}

// A password-only refusal must open the modal regardless of the current view:
// Channels and other pages never render the connection view that used to own
// the modal, so the window itself has to show it as soon as the host asks.
func TestRemotePasswordModalOpensOnAnyScreen(t *testing.T) {
	root, project := dockTestRepo(t)
	a := dockTestApp(t, project, root)
	const host = "codebay-pw-any-screen"
	denied := errors.New("SSH master: wujianhua@10.0.0.1: Permission denied (password).")
	if !a.noteRemoteAuthFailure(host, denied) {
		t.Fatal("password-only refusal must raise the prompt")
	}
	tt := ui.NewTester(a.View, 1400, 860)
	tt.Frame()
	if !tt.HasText(tr("SSH 密码", "SSH password")) || !tt.HasText(host) {
		t.Fatalf("password modal must open over the current view; texts = %v", tt.Texts())
	}
	if a.pwModalHost != host || !a.pwModalAsked[host] {
		t.Fatalf("password modal state host=%q asked=%v, want %q asked", a.pwModalHost, a.pwModalAsked, host)
	}
	if err := tt.Click(tr("取消", "Cancel")); err != nil {
		t.Fatalf("password modal cancel button missing: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if a.pwModalHost != "" {
		t.Fatalf("cancelling the password modal must close it, host=%q", a.pwModalHost)
	}
}
