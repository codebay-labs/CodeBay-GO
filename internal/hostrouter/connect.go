package hostrouter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func (r *Router) connectTimeout() time.Duration {
	if r.opts.ConnectTimeout > 0 {
		return r.opts.ConnectTimeout
	}
	return readSSHConfig(r.opts.Settings).connectTimeout
}

// launchFlightLocked starts a new attempt for host. r.mu must be held. The
// caller must emit any returned events and run the flight goroutine after
// unlocking.
func (r *Router) launchFlightLocked(host string, reconnect, explicit bool) (*connectFlight, protocol.HostStatus, *hostAuthEvent) {
	st := r.stateLocked(host)
	if st.flight != nil {
		st.flight.cancel()
	}
	if st.verifyCancel != nil {
		st.verifyCancel()
		st.verifyCancel = nil
	}
	st.verifying = false
	var closedEv *hostAuthEvent
	if st.auth.Pending && st.auth.ChallengeID != "" {
		closedEv = &hostAuthEvent{
			Host:        host,
			Attempt:     st.attempt,
			ChallengeID: st.auth.ChallengeID,
			Kind:        st.auth.Kind,
			Reason:      "replaced",
		}
	}
	st.attempt++
	st.auth = protocol.HostAuth{Attempt: st.attempt}
	st.challenge = nil
	st.declined = false
	st.stopped = false
	st.err = nil
	st.autoRetryDisabled = false
	st.progress = protocol.HostProgress{StartedAtMS: time.Now().UnixMilli()}
	if explicit {
		st.retryCount = 0
		st.nextRetry = time.Time{}
	}
	if reconnect {
		st.state = protocol.HostStateReconnecting
	} else {
		st.state = protocol.HostStateConnecting
	}
	ctx, cancel := context.WithCancel(r.ctx)
	flight := &connectFlight{attempt: st.attempt, done: make(chan struct{}), ctx: ctx, cancel: cancel}
	st.flight = flight
	r.wg.Add(1)
	status := r.statusLocked(host, st, true)
	return flight, status, closedEv
}

