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
	Host        string                     `json:"host"`
	Attempt     uint64                     `json:"attempt"`
	Frac        float64                    `json:"frac"`
	Step        string                     `json:"step,omitempty"`
	Phase       protocol.HostProgressPhase `json:"phase,omitempty"`
	StagedBytes int64                      `json:"staged_bytes,omitempty"`
	TotalBytes  int64                      `json:"total_bytes,omitempty"`
	StartedAtMS int64                      `json:"started_at_ms,omitempty"`
}

func (e hostProgressPayload) progress() protocol.HostProgress {
	return protocol.NormalizeHostProgress(protocol.HostProgress{Frac: e.Frac, Step: e.Step, Phase: e.Phase, StagedBytes: e.StagedBytes, TotalBytes: e.TotalBytes, StartedAtMS: e.StartedAtMS})
}

type hostLogPayload struct {
	Host    string   `json:"host"`
	Attempt uint64   `json:"attempt"`
	Lines   []string `json:"lines"`
}

// hostStatusErrorText and hostConnectErrorText expose the current localized
// summary; the presentation object retains diagnostics for the UI detail.
func (a *App) hostStatusErrorText(s protocol.HostStatus) string {
	if e := hostFailureFromStatus(s); e != nil {
		return e.Error()
	}
	return ""
}
func (a *App) hostConnectErrorText(err error) string {
	if e := hostFailureFromError(err); e != nil {
		return e.Error()
	}
	return ""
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
	return a.applyHostStatusEpoch(host, s, nil)
}
func (a *App) applyHostStatusEpoch(host string, s protocol.HostStatus, epoch *uint64) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		host = strings.TrimSpace(s.Host)
	}
	if host == "" {
		return false
	}
	a.remotesMu.Lock()
	if epoch != nil && *epoch != a.remoteEpoch {
		a.remotesMu.Unlock()
		return false
	}
	a.remoteMaps()
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	staleConnecting := s.Attempt != 0 && st.terminalAttempt == s.Attempt && (s.State == protocol.HostStateConnecting || s.State == protocol.HostStateReconnecting || s.Connecting || s.Reconnecting)
	if s.Attempt != 0 && s.Attempt < st.attempt || st.declined && s.Attempt <= st.attempt && s.Auth.Pending || staleConnecting {
		a.remotesMu.Unlock()
		return false
	}
	prevChallenge := st.challengeID
	prevAsk := st.askPassword
	newAttempt := s.Attempt > st.attempt
	if newAttempt {
		st.terminalAttempt = 0
	}
	wasConnecting := st.connecting
	switch {
	case s.Disabled || s.State == protocol.HostStateDisabled:
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.setHostFailure(nil)
		st.setHostProgress(protocol.HostProgress{})
	case s.Connected:
		st.retryAt = time.Time{}
		st.failure = nil
		st.failures = 0
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.setHostFailure(nil)
		st.setHostProgress(protocol.HostProgress{Frac: 1})
	case s.Auth.Pending || (s.Error != nil && s.Error.Reason == "auth_required"):
		st.queued = false
		st.connecting = false
		st.askPassword = true
		st.declined = false
		st.setHostProgress(protocol.HostProgress{})
		if s.Auth.ChallengeID != "" {
			st.challengeID = s.Auth.ChallengeID
		}
		if st.challengeID == "" || (prevChallenge != "" && prevChallenge != st.challengeID) || !prevAsk {
			st.pwErr = ""
		}
		st.setHostFailure(&hostFailure{reason: "auth_required"})
	case s.Auth.Declined || (s.Error != nil && s.Error.Reason == "auth_cancelled"):
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = true
		st.setHostFailure(&hostFailure{reason: "auth_cancelled"})
		st.setHostProgress(protocol.HostProgress{})
	case s.State == protocol.HostStateConnecting || s.State == protocol.HostStateReconnecting || s.Connecting || s.Reconnecting:
		st.queued = false
		st.connecting = true
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.setHostFailure(nil)
		st.setHostProgress(s.Progress)
	case s.State == protocol.HostStateFailed || s.Error != nil:
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.setHostFailure(hostFailureFromStatus(s))
		st.setHostProgress(protocol.HostProgress{})
	default:
		// disconnected / unknown host: the link is down and no attempt runs.
		st.queued = false
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.setHostFailure(nil)
		st.setHostProgress(protocol.HostProgress{})
	}
	if st.connecting {
		if s.Progress.StartedAtMS > 0 {
			st.startedAt = time.UnixMilli(s.Progress.StartedAtMS)
		} else if newAttempt || !wasConnecting || st.startedAt.IsZero() {
			st.startedAt = time.Now()
		}
	} else {
		st.startedAt = time.Time{}
		if s.Attempt != 0 {
			st.terminalAttempt = s.Attempt
		}
	}
	if s.Attempt > st.attempt {
		st.attempt = s.Attempt
	}
	busy := st.connecting
	a.remotesMu.Unlock()
	if busy {
		a.wakeAgentPulse()
	}
	return true
}

