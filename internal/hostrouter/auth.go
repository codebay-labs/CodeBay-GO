package hostrouter

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// currentAttempt returns the live attempt number for host, or zero when the
// host has no state yet.
func (r *Router) currentAttempt(host string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.hosts[host]; st != nil {
		return st.attempt
	}
	return 0
}

// SetPassword answers a pending password challenge. The password is verified
// against the real SSH transport before it is accepted; failures keep the same
// challenge so the user can retry. A successful verification optionally stores
// the password and immediately starts a fresh connection attempt.
func (r *Router) SetPassword(ctx context.Context, host, challengeID, password string, remember bool) (protocol.HostStatus, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostStatus{}, err
	}
	if strings.TrimSpace(challengeID) == "" {
		return protocol.HostStatus{}, protocol.Errorf(protocol.CodeInvalidParams, "challenge_id is required")
	}
	if password == "" {
		return protocol.HostStatus{}, protocol.Errorf(protocol.CodeInvalidParams, "password is required")
	}
	r.startLoops()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return protocol.HostStatus{}, hostUnavailableError("disconnected", "host router is closed")
	}
	if r.disabledHosts[h] {
		status := r.statusLocked(h, r.hosts[h], true)
		r.mu.Unlock()
		return status, hostUnavailableError("disabled", fmt.Sprintf("remote host %s is disabled", h))
	}
	st := r.hosts[h]
	if st == nil || !st.auth.Pending || st.challenge == nil || st.auth.ChallengeID != challengeID ||
		st.challenge.id != challengeID || st.challenge.attempt != st.attempt {
		r.mu.Unlock()
		return protocol.HostStatus{}, &protocol.Error{Code: protocol.CodeConflict, Message: "password challenge is expired or does not match"}
	}
	if st.verifying {
		r.mu.Unlock()
		return protocol.HostStatus{}, &protocol.Error{Code: protocol.CodeConflict, Message: "password verification is already in progress"}
	}
	attempt := st.attempt
	verifyCtx, cancel := context.WithCancel(r.ctx)
	st.verifying = true
	st.verifyCancel = cancel
	r.mu.Unlock()

	probe := r.opts.AuthProbe
	if probe == nil {
		probe = r.probeSSHPassword
	}
	verifyErr := probe(verifyCtx, h, password)
	cancel()

	r.mu.Lock()
	st = r.hosts[h]
	if r.closed || st == nil || st.attempt != attempt || !st.verifying {
		r.mu.Unlock()
		// The challenge was cancelled or replaced while SSH was being probed.
		return protocol.HostStatus{}, &protocol.Error{Code: protocol.CodeConflict, Message: "password verification was superseded"}
	}
	st.verifying = false
	st.verifyCancel = nil
	if verifyErr != nil {
		st.state = protocol.HostStateFailed
		st.err = &protocol.HostError{
			Code:    protocol.CodeHostUnavailable,
			Message: fmt.Sprintf("ssh authentication failed for %s", h),
			Reason:  "auth_failed",
		}
		status := r.statusLocked(h, st, true)
		failed := hostAuthEvent{
			Host:        h,
			Attempt:     attempt,
			ChallengeID: challengeID,
			Kind:        "password",
			Reason:      authFailureReason(verifyErr),
		}
		r.mu.Unlock()
		r.appendLog(h, attempt, "ssh authentication failed for %s", h)
		r.emitHostEvent(protocol.EventHostStatus, status)
		r.emitHostEvent(protocol.EventHostAuthFailed, failed)
		return status, nil
	}

	// The password verified: keep it in memory for the SSH master and the
	// upcoming stdio connections, and optionally persist it.
	r.askpass.setPassword(h, password)
	rememberFn := r.opts.RememberPassword
	if rememberFn == nil {
		rememberFn = storeKeychainPassword
	}
	r.mu.Unlock()

	var rememberErr error
	if remember {
		rememberErr = rememberFn(h, password)
	}

	r.mu.Lock()
	st = r.hosts[h]
	if r.closed || st == nil || st.attempt != attempt || !st.auth.Pending || st.auth.ChallengeID != challengeID {
		r.mu.Unlock()
		return protocol.HostStatus{}, &protocol.Error{Code: protocol.CodeConflict, Message: "password verification was superseded"}
	}
	resolved := hostAuthEvent{Host: h, Attempt: attempt, ChallengeID: challengeID, Kind: "password"}
	st.auth = protocol.HostAuth{Attempt: attempt}
	st.challenge = nil
	st.declined = false
	st.stopped = false
	flight, status, closedEv := r.launchFlightLocked(h, false, true)
	r.mu.Unlock()

	if rememberErr != nil {
		r.appendLog(h, flight.attempt, "could not store ssh password for %s: %v", h, rememberErr)
	}
	r.emitHostEvent(protocol.EventHostAuthResolved, resolved)
	if closedEv != nil {
		r.emitHostEvent(protocol.EventHostAuthClosed, closedEv)
	}
	r.emitHostEvent(protocol.EventHostStatus, status)
	go r.runFlight(h, flight)
	return status, nil
}