// ensureLink returns a live link for host, joining or starting an attempt. It
// never bypasses a declined/pending auth challenge.
func (r *Router) ensureLink(ctx context.Context, host string) (*hostLink, error) {
	h, err := ValidateHost(host)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()}
	}
	r.startLoops()
	for {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return nil, hostUnavailableError("disconnected", "host router is closed")
		}
		if r.opts.KnownHosts != nil && !r.isKnownLocked(h) {
			r.mu.Unlock()
			return nil, hostUnavailableError("not_configured", fmt.Sprintf("host %q is not configured", h))
		}
		if r.disabledHosts[h] {
			st := r.stateLocked(h)
			st.state = protocol.HostStateDisabled
			st.err = disabledError(h)
			r.mu.Unlock()
			return nil, hostUnavailableError("disabled", fmt.Sprintf("remote host %s is disabled", h))
		}
		st := r.stateLocked(h)
		r.knownHosts[h] = struct{}{}
		if st.link != nil && !st.link.dead.Load() {
			link := st.link
			r.mu.Unlock()
			return link, nil
		}
		if st.declined {
			r.mu.Unlock()
			return nil, hostUnavailableError("auth_cancelled", fmt.Sprintf("ssh authentication for %s was cancelled", h))
		}
		if st.auth.Pending {
			r.mu.Unlock()
			return nil, hostUnavailableError("auth_required", fmt.Sprintf("ssh password required for %s", h))
		}
		if st.stopped {
			r.mu.Unlock()
			return nil, hostUnavailableError("disconnected", fmt.Sprintf("remote host %s is disconnected", h))
		}
		if st.flight == nil && (st.autoRetryDisabled || (st.state == protocol.HostStateFailed && time.Now().Before(st.nextRetry))) {
			reason := "connect_failed"
			message := fmt.Sprintf("remote host %s is unavailable", h)
			if st.err != nil {
				if st.err.Reason != "" {
					reason = st.err.Reason
				}
				message = st.err.Message
			}
			r.mu.Unlock()
			return nil, hostUnavailableError(reason, message)
		}
		if flight := st.flight; flight != nil {
			attempt := st.attempt
			r.mu.Unlock()
			select {
			case <-flight.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			r.mu.Lock()
			st2 := r.hosts[h]
			if st2 == nil || st2.attempt != attempt {
				r.mu.Unlock()
				continue
			}
			if st2.link != nil && !st2.link.dead.Load() {
				link := st2.link
				r.mu.Unlock()
				return link, nil
			}
			if st2.declined {
				r.mu.Unlock()
				return nil, hostUnavailableError("auth_cancelled", fmt.Sprintf("ssh authentication for %s was cancelled", h))
			}
			if st2.auth.Pending {
				r.mu.Unlock()
				return nil, hostUnavailableError("auth_required", fmt.Sprintf("ssh password required for %s", h))
			}
			reason := "connect_failed"
			message := fmt.Sprintf("remote host %s is unavailable", h)
			if st2.err != nil {
				if st2.err.Reason != "" {
					reason = st2.err.Reason
				}
				message = st2.err.Message
			}
			if flight.err != nil {
				var pe *protocol.Error
				if errors.As(flight.err, &pe) {
					message = pe.Message
					if pe.Code == protocol.CodeHostUnavailable {
						if data, ok := pe.Data.(map[string]any); ok {
							if rs, ok := data["reason"].(string); ok && rs != "" {
								reason = rs
							}
						}
					}
				} else if message == fmt.Sprintf("remote host %s is unavailable", h) {
					message = flight.err.Error()
				}
			}
			r.mu.Unlock()
			return nil, hostUnavailableError(reason, message)
		}
		flight, status, closedEv := r.launchFlightLocked(h, false, false)
		r.mu.Unlock()
		if closedEv != nil {
			r.emitHostEvent(protocol.EventHostAuthClosed, closedEv)
		}
		r.emitHostEvent(protocol.EventHostStatus, status)
		go r.runFlight(h, flight)
	}
}

