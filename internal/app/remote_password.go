package app

import (
	"context"
	"errors"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Password entry is a thin UI over the daemon's host auth challenge: the
// daemon owns verification, keychain storage and the declined state. The app
// only collects one password into the modal and forwards it with the
// challenge id it was issued.
var errSSHPasswordPending = errors.New("等待输入 SSH 密码")

// remotePasswordPrompt reports whether the daemon is waiting for a password
// for host.
func (a *App) remotePasswordPrompt(host string) bool {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	st := a.remoteStates[host]
	return st != nil && st.askPassword
}

// remotePasswordDraft returns the modal's bound draft for host, creating the
// per-host state lazily. The returned pointer is only safe on the UI thread.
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

func localizedPasswordError(message string) string {
	if message == "密码错误，请重试。" || message == "Incorrect password. Retry." {
		return t("密码错误，请重试。", "Incorrect password. Retry.")
	}
	return message
}
func (a *App) remotePasswordError(host string) string {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if st := a.remoteStates[host]; st != nil {
		return localizedPasswordError(st.pwErr)
	}
	return ""
}

func (a *App) remotePasswordSubmitting(host string) bool {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if st := a.remoteStates[host]; st != nil {
		return st.pwSubmitting
	}
	return false
}

func (a *App) remotePasswordChallenge(host string) string {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if st := a.remoteStates[host]; st != nil {
		return st.challengeID
	}
	return ""
}

// submitRemotePassword verifies the password against the daemon's pending
// challenge. Success starts a fresh connection attempt and lets auth.resolved
// close the modal; failure keeps the modal open with an inline error.
func (a *App) submitRemotePassword(host, password string) {
	if password == "" {
		return
	}
	a.remotesMu.Lock()
	a.remoteMaps()
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	challenge := st.challengeID
	if challenge == "" || st.declined || st.pwSubmitting {
		a.remotesMu.Unlock()
		return
	}
	st.pwSubmitting = true
	st.pwErr = ""
	st.askPassword = true
	st.connecting = false
	st.declined = false
	a.remotesMu.Unlock()
	a.invalidateMainWindow()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var status protocol.HostStatus
		err := a.daemonCall(ctx, protocol.MethodHostsSetPassword, protocol.HostsSetPasswordParams{
			Host:        host,
			ChallengeID: challenge,
			Password:    password,
			Remember:    true,
		}, &status)
		a.remotesMu.Lock()
		st := a.remoteStates[host]
		if st == nil || st.declined || st.challengeID != challenge {
			a.remotesMu.Unlock()
			return
		}
		st.pwSubmitting = false
		switch {
		case err != nil:
			// Conflict: the challenge expired or was superseded by another
			// attempt. Ask for a fresh connect instead of retrying stale auth.
			st.askPassword = false
			st.challengeID = ""
			st.pwErr = ""
			st.setHostFailure(hostFailureFromError(err))
			if a.pwModalHost == host {
				a.pwModalHost = ""
			}
			delete(a.pwModalAsked, host)
		case status.Error != nil && status.Error.Reason == "auth_failed":
			st.askPassword = true
			st.declined = false
			st.setHostFailure(&hostFailure{reason: "auth_required"})
			st.pwErr = t("密码错误，请重试。", "Incorrect password. Retry.")
			if a.pwModalHost == "" || a.pwModalHost == host {
				a.pwModalHost = host
			}
			delete(a.pwModalAsked, host)
		case status.Auth.Pending || (status.Error != nil && status.Error.Reason == "auth_required"):
			st.askPassword = true
			st.declined = false
			if status.Auth.ChallengeID != "" {
				st.challengeID = status.Auth.ChallengeID
			}
			st.setHostFailure(&hostFailure{reason: "auth_required"})
			if a.pwModalHost == "" || a.pwModalHost == host {
				a.pwModalHost = host
			}
			delete(a.pwModalAsked, host)
		default:
			// The daemon accepted the password and started a new attempt.
			st.askPassword = false
			st.challengeID = ""
			st.pwErr = ""
			st.declined = false
			st.connecting = !status.Connected
			st.setHostFailure(nil)
			st.setHostProgress(protocol.HostProgress{})
			if a.pwModalHost == host {
				a.pwModalHost = ""
			}
			delete(a.pwModalAsked, host)
		}
		if status.Attempt > st.attempt {
			st.attempt = status.Attempt
		}
		a.remotesMu.Unlock()
		a.invalidateMainWindow()
	}()
}