// CancelPassword declines a pending password challenge and marks the host as
// declined so heartbeat, prewarm and automatic reconnects never prompt again
// until an explicit hosts.connect.
func (r *Router) CancelPassword(host, challengeID string) (protocol.HostStatus, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostStatus{}, err
	}
	if strings.TrimSpace(challengeID) == "" {
		return protocol.HostStatus{}, protocol.Errorf(protocol.CodeInvalidParams, "challenge_id is required")
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return protocol.HostStatus{}, hostUnavailableError("disconnected", "host router is closed")
	}
	st := r.hosts[h]
	if st == nil || !st.auth.Pending || st.challenge == nil || st.auth.ChallengeID != challengeID ||
		st.challenge.id != challengeID || st.challenge.attempt != st.attempt {
		r.mu.Unlock()
		return protocol.HostStatus{}, &protocol.Error{Code: protocol.CodeConflict, Message: "password challenge is expired or does not match"}
	}
	attempt := st.attempt
	if st.verifyCancel != nil {
		st.verifyCancel()
		st.verifyCancel = nil
	}
	st.verifying = false
	st.challenge = nil
	st.declined = true
	st.stopped = false
	st.autoRetryDisabled = false
	st.state = protocol.HostStateFailed
	st.err = &protocol.HostError{
		Code:    protocol.CodeHostUnavailable,
		Message: fmt.Sprintf("ssh authentication for %s was cancelled", h),
		Reason:  "auth_cancelled",
	}
	st.auth = protocol.HostAuth{
		Pending:     false,
		ChallengeID: challengeID,
		Attempt:     attempt,
		Kind:        "password",
		Declined:    true,
	}
	st.progress = protocol.HostProgress{}
	status := r.statusLocked(h, st, true)
	r.mu.Unlock()

	r.appendLog(h, attempt, "ssh authentication cancelled for %s", h)
	r.emitHostEvent(protocol.EventHostAuthClosed, hostAuthEvent{
		Host:        h,
		Attempt:     attempt,
		ChallengeID: challengeID,
		Kind:        "password",
		Reason:      "cancelled",
	})
	r.emitHostEvent(protocol.EventHostStatus, status)
	return status, nil
}

// probeSSHPassword verifies a candidate password by opening a fresh SSH
// master. The master must not be reused here because a stale master would
// accept any password without actually testing it.
func (r *Router) probeSSHPassword(ctx context.Context, host, password string) error {
	cfg := readSSHConfig(r.opts.Settings)
	r.removeControlMaster(host)
	r.askpass.setPassword(host, password)
	if err := r.ensureSSHMaster(ctx, host, cfg); err != nil {
		r.askpass.clearPassword(host)
		return err
	}
	return nil
}

func authFailureReason(err error) string {
	if err == nil {
		return "auth_failed"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "permission denied"),
		strings.Contains(msg, "authentication failed"),
		strings.Contains(msg, "too many authentication failures"),
		strings.Contains(msg, "no supported authentication methods"):
		return "invalid_password"
	default:
		return "auth_failed"
	}
}