// runFlight executes one connection attempt and commits its outcome only if
// the attempt is still current. All callbacks capture attempt.
func (r *Router) runFlight(host string, flight *connectFlight) {
	defer r.wg.Done()
	defer flight.cancel()
	attempt := flight.attempt

	r.mu.Lock()
	st := r.hosts[host]
	if r.closed || st == nil || st.attempt != attempt || st.flight != flight {
		r.mu.Unlock()
		flight.err = errors.New("connection attempt superseded")
		close(flight.done)
		return
	}
	router := r.routerLocked(host)
	r.mu.Unlock()

	r.appendLog(host, attempt, "connecting to %s", host)
	r.reportProgress(host, attempt, 0.05, "connecting")

	parentCtx := flight.ctx
	if parentCtx == nil {
		parentCtx = r.ctx
	}
	budget := r.connectTimeout()
	// A component upgrade has its own bounded transfer/install budget. It
	// must not consume the SSH handshake window and start another upload.
	if r.opts.DialHost == nil {
		budget += remoteUpgradeAllowance
	}
	ctx, cancel := context.WithTimeout(parentCtx, budget)
	defer cancel()

	var dial func() (*ipc.Client, error)
	var cleanup func()
	var err error
	if r.opts.DialHost != nil {
		dial, cleanup, err = r.opts.DialHost(ctx, host)
	} else {
		dial, cleanup, err = r.connectHost(ctx, host, attempt, func(progress protocol.HostProgress) {
			r.reportHostProgress(host, attempt, progress)
		})
	}
	var link *hostLink
	if err == nil {
		r.reportProgress(host, attempt, 0.9, "handshake")
		helloCtx, helloCancel := context.WithTimeout(ctx, min(r.connectTimeout(), 30*time.Second))
		link, err = openHostLink(helloCtx, host, attempt, router, dial, cleanup, r.handleRemoteEvent, r.onLinkDead)
		helloCancel()
	}

	r.mu.Lock()
	st = r.hosts[host]
	if r.closed || st == nil || st.attempt != attempt || st.flight != flight {
		r.mu.Unlock()
		if link != nil {
			link.Close()
		} else if cleanup != nil {
			cleanup()
		}
		flight.err = errors.New("connection attempt superseded")
		close(flight.done)
		return
	}
	if st.declined || st.stopped {
		if link != nil {
			link.Close()
		} else if cleanup != nil {
			cleanup()
		}
		st.flight = nil
		st.progress = protocol.HostProgress{}
		status := r.statusLocked(host, st, true)
		flight.err = context.Canceled
		close(flight.done)
		r.mu.Unlock()
		r.emitHostEvent(protocol.EventHostStatus, status)
		return
	}
	if errors.Is(err, ErrPasswordRequired) {
		r.challengeSeq++
		challengeID := fmt.Sprintf("pw-%d-%d", attempt, r.challengeSeq)
		st.challenge = &passwordChallenge{id: challengeID, attempt: attempt}
		st.auth = protocol.HostAuth{
			Pending:     true,
			ChallengeID: challengeID,
			Attempt:     attempt,
			Kind:        "password",
		}
		st.state = protocol.HostStateFailed
		st.err = &protocol.HostError{
			Code:    protocol.CodeHostUnavailable,
			Message: fmt.Sprintf("ssh password required for %s", host),
			Reason:  "auth_required",
		}
		st.progress = protocol.HostProgressForPhase(0.1, protocol.HostPhaseSSH)
		st.flight = nil
		flight.err = ErrPasswordRequired
		status := r.statusLocked(host, st, true)
		close(flight.done)
		r.mu.Unlock()
		r.appendLog(host, attempt, "ssh password required for %s", host)
		r.emitHostEvent(protocol.EventHostStatus, status)
		r.emitHostEvent(protocol.EventHostAuthRequired, hostAuthEvent{
			Host:        host,
			Attempt:     attempt,
			ChallengeID: challengeID,
			Kind:        "password",
		})
		return
	}
	if err != nil {
		if r.ctx.Err() != nil {
			st.flight = nil
			flight.err = r.ctx.Err()
			close(flight.done)
			r.mu.Unlock()
			return
		}
		reason := classifyConnectFailure(err)
		st.state = protocol.HostStateFailed
		st.err = &protocol.HostError{Code: protocol.CodeHostUnavailable, Message: err.Error(), Reason: reason}
		st.auth = protocol.HostAuth{Attempt: attempt}
		st.challenge = nil
		st.autoRetryDisabled = isPermanentSSHError(err)
		st.retryCount++
		st.nextRetry = time.Now().Add(r.reconnectBackoff(st.retryCount))
		st.flight = nil
		st.progress = protocol.HostProgress{}
		flight.err = err
		status := r.statusLocked(host, st, true)
		close(flight.done)
		r.mu.Unlock()
		r.appendLog(host, attempt, "connect failed: %v", err)
		r.emitHostEvent(protocol.EventHostStatus, status)
		return
	}

	tunnel, tunnelErr := r.startTunnelLocked(host, link)
	st.link = link
	st.state = protocol.HostStateConnected
	st.err = nil
	st.auth = protocol.HostAuth{}
	st.challenge = nil
	st.declined = false
	st.stopped = false
	st.autoRetryDisabled = false
	st.retryCount = 0
	st.nextRetry = time.Time{}
	st.progress = protocol.HostProgressForPhase(1, protocol.HostPhaseReady)
	st.tunnel = tunnel
	st.flight = nil
	flight.link = link
	flight.err = nil
	status := r.statusLocked(host, st, true)
	close(flight.done)
	r.mu.Unlock()

	r.appendLog(host, attempt, "connected to %s", host)
	if tunnelErr != nil {
		r.appendLog(host, attempt, "local tunnel unavailable: %v", tunnelErr)
	}
	r.emitHostEvent(protocol.EventHostStatus, status)
	r.emitHostEvent(protocol.EventHostProgress, hostProgressEventFrom(host, attempt, protocol.HostProgressForPhase(1, protocol.HostPhaseReady)))
}

