package app

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Passwords live in memory for this run only: a password-only server (an sshd
// behind a frp tunnel that refuses publickey) cannot be reached by BatchMode
// ssh, so the window asks once and lends the answer to every ssh exec through
// SSH_ASKPASS. The helper is this binary again; it reads the password from a
// 0600 unix socket, so the secret never touches argv, env or disk.
// errSSHPasswordPending parks a host whose server only accepts password until
// the window collects one: rebooting without it repeats the denial.
var errSSHPasswordPending = errors.New("等待输入 SSH 密码")

var (
	sshPasswordMu   sync.Mutex
	sshPasswords    = map[string]string{}
	sshAskpassSocks = map[string]net.Listener{}
)

func sshPasswordFor(host string) string {
	sshPasswordMu.Lock()
	defer sshPasswordMu.Unlock()
	return sshPasswords[host]
}

// sshAskpassSock is the live broker socket for a host, "" without a password.
func sshAskpassSock(host string) string {
	sshPasswordMu.Lock()
	defer sshPasswordMu.Unlock()
	if sshAskpassSocks[host] == nil {
		return ""
	}
	return sshAskpassPath(host)
}

func sshAskpassPath(host string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, host)
	return filepath.Join(os.TempDir(), "cb-pw-"+strconv.Itoa(os.Getpid())+"-"+safe)
}

// setSSHPassword remembers one password and opens its broker. The broker reads
// the map per connection, so a corrected password needs no new socket.
func setSSHPassword(host, pw string) {
	sshPasswordMu.Lock()
	defer sshPasswordMu.Unlock()
	sshPasswords[host] = pw
	if sshAskpassSocks[host] != nil {
		return
	}
	path := sshAskpassPath(host)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		delete(sshPasswords, host)
		return
	}
	// The socket is the password's only channel: keep it to this user.
	_ = os.Chmod(path, 0o600)
	sshAskpassSocks[host] = ln
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			sshPasswordMu.Lock()
			current := sshPasswords[host]
			sshPasswordMu.Unlock()
			_, _ = conn.Write([]byte(current + "\n"))
			_ = conn.Close()
		}
	}()
}

func clearSSHPassword(host string) {
	sshPasswordMu.Lock()
	defer sshPasswordMu.Unlock()
	delete(sshPasswords, host)
	if ln := sshAskpassSocks[host]; ln != nil {
		_ = ln.Close()
		delete(sshAskpassSocks, host)
		_ = os.Remove(sshAskpassPath(host))
	}
}

// The keychain keeps the password across runs: the platform's own secret
// store, so no file of ours ever holds it.
const sshKeychainService = "codebay-ssh"

// loadSSHKeychain is a var so a test can stand in for the platform store.
var loadSSHKeychain = func(host string) string {
	out, err := exec.Command("security", "find-generic-password", "-s", sshKeychainService, "-a", host, "-w").Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\n")
}

// ponytail: the password rides security's argv for one instant, readable by
// same-user processes; Security.framework over cgo if that ever matters.
var saveSSHKeychain = func(host, pw string) {
	_ = exec.Command("security", "add-generic-password", "-U", "-s", sshKeychainService, "-a", host, "-w", pw).Run()
}

// preloadSSHPassword joins a remembered password before the first ssh attempt
// of a run: waiting for a denial to load it costs a refused round trip every
// time. A password already cached this run wins over the store.
func preloadSSHPassword(host string) {
	if sshPasswordFor(host) != "" {
		return
	}
	if pw := loadSSHKeychain(host); pw != "" {
		setSSHPassword(host, pw)
	}
}

// sshAskpassEnv points ssh at this binary's helper mode when a password is
// cached. REQUIRE=force makes ssh use the helper without a tty or DISPLAY.
func sshAskpassEnv(cmd *exec.Cmd, host string) {
	sock := sshAskpassSock(host)
	if sock == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd.Env = append(os.Environ(),
		"SSH_ASKPASS="+exe,
		"SSH_ASKPASS_REQUIRE=force",
		"CODEBAY_SSH_ASKPASS_SOCK="+sock,
	)
}

// sshBatchMode is the non-interactive guard, dropped once a password exists:
// BatchMode=yes forbids the password auth the helper exists to serve.
func sshBatchMode(host string) []string {
	if sshPasswordFor(host) != "" {
		return nil
	}
	return []string{"-o", "BatchMode=yes"}
}

