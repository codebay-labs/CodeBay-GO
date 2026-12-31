package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Host event payloads mirror the unexported structs internal/hostrouter emits
// on the local event bus. They are decoded here by JSON field name so the app
// only depends on the protocol package.
type hostAuthPayload struct {
	Host        string `json:"host"`
	Attempt     uint64 `json:"attempt"`
	ChallengeID string `json:"challenge_id,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type hostProgressPayload struct {
	Host    string  `json:"host"`
	Attempt uint64  `json:"attempt"`
	Frac    float64 `json:"frac"`
	Step    string  `json:"step,omitempty"`
}

type hostLogPayload struct {
	Host    string   `json:"host"`
	Attempt uint64   `json:"attempt"`
	Lines   []string `json:"lines"`
}

// hostErrorReasonText maps the daemon's stable failure reason to UI copy.
func hostErrorReasonText(reason, fallback string) string {
	switch reason {
	case "auth_required":
		return errSSHPasswordPending.Error()
	case "auth_cancelled":
		return t("已取消 SSH 密码认证，请点击重试。", "SSH password authentication was cancelled; retry to connect.")
	case "auth_failed":
		return t("SSH 认证失败，请检查密码或密钥。", "SSH authentication failed; check the password or key.")
	case "disabled":
		return t("该主机已停用。", "This host is disabled.")
	case "not_configured":
		return t("本地 daemon 未配置主机路由。", "Host routing is not configured in the local daemon.")
	case "daemon_unreachable":
		return t("无法连接主机上的 CodeBay daemon。", "Cannot reach the CodeBay daemon on the host.")
	case "disconnected":
		return t("与主机的连接已断开。", "The connection to the host was lost.")
	case "connect_failed":
		return t("连接主机失败，请检查网络或 SSH 配置。", "Failed to connect to the host; check the network or SSH config.")
	}
	if fallback != "" {
		return fallback
	}
	return t("连接主机失败。", "Failed to connect to the host.")
}

// hostStatusErrorText turns one HostStatus failure into the message the
// connection view and host list show.
func (a *App) hostStatusErrorText(s protocol.HostStatus) string {
	if s.Disabled || s.State == protocol.HostStateDisabled {
		return hostErrorReasonText("disabled", "")
	}
	if s.Error == nil {
		if s.State == protocol.HostStateConnected {
			return ""
		}
		return hostErrorReasonText("", "")
	}
	reason := s.Error.Reason
	base := hostErrorReasonText(reason, s.Error.Message)
	msg := strings.TrimSpace(s.Error.Message)
	if msg == "" || reason == "auth_required" || reason == "auth_cancelled" ||
		reason == "disabled" || reason == "not_configured" || strings.Contains(base, msg) {
		return base
	}
	return base + ": " + msg
}

// hostConnectErrorText turns one hosts.* RPC error into a readable message.
func (a *App) hostConnectErrorText(err error) string {
	if err == nil {
		return ""
	}
	var pe *protocol.Error
	if errors.As(err, &pe) {
		if pe.Code == protocol.CodeHostUnavailable {
			reason := protocolErrorReason(err)
			if reason == "auth_required" {
				return errSSHPasswordPending.Error()
			}
			return hostErrorReasonText(reason, pe.Message)
		}
		if pe.Message != "" {
			return pe.Message
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return t("连接主机超时。", "Timed out connecting to the host.")
	}
	if errors.Is(err, errLocalDaemonUnavailable) {
		return t("本地 daemon 尚未就绪，请稍后重试。", "The local daemon is not ready; try again shortly.")
	}
	return err.Error()
}

// protocolErrorReason extracts data.reason from a coded host_unavailable error.
func protocolErrorReason(err error) string {
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		return ""
	}
	switch d := pe.Data.(type) {
	case map[string]any:
		if s, ok := d["reason"].(string); ok {
			return s
		}
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(d), &m) == nil {
			if s, ok := m["reason"].(string); ok {
				return s
			}
		}
	case []byte:
		var m map[string]any
		if json.Unmarshal(d, &m) == nil {
			if s, ok := m["reason"].(string); ok {
				return s
			}
		}
	}
	return ""
}

// applyHostStatus mirrors one authoritative HostStatus into remoteStates. It
// only touches shared state under remotesMu and never writes UI signals, so it
// is safe from the event goroutine, the connect goroutine and the UI thread.
// Callers repaint on the UI goroutine.
func (a *App) applyHostStatus(host string, s protocol.HostStatus) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		host = strings.TrimSpace(s.Host)
	}
	if host == "" {
		return false
	}
	a.remotesMu.Lock()
	a.remoteMaps()
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	if s.Attempt != 0 && s.Attempt < st.attempt || st.declined && s.Attempt <= st.attempt && s.Auth.Pending {
		a.remotesMu.Unlock()
		return false
	}
	prevChallenge := st.challengeID
	prevAsk := st.askPassword
	switch {
	case s.Disabled || s.State == protocol.HostStateDisabled:
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.err = ""
		st.frac, st.step = 0, ""
	case s.Connected:
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.err = ""
		st.frac, st.step = 1, ""
	case s.Auth.Pending || (s.Error != nil && s.Error.Reason == "auth_required"):
		st.queued = false
		st.connecting = false
		st.askPassword = true
		st.declined = false
		st.frac, st.step = 0, ""
		if s.Auth.ChallengeID != "" {
			st.challengeID = s.Auth.ChallengeID
		}
		if st.challengeID == "" || (prevChallenge != "" && prevChallenge != st.challengeID) || !prevAsk {
			st.pwErr = ""
		}
		st.err = errSSHPasswordPending.Error()
	case s.Auth.Declined || (s.Error != nil && s.Error.Reason == "auth_cancelled"):
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = true
		st.err = hostErrorReasonText("auth_cancelled", "")
		st.frac, st.step = 0, ""
	case s.State == protocol.HostStateConnecting || s.State == protocol.HostStateReconnecting || s.Connecting || s.Reconnecting:
		st.queued = false
		st.connecting = true
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.err = ""
		st.step = s.Progress.Step
		st.frac = s.Progress.Frac
	case s.State == protocol.HostStateFailed || s.Error != nil:
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.err = a.hostStatusErrorText(s)
		st.frac, st.step = 0, ""
	default:
		// disconnected / unknown host: the link is down and no attempt runs.
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.err = ""
		st.frac, st.step = 0, ""
	}
	if s.Attempt > st.attempt {
		st.attempt = s.Attempt
	}
	a.remotesMu.Unlock()
	return true
}

// mirrorHostStatus applies a status from a background connect goroutine and
// schedules one repaint when a UI exists.
func (a *App) mirrorHostStatus(host string, s protocol.HostStatus) {
	a.applyHostStatus(host, s)
	if a.win != nil || a.currentModelContext() != nil {
		a.post(func() { a.invalidateMainWindow() })
	}
}

// applyHostEvent folds one daemon host event into the UI mirror. It runs on
// the UI goroutine (the event callback posts through a.post), so it may
// repaint directly. It reports whether the event was a host event.
func (a *App) applyHostEvent(ev protocol.Event) bool {
	switch ev.Type {
	case protocol.EventHostStatus:
		var s protocol.HostStatus
		if json.Unmarshal(ev.Payload, &s) != nil {
			return true
		}
		a.applyHostStatus(s.Host, s)
		a.invalidateMainWindow()
		return true

	case protocol.EventHostProgress:
		var e hostProgressPayload
		if json.Unmarshal(ev.Payload, &e) != nil || strings.TrimSpace(e.Host) == "" {
			return true
		}
		a.remotesMu.Lock()
		a.remoteMaps()
		st := a.remoteStates[e.Host]
		if st == nil {
			st = &remoteConnState{}
			a.remoteStates[e.Host] = st
		}
		// Late callbacks from a superseded attempt must not move the bar.
		if e.Attempt != 0 && st.attempt != 0 && e.Attempt < st.attempt {
			a.remotesMu.Unlock()
			return true
		}
		if e.Attempt > st.attempt {
			st.attempt = e.Attempt
			st.askPassword = false
			st.challengeID = ""
			st.pwErr = ""
			st.pwSubmitting = false
			st.declined = false
		}
		if a.remotes[e.Host] == nil {
			st.connecting = true
			st.queued = false
			st.err = ""
		}
		st.frac = e.Frac
		st.step = e.Step
		a.remotesMu.Unlock()
		a.invalidateMainWindow()
		return true

	case protocol.EventHostAuthRequired:
		var e hostAuthPayload
		if json.Unmarshal(ev.Payload, &e) != nil || strings.TrimSpace(e.Host) == "" {
			return true
		}
		a.remotesMu.Lock()
		a.remoteMaps()
		st := a.remoteStates[e.Host]
		if st != nil && ((e.Attempt != 0 && e.Attempt < st.attempt) || (st.declined && e.Attempt <= st.attempt) || (ev.Type != protocol.EventHostAuthRequired && e.ChallengeID != "" && st.challengeID != "" && e.ChallengeID != st.challengeID)) {
			a.remotesMu.Unlock()
			return true
		}
		if st == nil {
			st = &remoteConnState{}
			a.remoteStates[e.Host] = st
		}
		if e.Attempt != 0 && st.attempt != 0 && e.Attempt < st.attempt {
			a.remotesMu.Unlock()
			return true
		}
		if e.Attempt > st.attempt {
			st.attempt = e.Attempt
		}
		fresh := e.ChallengeID == "" || e.ChallengeID != st.challengeID
		st.askPassword = true
		st.connecting = false
		st.queued = false
		st.declined = false
		if e.ChallengeID != "" {
			st.challengeID = e.ChallengeID
		}
		if fresh {
			st.pwErr = ""
		}
		st.pwSubmitting = false
		st.err = errSSHPasswordPending.Error()
		st.frac, st.step = 0, ""
		if fresh {
			// A new challenge is a new prompt: forget a previous dismissal.
			delete(a.pwModalAsked, e.Host)
		}
		a.remotesMu.Unlock()
		a.invalidateMainWindow()
		return true

	case protocol.EventHostAuthFailed:
		var e hostAuthPayload
		if json.Unmarshal(ev.Payload, &e) != nil || strings.TrimSpace(e.Host) == "" {
			return true
		}
		a.remotesMu.Lock()
		st := a.remoteStates[e.Host]
		if st != nil && ((e.Attempt != 0 && e.Attempt < st.attempt) || (st.declined && e.Attempt <= st.attempt) || (ev.Type != protocol.EventHostAuthRequired && e.ChallengeID != "" && st.challengeID != "" && e.ChallengeID != st.challengeID)) {
			a.remotesMu.Unlock()
			return true
		}
		if st != nil && (e.ChallengeID == "" || st.challengeID == "" || e.ChallengeID == st.challengeID) {
			st.pwSubmitting = false
			st.connecting = false
			st.askPassword = true
			st.declined = false
			if st.challengeID == "" {
				st.challengeID = e.ChallengeID
			}
			st.err = errSSHPasswordPending.Error()
			st.pwErr = t("密码错误，请重试。", "Incorrect password. Retry.")
			delete(a.pwModalAsked, e.Host)
			if a.pwModalHost == "" || a.pwModalHost == e.Host {
				a.pwModalHost = e.Host
			}
		}
		a.remotesMu.Unlock()
		a.invalidateMainWindow()
		return true

	case protocol.EventHostAuthResolved:
		var e hostAuthPayload
		if json.Unmarshal(ev.Payload, &e) != nil || strings.TrimSpace(e.Host) == "" {
			return true
		}
		a.remotesMu.Lock()
		st := a.remoteStates[e.Host]
		if st != nil && ((e.Attempt != 0 && e.Attempt < st.attempt) || (st.declined && e.Attempt <= st.attempt) || (ev.Type != protocol.EventHostAuthRequired && e.ChallengeID != "" && st.challengeID != "" && e.ChallengeID != st.challengeID)) {
			a.remotesMu.Unlock()
			return true
		}
		if st != nil {
			st.askPassword = false
			st.challengeID = ""
			st.pwErr = ""
			st.pwSubmitting = false
			st.declined = false
			st.connecting = true
			st.err = ""
			st.frac, st.step = 0, ""
			if e.Attempt > st.attempt {
				st.attempt = e.Attempt
			}
		}
		if a.pwModalHost == e.Host {
			a.pwModalHost = ""
		}
		delete(a.pwModalAsked, e.Host)
		a.remotesMu.Unlock()
		a.invalidateMainWindow()
		return true

	case protocol.EventHostAuthClosed:
		var e hostAuthPayload
		if json.Unmarshal(ev.Payload, &e) != nil || strings.TrimSpace(e.Host) == "" {
			return true
		}
		a.remotesMu.Lock()
		st := a.remoteStates[e.Host]
		if st != nil && ((e.Attempt != 0 && e.Attempt < st.attempt) || (st.declined && e.Attempt <= st.attempt) || (ev.Type != protocol.EventHostAuthRequired && e.ChallengeID != "" && st.challengeID != "" && e.ChallengeID != st.challengeID)) {
			a.remotesMu.Unlock()
			return true
		}
		if st != nil && (e.ChallengeID == "" || st.challengeID == "" || e.ChallengeID == st.challengeID) {
			wasPrompt := st.askPassword
			st.askPassword = false
			st.challengeID = ""
			st.pwErr = ""
			st.pwSubmitting = false
			st.connecting = false
			if e.Reason == "cancelled" || e.Reason == "" {
				st.declined = true
				if wasPrompt || st.err == "" || st.err == errSSHPasswordPending.Error() {
					st.err = hostErrorReasonText("auth_cancelled", "")
				}
			} else if wasPrompt {
				st.err = hostErrorReasonText(e.Reason, "")
			}
			st.frac, st.step = 0, ""
		}
		if a.pwModalHost == e.Host {
			a.pwModalHost = ""
		}
		delete(a.pwModalAsked, e.Host)
		a.remotesMu.Unlock()
		a.invalidateMainWindow()
		return true

	case protocol.EventHostLog:
		var e hostLogPayload
		if json.Unmarshal(ev.Payload, &e) != nil || strings.TrimSpace(e.Host) == "" {
			return true
		}
		a.appendHostLog(e.Host, e.Lines)
		a.invalidateMainWindow()
		return true
	}
	return false
}

// syncHostStates fetches the daemon's host list off the UI thread and mirrors
// it into remoteStates. It returns immediately: the ready hook and reconnect
// resync call it from the UI goroutine, and a dead daemon must not stall them.
func (a *App) syncHostStates() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out protocol.HostsListResult
		if err := a.daemonCall(ctx, protocol.MethodHostsList, nil, &out); err != nil {
			return
		}
		a.post(func() {
			for _, s := range out.Hosts {
				a.applyHostStatus(s.Host, s)
			}
			a.invalidateMainWindow()
		})
	}()
}