// onLinkDead handles a dropped link or a failed liveness probe. It ignores
// stale links and never reconnects a host whose auth challenge was cancelled.
func (r *Router) onLinkDead(host string, link *hostLink) {
	if link == nil {
		return
	}
	r.mu.Lock()
	st := r.hosts[host]
	if r.closed || st == nil || st.link != link {
		r.mu.Unlock()
		link.Close()
		return
	}
	st.link = nil
	tunnel := st.tunnel
	st.tunnel = nil
	r.mu.Unlock()

	link.Close()
	if tunnel != nil {
		tunnel.Close()
	}

	r.mu.Lock()
	st = r.hosts[host]
	if r.closed || st == nil || st.attempt != link.attempt {
		r.mu.Unlock()
		return
	}
	st.attempt++
	newAttempt := st.attempt
	st.auth = protocol.HostAuth{Attempt: newAttempt}
	st.challenge = nil
	st.progress = protocol.HostProgress{}
	st.flight = nil
	if r.disabledHosts[host] {
		st.state = protocol.HostStateDisabled
		st.err = disabledError(host)
		status := r.statusLocked(host, st, true)
		r.mu.Unlock()
		r.emitHostEvent(protocol.EventHostStatus, status)
		return
	}
	if st.stopped || st.declined {
		status := r.statusLocked(host, st, true)
		r.mu.Unlock()
		r.emitHostEvent(protocol.EventHostStatus, status)
		return
	}
	st.state = protocol.HostStateReconnecting
	st.err = &protocol.HostError{
		Code:    protocol.CodeHostUnavailable,
		Message: fmt.Sprintf("remote host %s disconnected", host),
		Reason:  "disconnected",
	}
	st.retryCount++
	st.nextRetry = time.Now().Add(r.reconnectBackoff(st.retryCount))
	reconnect := r.opts.PulseInterval > 0 && !st.autoRetryDisabled
	expected := newAttempt
	delay := r.opts.ReconnectDelay
	if delay < 0 {
		delay = 0
	}
	if reconnect {
		r.wg.Add(1)
	}
	status := r.statusLocked(host, st, true)
	r.mu.Unlock()

	r.appendLog(host, newAttempt, "connection to %s lost", host)
	r.emitHostEvent(protocol.EventHostStatus, status)
	if !reconnect {
		return
	}
	go func() {
		defer r.wg.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-r.ctx.Done():
			return
		case <-timer.C:
		}
		r.mu.Lock()
		st := r.hosts[host]
		if r.closed || st == nil || st.attempt != expected || st.state != protocol.HostStateReconnecting ||
			st.link != nil || st.flight != nil || st.declined || st.stopped || st.auth.Pending || r.disabledHosts[host] {
			r.mu.Unlock()
			return
		}
		flight, status, closedEv := r.launchFlightLocked(host, true, false)
		r.mu.Unlock()
		if closedEv != nil {
			r.emitHostEvent(protocol.EventHostAuthClosed, closedEv)
		}
		r.emitHostEvent(protocol.EventHostStatus, status)
		go r.runFlight(host, flight)
	}()
}

func (r *Router) reconnectBackoff(attempt int) time.Duration {
	base := r.opts.PulseInterval
	if base <= 0 {
		base = 15 * time.Second
	}
	maxDelay := 4 * base
	if maxDelay < 60*time.Second {
		maxDelay = 60 * time.Second
	}
	delay := base
	for i := 1; i < attempt; i++ {
		if delay >= maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}

func (r *Router) pulseLoop() {
	defer r.wg.Done()
	ticker := time.NewTicker(r.opts.PulseInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
			r.pulseOnce()
		}
	}
}