// mirrorHostStatus applies a status from a background connect goroutine and
// schedules one repaint when a UI exists.
func (a *App) mirrorHostStatus(host string, s protocol.HostStatus) {
	a.mirrorHostStatusEpoch(host, s, nil)
}
func (a *App) mirrorHostStatusEpoch(host string, s protocol.HostStatus, epoch *uint64) {
	if !a.applyHostStatusEpoch(host, s, epoch) {
		return
	}
	if a.win != nil || a.currentModelContext() != nil {
		a.post(func() { a.invalidateMainWindow() })
	}
}

// applyHostEvent folds one daemon host event into the UI mirror. It runs on
// the UI goroutine (the event callback posts through a.post), so it may
// repaint directly. It reports whether the event was a host event.
func (a *App) applyHostEvent(ev protocol.Event) bool {
	switch ev.Type {
	case protocol.EventHostMesh:
		var m protocol.MeshHostState
		if json.Unmarshal(ev.Payload, &m) == nil && m.Host != "" && !a.machineUnavailable(m.Host) {
			a.setMeshState(m.Host, m.State)
			switch m.State {
			case "ready", "service_unconfirmed":
				a.connectionNotice(m.Host, false)
			case "conflict", "failed":
				a.connectionNotice(m.Host, true)
			}
			a.invalidateMainWindow()
		}
		return true
	case protocol.EventHostStatus:
		var s protocol.HostStatus
		if json.Unmarshal(ev.Payload, &s) != nil {
			return true
		}
		if a.machineUnavailable(s.Host) && !s.Disabled && s.Known {
			return true
		}
		if a.applyHostStatus(s.Host, s) && !s.Disabled {
			if s.State == protocol.HostStateFailed && !s.Auth.Declined {
				a.connectionNotice(s.Host, true)
			} else if s.Connected && !a.meshRequested(s.Host) {
				a.connectionNotice(s.Host, false)
			}
		}
		a.invalidateMainWindow()
		return true

	case protocol.EventHostProgress:
		var e hostProgressPayload
		if json.Unmarshal(ev.Payload, &e) != nil || strings.TrimSpace(e.Host) == "" || a.machineUnavailable(e.Host) {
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
		if e.Attempt != 0 && (st.attempt != 0 && e.Attempt < st.attempt || st.terminalAttempt == e.Attempt) {
			a.remotesMu.Unlock()
			return true
		}
		newAttempt := e.Attempt > st.attempt
		if newAttempt {
			st.terminalAttempt = 0
			st.attempt = e.Attempt
			st.askPassword = false
			st.challengeID = ""
			st.pwErr = ""
			st.pwSubmitting = false
			st.declined = false
		}
		if e.Frac >= 1 || e.progress().Phase == protocol.HostPhaseReady {
			st.connecting = false
			st.startedAt = time.Time{}
			st.terminalAttempt = e.Attempt
		} else if a.remotes[e.Host] == nil {
			if e.StartedAtMS > 0 {
				st.startedAt = time.UnixMilli(e.StartedAtMS)
			} else if newAttempt || !st.connecting || st.startedAt.IsZero() {
				st.startedAt = time.Now()
			}
			st.connecting = true
			st.queued = false
			st.setHostFailure(nil)
		}
		st.setHostProgress(e.progress())
		busy := st.connecting
		a.remotesMu.Unlock()
		if busy {
			a.wakeAgentPulse()
		}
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
		st.setHostFailure(&hostFailure{reason: "auth_required"})
		st.setHostProgress(protocol.HostProgress{})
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
			st.setHostFailure(&hostFailure{reason: "auth_required"})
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
			st.setHostFailure(nil)
			st.setHostProgress(protocol.HostProgress{})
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
				if wasPrompt || st.err == "" || st.failureReason == "auth_required" {
					st.setHostFailure(&hostFailure{reason: "auth_cancelled"})
				}
			} else if wasPrompt {
				st.setHostFailure(&hostFailure{reason: e.Reason})
			}
			st.setHostProgress(protocol.HostProgress{})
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
	a.remotesMu.Lock()
	epoch := a.remoteEpoch
	a.remotesMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out protocol.HostsListResult
		if err := a.daemonCall(ctx, protocol.MethodHostsList, nil, &out); err != nil {
			return
		}
		a.post(func() {
			for _, s := range out.Hosts {
				if a.applyHostStatusEpoch(s.Host, s, &epoch) && s.Mesh != "" {
					a.setMeshState(s.Host, s.Mesh)
				}
			}
			a.invalidateMainWindow()
		})
	}()
}

// A daemon process owns its attempt counters. Reset only on instance change,
// not an ordinary event-stream reconnect. Retire local UI clients, not remote
// sessions, processes or the daemon. Old RPC snapshots are epoch-gated.
func (a *App) resetRemoteHostMirrors() {
	a.uiSt().meshStates = nil
	a.remotesMu.Lock()
	a.remoteEpoch++
	old := a.remotes
	a.remotes = map[string]*remoteBackend{}
	a.remoteStates = map[string]*remoteConnState{}
	a.remoteBoots = map[string]*remoteBoot{}
	a.pwModalHost = ""
	clear(a.pwModalAsked)
	a.remotesMu.Unlock()
	for host, b := range old {
		if b != nil {
			go b.closePipes()
			a.dropRemoteLSPWorkspaces(host)
		}
	}
}