// sshNeedsPassword reports a refusal that calls for a password: either the
// offered methods include password, or ssh asked for another password
// ("Permission denied, please try again.") and kept the final method list out
// of the truncated stderr line.
func sshNeedsPassword(detail string) bool {
	// A broken helper prevents SSH from trying the saved password.
	if strings.Contains(detail, "ssh_askpass:") || !strings.Contains(detail, "Permission denied") {
		return false
	}
	lower := strings.ToLower(detail)
	return strings.Contains(lower, "password") || strings.Contains(lower, "please try again")
}

// sshAskpassReply is the helper's whole job: one password from the broker to
// stdout, which ssh reads as the answer to its prompt.
func sshAskpassReply(sock string, w io.Writer) error {
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = io.Copy(w, conn)
	return err
}

// RunSSHAskpass is the window binary's askpass mode, branched in main before
// any window setup: ssh execs it with no tty and reads the password off stdout.
func RunSSHAskpass(sock string) {
	if err := sshAskpassReply(sock, os.Stdout); err != nil {
		os.Exit(1)
	}
}

// remotePasswordPrompt reports a host that needs a password: the server
// refused every method but that one.
func (a *App) remotePasswordPrompt(host string) bool {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	st := a.remoteStates[host]
	return st != nil && st.askPassword
}

// remotePasswordDraft is the connection view's field binding for a host.
func (a *App) remotePasswordDraft(host string) *string {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	a.remoteMaps()
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	return &st.pwDraft
}

// submitRemotePassword stores the typed password and retries the connect.
func (a *App) submitRemotePassword(host, pw string) {
	if pw == "" {
		return
	}
	setSSHPassword(host, pw)
	go saveSSHKeychain(host, pw)
	a.remotesMu.Lock()
	if st := a.remoteStates[host]; st != nil {
		st.askPassword = false
		st.pwDraft = ""
	}
	a.remotesMu.Unlock()
	a.retryRemoteConnect(host)
}

// noteRemoteAuthFailure turns a password-only refusal into the view's prompt.
// Clear only the in-memory copy. A denial does not prove that SSH
// delivered the saved password, so keep the keychain entry until replaced.
func (a *App) noteRemoteAuthFailure(host string, err error) bool {
	if err == nil || !sshNeedsPassword(err.Error()) {
		return false
	}
	clearSSHPassword(host)
	a.remotesMu.Lock()
	a.remoteMaps()
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	st.askPassword = true
	a.remotesMu.Unlock()
	return true
}

// remotePasswordModal is the password question as a window-level modal: the
// first password-only refusal of a run opens it on any screen, and a cancel
// leaves the retry row's Password… button to reopen it.
func (a *App) remotePasswordModal() {
	watchUI(a.remotePasswordKey, func(string) { a.remotePasswordModalView() })
}

func (a *App) remotePasswordKey() string {
	var b strings.Builder
	b.WriteString(a.pwModalHost)
	a.remotesMu.Lock()
	for h, st := range a.remoteStates {
		if st != nil && st.askPassword && !a.pwModalAsked[h] {
			b.WriteString("|" + h)
		}
	}
	a.remotesMu.Unlock()
	return b.String()
}

func (a *App) remotePasswordModalView() {
	host := a.pwModalHost
	if host == "" {
		a.remotesMu.Lock()
		for h, st := range a.remoteStates {
			if st != nil && st.askPassword && !a.pwModalAsked[h] && (host == "" || h < host) {
				host = h
			}
		}
		a.remotesMu.Unlock()
		if host == "" {
			return
		}
		if a.pwModalAsked == nil {
			a.pwModalAsked = map[string]bool{}
		}
		a.pwModalAsked[host] = true
		a.pwModalHost = host
	}
	open := ui.NewSignal(true)
	p := a.palette
	panelDialog(open, func(panel ui.Element) {
		panelForm(380).Children(func() {
			ui.Text(t("SSH 密码", "SSH password")).Style(panelTitle(p.Ink))
			ui.Text(host).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Ellipsis("…"))
			password := bindUI(a.remotePasswordDraft(host))
			input := ui.TextInput(password).Placeholder(t("输入 SSH 密码", "Enter SSH password"))
			input.Password(true)
			input.AutoFocus()
			input.Style(s.Width(s.Fill))

			ui.Text(t("服务器只接受密码登录。密码存入系统钥匙串，下次自动使用。", "The server only accepts password login. The password is kept in the system keychain and reused next time.")).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			panelActions().Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					open.Set(false)
				})

				connect := panelPrimaryButton(t("连接", "Connect")).Disabled(func() bool { return password.Get() == "" })
				submit := func() {
					if pw := password.Get(); pw != "" {
						open.Set(false)
						a.submitRemotePassword(host, pw)
					}
				}
				input.OnSubmit(submit)
				connect.OnClick(submit)
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown && a.pwModalHost == host {
			a.pwModalHost = ""
		}
	})
}