func (r *Router) pulseOnce() {
	r.mu.Lock()
	links := make(map[string]*hostLink, len(r.hosts))
	for h, st := range r.hosts {
		if st.link != nil {
			links[h] = st.link
		}
	}
	r.mu.Unlock()
	for h, link := range links {
		if link.alive() {
			continue
		}
		r.onLinkDead(h, link)
	}

	now := time.Now()
	type launch struct {
		host   string
		flight *connectFlight
		status protocol.HostStatus
		closed *hostAuthEvent
	}
	var due []launch
	r.mu.Lock()
	for h, st := range r.hosts {
		if r.closed || r.disabledHosts[h] || !r.isKnownLocked(h) || st.link != nil || st.flight != nil {
			continue
		}
		if _, ok := r.knownHosts[h]; !ok {
			continue
		}
		if st.declined || st.auth.Pending || st.stopped || st.autoRetryDisabled {
			continue
		}
		if st.state != protocol.HostStateFailed && st.state != protocol.HostStateReconnecting {
			continue
		}
		if !st.nextRetry.IsZero() && now.Before(st.nextRetry) {
			continue
		}
		flight, status, closedEv := r.launchFlightLocked(h, true, false)
		due = append(due, launch{host: h, flight: flight, status: status, closed: closedEv})
	}
	r.mu.Unlock()
	for _, d := range due {
		if d.closed != nil {
			r.emitHostEvent(protocol.EventHostAuthClosed, d.closed)
		}
		r.emitHostEvent(protocol.EventHostStatus, d.status)
		go r.runFlight(d.host, d.flight)
	}
}

// getLink returns the live link for host, if any.
func (r *Router) getLink(host string) *hostLink {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.hosts[host]
	if st == nil || st.link == nil || st.link.dead.Load() {
		return nil
	}
	return st.link
}

// Prewarm asynchronously opens links for channel hosts. Cancelled auth
// challenges and stopped hosts are never retried by prewarm.
func (r *Router) Prewarm(hosts []string) {
	r.startLoops()
	seen := map[string]bool{}
	for _, raw := range hosts {
		h, err := ValidateHost(raw)
		if err != nil || seen[h] {
			continue
		}
		seen[h] = true
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		if r.disabledHosts[h] || (r.opts.KnownHosts != nil && !r.isKnownLocked(h)) {
			r.mu.Unlock()
			continue
		}
		r.knownHosts[h] = struct{}{}
		st := r.stateLocked(h)
		if st.link != nil && !st.link.dead.Load() {
			r.mu.Unlock()
			continue
		}
		if st.flight != nil || st.declined || st.auth.Pending || st.stopped || st.autoRetryDisabled || time.Now().Before(st.nextRetry) {
			r.mu.Unlock()
			continue
		}
		flight, status, closedEv := r.launchFlightLocked(h, false, false)
		r.mu.Unlock()
		if closedEv != nil {
			r.emitHostEvent(protocol.EventHostAuthClosed, closedEv)
		}
		r.emitHostEvent(protocol.EventHostStatus, status)
		go r.runFlight(h, flight)
	}
}