// cancelRemotePassword closes the modal and tells the daemon the challenge is
// declined, so auto-reconnect will not immediately prompt again. Only an
// explicit connect/retry clears the declined state.
func (a *App) cancelRemotePassword(host string) {
	a.remotesMu.Lock()
	epoch := a.remoteEpoch
	challenge := ""
	if st := a.remoteStates[host]; st != nil {
		challenge = st.challengeID
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.connecting = false
		st.declined = true
		st.setHostFailure(&hostFailure{reason: "auth_cancelled"})
		st.setHostProgress(protocol.HostProgress{})
	}
	if a.pwModalHost == host {
		a.pwModalHost = ""
	}
	delete(a.pwModalAsked, host)
	a.remotesMu.Unlock()
	a.invalidateMainWindow()
	if challenge == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var status protocol.HostStatus
		if err := a.daemonCall(ctx, protocol.MethodHostsCancelPassword, protocol.HostsCancelPasswordParams{
			Host:        host,
			ChallengeID: challenge,
		}, &status); err == nil {
			a.mirrorHostStatusEpoch(host, status, &epoch)
		}
	}()
}

// remotePasswordModal is the password question as a window-level modal: a
// pending daemon challenge opens it on any screen, and cancelling marks the
// challenge declined until the user explicitly retries or reopens it.
func (a *App) remotePasswordModal() {
	watchUI(a.remotePasswordKey, func(string) { a.remotePasswordModalView() })
}

func (a *App) remotePasswordKey() string {
	var b strings.Builder
	a.remotesMu.Lock()
	host := a.pwModalHost
	b.WriteString(host)
	if host != "" {
		if st := a.remoteStates[host]; st != nil {
			if st.askPassword {
				b.WriteString("|prompt|")
			} else {
				b.WriteString("|idle|")
			}
			b.WriteString(st.challengeID + "|" + localizedPasswordError(st.pwErr) + "|")
			if st.pwSubmitting {
				b.WriteString("1")
			} else {
				b.WriteString("0")
			}
		}
	}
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
	a.remotesMu.Lock()
	if host != "" {
		if st := a.remoteStates[host]; st != nil && !st.askPassword && !st.pwSubmitting && st.challengeID == "" {
			a.pwModalHost = ""
			host = ""
		}
	}
	if host == "" {
		for h, st := range a.remoteStates {
			if st != nil && st.askPassword && !a.pwModalAsked[h] && (host == "" || h < host) {
				host = h
			}
		}
		if host != "" {
			if a.pwModalAsked == nil {
				a.pwModalAsked = map[string]bool{}
			}
			a.pwModalAsked[host] = true
			a.pwModalHost = host
		}
	}
	a.remotesMu.Unlock()
	if host == "" {
		return
	}
	// Each key change mounts a fresh dialog; the signal starts open like the
	// other window-level modals so Escape and backdrop dismiss work the same.
	open := ui.NewSignal(true)
	p := a.palette
	panelDialog(open, func(panel ui.Element) {
		panelForm(380).Children(func() {
			a.desktopDialogHeader(t("SSH 密码", "SSH password"), t("关闭", "Close"), func() {
				a.cancelRemotePassword(host)
				open.Set(false)
			})
			ui.Text(host).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Ellipsis("…"))
			password := bindUI(a.remotePasswordDraft(host))
			input := panelTextInput(p, password).Placeholder(t("输入 SSH 密码", "Enter SSH password"))
			input.Password(true)
			input.AutoFocus()
			input.Style(s.Width(s.Fill))

			if errText := a.remotePasswordError(host); errText != "" {
				ui.Text(errText).Style(s.FontSize(metaFont), s.TextColor(p.DangerInk))
			}
			ui.Text(t("服务器只接受密码登录。密码仅发送给本机 daemon 用于本次连接。", "The server only accepts password login. The password is sent only to the local daemon for this connection.")).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					a.cancelRemotePassword(host)
					open.Set(false)
				})

				label := t("连接", "Connect")
				if a.remotePasswordSubmitting(host) {
					label = t("验证中…", "Checking…")
				}
				connect := dialogPrimaryButton(label).Disabled(func() bool {
					return password.Get() == "" || a.remotePasswordSubmitting(host)
				})
				submit := func() {
					if a.remotePasswordSubmitting(host) {
						return
					}
					if pw := password.Get(); pw != "" {
						a.submitRemotePassword(host, pw)
					}
				}
				input.OnSubmit(submit)
				connect.OnClick(submit)
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown {
			a.remotesMu.Lock()
			if a.pwModalHost == host {
				a.pwModalHost = ""
			}
			a.remotesMu.Unlock()
			a.invalidateMainWindow()
		}
	})
}