// Connect explicitly connects host, clearing any declined/stopped state and
// starting a fresh attempt. It waits until the attempt reaches connected,
// auth pending or failed.
func (r *Router) Connect(ctx context.Context, host string) (protocol.HostStatus, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostStatus{}, err
	}
	r.startLoops()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return protocol.HostStatus{}, hostUnavailableError("disconnected", "host router is closed")
	}
	if !r.isKnownLocked(h) {
		r.mu.Unlock()
		return protocol.HostStatus{}, hostUnavailableError("not_configured", fmt.Sprintf("host %q is not configured", h))
	}
	st := r.stateLocked(h)
	r.knownHosts[h] = struct{}{}
	if r.disabledHosts[h] {
		st.state = protocol.HostStateDisabled
		st.err = disabledError(h)
		status := r.statusLocked(h, st, true)
		r.mu.Unlock()
		r.emitHostEvent(protocol.EventHostStatus, status)
		return status, nil
	}
	if st.link != nil && !st.link.dead.Load() {
		status := r.statusLocked(h, st, true)
		r.mu.Unlock()
		return status, nil
	}
	if st.flight != nil && !st.auth.Pending && !st.declined && !st.stopped {
		flight := st.flight
		r.mu.Unlock()
		return r.waitFlight(ctx, h, flight)
	}
	flight, status, closedEv := r.launchFlightLocked(h, false, true)
	r.mu.Unlock()
	if closedEv != nil {
		r.emitHostEvent(protocol.EventHostAuthClosed, closedEv)
	}
	r.emitHostEvent(protocol.EventHostStatus, status)
	go r.runFlight(h, flight)
	return r.waitFlight(ctx, h, flight)
}

// Retry is an explicit user retry and behaves like Connect.
func (r *Router) Retry(ctx context.Context, host string) (protocol.HostStatus, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostStatus{}, err
	}
	r.mu.Lock()
	r.revokeDataLocked(h)
	r.mu.Unlock()
	return r.Connect(ctx, h)
}

func (r *Router) waitFlight(ctx context.Context, host string, flight *connectFlight) (protocol.HostStatus, error) {
	select {
	case <-flight.done:
	case <-ctx.Done():
		r.mu.Lock()
		status := r.statusLocked(host, r.hosts[host], true)
		r.mu.Unlock()
		return status, ctx.Err()
	}
	r.mu.Lock()
	status := r.statusLocked(host, r.hosts[host], true)
	r.mu.Unlock()
	return status, nil
}

// Disconnect tears down the link and tunnel for host and suppresses automatic
// reconnection until an explicit Connect or Retry.
func (r *Router) Disconnect(host string) (protocol.HostStatus, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostStatus{}, err
	}
	r.mu.Lock()
	r.revokeDataLocked(h)
	st := r.stateLocked(h)
	var flight *connectFlight
	var link *hostLink
	var tunnel *hostTunnel
	var closedEv *hostAuthEvent
	if st.auth.Pending && st.auth.ChallengeID != "" {
		closedEv = &hostAuthEvent{
			Host:        h,
			Attempt:     st.attempt,
			ChallengeID: st.auth.ChallengeID,
			Kind:        st.auth.Kind,
			Reason:      "cancelled",
		}
	}
	if st.flight != nil {
		flight = st.flight
		st.flight = nil
	}
	if st.verifyCancel != nil {
		st.verifyCancel()
		st.verifyCancel = nil
	}
	st.verifying = false
	delete(r.knownHosts, h)
	if st.link != nil {
		link = st.link
		st.link = nil
	}
	if st.tunnel != nil {
		tunnel = st.tunnel
		st.tunnel = nil
	}
	st.attempt++
	st.state = protocol.HostStateDisconnected
	st.err = nil
	st.auth = protocol.HostAuth{Attempt: st.attempt}
	st.challenge = nil
	st.declined = false
	st.stopped = true
	st.autoRetryDisabled = false
	st.progress = protocol.HostProgress{}
	st.retryCount = 0
	st.nextRetry = time.Time{}
	attempt := st.attempt
	status := r.statusLocked(h, st, true)
	r.mu.Unlock()

	// Terminal state is committed before closing transport resources.
	if flight != nil {
		flight.cancel()
	}
	if tunnel != nil {
		tunnel.Close()
	}
	if link != nil {
		link.Close()
	}
	r.appendLog(h, attempt, "disconnected from %s", h)
	if closedEv != nil {
		r.emitHostEvent(protocol.EventHostAuthClosed, closedEv)
	}
	r.emitHostEvent(protocol.EventHostStatus, status)
	return status, nil
}

// Probe checks SSH reachability without creating a persistent connection or a
// password challenge.
func (r *Router) Probe(ctx context.Context, host string) (protocol.HostsProbeResult, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostsProbeResult{}, err
	}
	result := protocol.HostsProbeResult{Host: h}
	cfg := readSSHConfig(r.opts.Settings)
	timeout := cfg.connectTimeout
	if timeout > 15*time.Second {
		timeout = 15 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r.askpass.preload(h)
	if err := r.ensureSSHMaster(probeCtx, h, cfg); err != nil {
		if sshNeedsPassword(err.Error()) {
			r.askpass.clearPassword(h)
			if pw := loadKeychainPassword(h); pw != "" {
				r.askpass.setPassword(h, pw)
				if retryErr := r.ensureSSHMaster(probeCtx, h, cfg); retryErr == nil {
					err = nil
				} else {
					err = retryErr
				}
			}
		}
		if err != nil {
			if sshNeedsPassword(err.Error()) {
				r.askpass.clearPassword(h)
				result.Error = "ssh password required"
			} else {
				result.Error = err.Error()
			}
			return result, nil
		}
	}
	out, err := r.sshOutputRetry(probeCtx, h, cfg, `uname -m; uname -s; printf '%s\n' "$HOME"`)
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) > 0 {
		result.Arch = linuxArchFromUname(lines[0])
	}
	if len(lines) > 1 {
		result.Platform = strings.TrimSpace(lines[1])
	}
	if len(lines) > 2 {
		result.Home = strings.TrimSpace(lines[2])
	}
	result.OK = true
	return result, nil
}

func classifyConnectFailure(err error) string {
	if err == nil {
		return "connect_failed"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, errRemoteUpgradeBlocked):
		return "upgrade_blocked"
	case errors.Is(err, errComponentUploadStalled):
		return "upload_stalled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case strings.Contains(msg, "host key verification failed"), strings.Contains(msg, "remote host identification has changed"):
		return "host_key_failed"
	case strings.Contains(msg, "connection refused"):
		return "ssh_refused"
	case strings.Contains(msg, "probe remote architecture"), strings.Contains(msg, "unsupported remote architecture"):
		return "architecture_failed"
	case strings.Contains(msg, "check staged remote component"), strings.Contains(msg, "upload remote daemon"), strings.Contains(msg, "uploaded component checksum"), strings.Contains(msg, "verify uploaded component"), strings.Contains(msg, "install remote daemon"), strings.Contains(msg, "missing bundled linux daemon"):
		return "component_failed"
	case strings.Contains(msg, "permission denied"),
		strings.Contains(msg, "too many authentication failures"),
		strings.Contains(msg, "no supported authentication methods"):
		return "auth_failed"
	case strings.Contains(msg, "stdio handshake"),
		strings.Contains(msg, "connect remote"),
		strings.Contains(msg, "install remote daemon"),
		strings.Contains(msg, "missing bundled linux daemon"),
		strings.Contains(msg, "remote daemon"):
		return "daemon_unreachable"
	default:
		return "connect_failed"
	}
}

func isPermanentSSHError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "host key verification failed") ||
		strings.Contains(msg, "remote host identification has changed")
}

// ConnectAutomatic joins an existing flight or honors the host's retry window.
// Only the explicit Connect/Retry RPC can clear a failure backoff.
func (r *Router) ConnectAutomatic(ctx context.Context, host string) (protocol.HostStatus, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostStatus{}, err
	}
	_, err = r.ensureLink(ctx, h)
	status, statusErr := r.StatusOf(h)
	if statusErr != nil {
		return protocol.HostStatus{}, statusErr
	}
	if status.Auth.Pending || status.Disabled || status.Auth.Declined || status.State == protocol.HostStateFailed || status.State == protocol.HostStateReconnecting {
		return status, nil
	}
	return status, err
}
