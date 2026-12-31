package hostrouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func fakeDialHost(fake *fakeRemoteDaemon) func(context.Context, string) (func() (*ipc.Client, error), func(), error) {
	return func(context.Context, string) (func() (*ipc.Client, error), func(), error) {
		return fake.dial, nil, nil
	}
}

type recordedHostEvent struct {
	kind    string
	payload any
}

type hostEventRecorder struct {
	mu     sync.Mutex
	events []recordedHostEvent
}

func (r *hostEventRecorder) on(kind string, payload any) {
	r.mu.Lock()
	r.events = append(r.events, recordedHostEvent{kind: kind, payload: payload})
	r.mu.Unlock()
}

func (r *hostEventRecorder) snapshot() []recordedHostEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedHostEvent(nil), r.events...)
}

func (r *hostEventRecorder) count(kind string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, ev := range r.events {
		if ev.kind == kind {
			n++
		}
	}
	return n
}

func (r *hostEventRecorder) payloads(kind string) []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []any
	for _, ev := range r.events {
		if ev.kind == kind {
			out = append(out, ev.payload)
		}
	}
	return out
}

func hostUnavailableReason(err error) string {
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeHostUnavailable {
		return ""
	}
	data, _ := pe.Data.(map[string]any)
	reason, _ := data["reason"].(string)
	return reason
}

// passwordGate simulates the SSH transport: connections are refused with
// ErrPasswordRequired until a probe accepts the configured password.
type passwordGate struct {
	password string

	mu       sync.Mutex
	verified bool
	dials    atomic.Int64
}

func (g *passwordGate) dial(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
	g.dials.Add(1)
	g.mu.Lock()
	verified := g.verified
	g.mu.Unlock()
	if !verified {
		return nil, nil, fmt.Errorf("%w: Permission denied (publickey,password)", ErrPasswordRequired)
	}
	return nil, nil, nil
}

func (g *passwordGate) probe(_ context.Context, _, password string) error {
	if password != g.password {
		return errors.New("ssh: Permission denied (publickey,password)")
	}
	g.mu.Lock()
	g.verified = true
	g.mu.Unlock()
	return nil
}

type passwordTestEnv struct {
	router    *Router
	fake      *fakeRemoteDaemon
	rec       *hostEventRecorder
	gate      *passwordGate
	remember  [][2]string
	remMu     sync.Mutex
	rememberF func(host, password string) error
}

func newPasswordTestEnv(t *testing.T, host string, pulse time.Duration) *passwordTestEnv {
	t.Helper()
	env := &passwordTestEnv{
		fake: newFakeRemoteDaemon(),
		rec:  &hostEventRecorder{},
		gate: &passwordGate{password: "secret-pw"},
	}
	env.router = New(Options{
		OnHostEvent:    env.rec.on,
		PulseInterval:  pulse,
		ReconnectDelay: 10 * time.Millisecond,
		ConnectTimeout: 2 * time.Second,
		DialHost: func(ctx context.Context, h string) (func() (*ipc.Client, error), func(), error) {
			dial, cleanup, err := env.gate.dial(ctx, h)
			if err != nil {
				return nil, nil, err
			}
			_ = dial
			return env.fake.dial, cleanup, nil
		},
		AuthProbe: env.gate.probe,
		RememberPassword: func(h, pw string) error {
			if env.rememberF != nil {
				return env.rememberF(h, pw)
			}
			env.remMu.Lock()
			env.remember = append(env.remember, [2]string{h, pw})
			env.remMu.Unlock()
			return nil
		},
	})
	t.Cleanup(env.router.Close)
	if err := env.router.AddKnownHost(host); err != nil {
		t.Fatalf("AddKnownHost: %v", err)
	}
	return env
}

func (env *passwordTestEnv) skipPassword() {
	env.gate.mu.Lock()
	env.gate.verified = true
	env.gate.mu.Unlock()
}

func (env *passwordTestEnv) remembered() [][2]string {
	env.remMu.Lock()
	defer env.remMu.Unlock()
	return append([][2]string(nil), env.remember...)
}

func TestPasswordChallengeRetrySuccessAndRemember(t *testing.T) {
	const host = "pwbox"
	env := newPasswordTestEnv(t, host, -1)
	ctx := context.Background()

	status, err := env.router.Connect(ctx, host)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if status.Connected || status.Auth.Pending == false || status.Auth.Kind != "password" {
		t.Fatalf("pending status = %+v", status)
	}
	challenge := status.Auth.ChallengeID
	if challenge == "" || status.Auth.Attempt != status.Attempt || status.Attempt != 1 {
		t.Fatalf("challenge/attempt = %+v (status attempt %d)", status.Auth, status.Attempt)
	}
	if status.Error == nil || status.Error.Reason != "auth_required" {
		t.Fatalf("pending error = %+v", status.Error)
	}
	waitUntil(t, "auth.required event", func() bool { return env.rec.count(protocol.EventHostAuthRequired) == 1 })
	required := env.rec.payloads(protocol.EventHostAuthRequired)[0].(hostAuthEvent)
	if required.Host != host || required.Attempt != 1 || required.ChallengeID != challenge || required.Kind != "password" {
		t.Fatalf("auth.required payload = %+v", required)
	}

	// A pending challenge must never answer data-plane calls.
	if _, err := env.router.CallHost(ctx, host, "test.echo", json.RawMessage(`{"value":"x"}`)); hostUnavailableReason(err) != "auth_required" {
		t.Fatalf("CallHost while pending: %v (reason %q)", err, hostUnavailableReason(err))
	}

	// Wrong challenge id is rejected with conflict.
	if _, err := env.router.SetPassword(ctx, host, "pw-expired", "secret-pw", false); err == nil {
		t.Fatal("SetPassword accepted a mismatched challenge id")
	} else if pe, ok := err.(*protocol.Error); !ok || pe.Code != protocol.CodeConflict {
		t.Fatalf("mismatched challenge error = %v, want conflict", err)
	}

	// Wrong password keeps the same challenge open for retry.
	badStatus, err := env.router.SetPassword(ctx, host, challenge, "wrong-pw", true)
	if err != nil {
		t.Fatalf("SetPassword wrong password: %v", err)
	}
	if !badStatus.Auth.Pending || badStatus.Auth.ChallengeID != challenge || badStatus.Auth.Attempt != 1 || badStatus.Attempt != 1 {
		t.Fatalf("after failed password: %+v", badStatus)
	}
	if badStatus.Error == nil || badStatus.Error.Reason != "auth_failed" {
		t.Fatalf("after failed password error = %+v", badStatus.Error)
	}
	failed := env.rec.payloads(protocol.EventHostAuthFailed)
	if len(failed) != 1 {
		t.Fatalf("auth.failed events = %d", len(failed))
	}
	fev := failed[0].(hostAuthEvent)
	if fev.Host != host || fev.Attempt != 1 || fev.ChallengeID != challenge || fev.Reason != "invalid_password" {
		t.Fatalf("auth.failed payload = %+v", fev)
	}
	if got := env.remembered(); len(got) != 0 {
		t.Fatalf("remembered password after failed attempt: %v", got)
	}
	if got := env.gate.dials.Load(); got != 1 {
		t.Fatalf("dials after failed password = %d, want 1 (no new attempt)", got)
	}

	// Retrying the same challenge with the right password resolves it and
	// starts a fresh attempt.
	status, err = env.router.SetPassword(ctx, host, challenge, "secret-pw", true)
	if err != nil {
		t.Fatalf("SetPassword correct password: %v", err)
	}
	if status.Attempt != 2 || status.Auth.Pending || status.Auth.Declined {
		t.Fatalf("status after accepting password = %+v", status)
	}
	waitUntil(t, "connected after password", func() bool {
		st, err := env.router.StatusOf(host)
		return err == nil && st.Connected
	})
	resolved := env.rec.payloads(protocol.EventHostAuthResolved)
	if len(resolved) != 1 {
		t.Fatalf("auth.resolved events = %d", len(resolved))
	}
	rev := resolved[0].(hostAuthEvent)
	if rev.Host != host || rev.Attempt != 1 || rev.ChallengeID != challenge || rev.Kind != "password" {
		t.Fatalf("auth.resolved payload = %+v", rev)
	}
	if got := env.remembered(); len(got) != 1 || got[0] != [2]string{host, "secret-pw"} {
		t.Fatalf("remembered = %v", got)
	}
	if got := env.router.askpass.passwordFor(host); got != "secret-pw" {
		t.Fatalf("askpass cached password = %q, want secret-pw", got)
	}
	if n := env.rec.count(protocol.EventHostAuthRequired); n != 1 {
		t.Fatalf("auth.required count = %d, want 1 (no re-prompt after success)", n)
	}

	// Data-plane calls now flow over the link.
	raw, err := env.router.CallHost(ctx, host, "test.echo", json.RawMessage(`{"value":"hello"}`))
	if err != nil {
		t.Fatalf("CallHost after connect: %v", err)
	}
	if string(raw) != `{"value":"hello"}` {
		t.Fatalf("CallHost result = %s", raw)
	}

	// Connection logs are exposed through Log and host.log events.
	waitUntil(t, "host.log event", func() bool { return env.rec.count(protocol.EventHostLog) > 0 })
	logRes, err := env.router.Log(host, 0)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	joined := strings.Join(logRes.Lines, "\n")
	if !strings.Contains(joined, "ssh password required") || !strings.Contains(joined, "connected to "+host) {
		t.Fatalf("log lines = %q", joined)
	}
	status = mustStatus(t, env.router, host)
	if status.State != protocol.HostStateConnected || status.Progress.Step != "ready" || status.Progress.Frac != 1 {
		t.Fatalf("connected status = %+v", status)
	}
}

func mustStatus(t *testing.T, r *Router, host string) protocol.HostStatus {
	t.Helper()
	st, err := r.StatusOf(host)
	if err != nil {
		t.Fatalf("StatusOf(%s): %v", host, err)
	}
	return st
}

func TestPasswordRememberVariants(t *testing.T) {
	cases := []struct {
		name        string
		remember    bool
		rememberErr error
		wantCalled  bool
		wantLog     string
	}{
		{name: "remember stored", remember: true, wantCalled: true},
		{name: "remember disabled", remember: false, wantCalled: false},
		{name: "remember failure still connects", remember: true, rememberErr: errors.New("keychain locked"), wantCalled: true, wantLog: "could not store ssh password"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := fmt.Sprintf("rembox-%d", i)
			env := newPasswordTestEnv(t, host, -1)
			var called atomic.Int32
			env.rememberF = func(_, _ string) error {
				called.Add(1)
				return tc.rememberErr
			}
			ctx := context.Background()
			status, err := env.router.Connect(ctx, host)
			if err != nil {
				t.Fatalf("Connect: %v", err)
			}
			status, err = env.router.SetPassword(ctx, host, status.Auth.ChallengeID, "secret-pw", tc.remember)
			if err != nil {
				t.Fatalf("SetPassword: %v", err)
			}
			if status.Attempt != 2 {
				t.Fatalf("attempt = %d, want 2", status.Attempt)
			}
			waitUntil(t, "connected", func() bool {
				st, err := env.router.StatusOf(host)
				return err == nil && st.Connected
			})
			if got := called.Load() == 1; got != tc.wantCalled {
				t.Fatalf("remember callback called = %v, want %v", got, tc.wantCalled)
			}
			logRes, err := env.router.Log(host, 0)
			if err != nil {
				t.Fatalf("Log: %v", err)
			}
			if tc.wantLog != "" && !strings.Contains(logRes.Text, tc.wantLog) {
				t.Fatalf("log = %q, want %q", logRes.Text, tc.wantLog)
			}
		})
	}
}

func TestCancelPasswordSuppressesAutoReprompt(t *testing.T) {
	const host = "cancelbox"
	env := newPasswordTestEnv(t, host, 20*time.Millisecond)
	ctx := context.Background()

	status, err := env.router.Connect(ctx, host)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	challenge := status.Auth.ChallengeID
	if !status.Auth.Pending || challenge == "" {
		t.Fatalf("expected pending challenge, got %+v", status)
	}
	waitUntil(t, "auth.required", func() bool { return env.rec.count(protocol.EventHostAuthRequired) == 1 })
	dialsBefore := env.gate.dials.Load()

	cancelled, err := env.router.CancelPassword(host, challenge)
	if err != nil {
		t.Fatalf("CancelPassword: %v", err)
	}
	if cancelled.Connected || !cancelled.Auth.Declined || cancelled.Auth.Pending || cancelled.Auth.ChallengeID != challenge {
		t.Fatalf("cancelled status = %+v", cancelled)
	}
	if cancelled.Error == nil || cancelled.Error.Reason != "auth_cancelled" {
		t.Fatalf("cancelled error = %+v", cancelled.Error)
	}
	closed := env.rec.payloads(protocol.EventHostAuthClosed)
	if len(closed) != 1 {
		t.Fatalf("auth.closed events = %d", len(closed))
	}
	cev := closed[0].(hostAuthEvent)
	if cev.Host != host || cev.Attempt != 1 || cev.ChallengeID != challenge || cev.Reason != "cancelled" {
		t.Fatalf("auth.closed payload = %+v", cev)
	}

	// Data-plane calls, prewarm and heartbeat must not reconnect or re-prompt.
	if _, err := env.router.CallHost(ctx, host, "test.echo", json.RawMessage(`{}`)); hostUnavailableReason(err) != "auth_cancelled" {
		t.Fatalf("CallHost after cancel: %v", err)
	}
	env.router.Prewarm([]string{host})
	time.Sleep(120 * time.Millisecond)

	if got := env.gate.dials.Load(); got != dialsBefore {
		t.Fatalf("dials after cancel = %d, want %d", got, dialsBefore)
	}
	if n := env.rec.count(protocol.EventHostAuthRequired); n != 1 {
		t.Fatalf("auth.required after cancel = %d, want 1", n)
	}
	if n := env.rec.count(protocol.EventHostAuthFailed); n != 0 {
		t.Fatalf("auth.failed after cancel = %d, want 0", n)
	}
	after := mustStatus(t, env.router, host)
	if after.Connected || after.Auth.Pending || !after.Auth.Declined || after.Auth.ChallengeID != challenge || after.Attempt != 1 {
		t.Fatalf("status after cancel = %+v", after)
	}

	// Only an explicit connect clears the declined state and starts a fresh
	// attempt with a new challenge.
	next, err := env.router.Connect(ctx, host)
	if err != nil {
		t.Fatalf("Connect after cancel: %v", err)
	}
	if next.Attempt != 2 || !next.Auth.Pending || next.Auth.Declined || next.Auth.ChallengeID == "" || next.Auth.ChallengeID == challenge {
		t.Fatalf("reconnect after cancel = %+v", next)
	}
	waitUntil(t, "second auth.required", func() bool { return env.rec.count(protocol.EventHostAuthRequired) == 2 })
	if got := env.gate.dials.Load(); got != dialsBefore+1 {
		t.Fatalf("dials after explicit reconnect = %d, want %d", got, dialsBefore+1)
	}
}

func TestCancelPasswordDuringVerification(t *testing.T) {
	env := newPasswordTestEnv(t, "verifybox", -1)
	probeStarted := make(chan struct{})
	probeRelease := make(chan struct{})
	var once sync.Once
	env.router.opts.AuthProbe = func(ctx context.Context, _, _ string) error {
		once.Do(func() { close(probeStarted) })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-probeRelease:
			return nil
		}
	}
	ctx := context.Background()
	status, err := env.router.Connect(ctx, "verifybox")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	challenge := status.Auth.ChallengeID

	type setResult struct {
		status protocol.HostStatus
		err    error
	}
	done := make(chan setResult, 1)
	go func() {
		st, err := env.router.SetPassword(ctx, "verifybox", challenge, "secret-pw", false)
		done <- setResult{status: st, err: err}
	}()
	<-probeStarted

	// Cancel while the password probe is still in flight.
	cancelled, err := env.router.CancelPassword("verifybox", challenge)
	if err != nil {
		t.Fatalf("CancelPassword: %v", err)
	}
	if !cancelled.Auth.Declined || cancelled.Connected {
		t.Fatalf("cancelled status = %+v", cancelled)
	}
	close(probeRelease)

	select {
	case res := <-done:
		if res.err == nil {
			t.Fatalf("SetPassword after cancel succeeded: %+v", res.status)
		}
		var pe *protocol.Error
		if !errors.As(res.err, &pe) || pe.Code != protocol.CodeConflict {
			t.Fatalf("SetPassword after cancel error = %v, want conflict", res.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SetPassword did not return after cancel")
	}

	waitUntil(t, "settled", func() bool {
		st, err := env.router.StatusOf("verifybox")
		return err == nil && st.Auth.Declined && !st.Auth.Pending && !st.Connected
	})
	if n := env.rec.count(protocol.EventHostAuthFailed); n != 0 {
		t.Fatalf("auth.failed after cancel during verify = %d, want 0", n)
	}
	if got := env.gate.dials.Load(); got != 1 {
		t.Fatalf("dials = %d, want 1 (cancelled verify must not start an attempt)", got)
	}
}

func TestConnectFailureReportsStatusAndPulseRetries(t *testing.T) {
	env := newPasswordTestEnv(t, "failbox", 25*time.Millisecond)
	env.router.opts.DialHost = func(_ context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
		if env.gate.dials.Add(1) == 1 {
			return nil, nil, errors.New("temporary ssh failure")
		}
		return env.fake.dial, nil, nil
	}
	ctx := context.Background()
	status, err := env.router.Connect(ctx, "failbox")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if status.State != protocol.HostStateFailed || status.Connected || status.Auth.Pending {
		t.Fatalf("failed status = %+v", status)
	}
	if status.Error == nil || !strings.Contains(status.Error.Message, "temporary ssh failure") {
		t.Fatalf("failed error = %+v", status.Error)
	}
	waitUntil(t, "pulse retry connection", func() bool {
		st, err := env.router.StatusOf("failbox")
		return err == nil && st.Connected && st.Error == nil
	})
	final := mustStatus(t, env.router, "failbox")
	if final.Attempt < 2 {
		t.Fatalf("attempt after retry = %d, want >= 2", final.Attempt)
	}
}

func TestStaleAttemptCallbacksDropped(t *testing.T) {
	env := newPasswordTestEnv(t, "stalebox", -1)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var dials atomic.Int64
	env.router.opts.DialHost = func(ctx context.Context, _ string) (func() (*ipc.Client, error), func(), error) {
		if dials.Add(1) == 1 {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		return env.fake.dial, nil, nil
	}
	ctx := context.Background()
	type connectResult struct {
		status protocol.HostStatus
		err    error
	}
	connectDone := make(chan connectResult, 1)
	go func() {
		st, err := env.router.Connect(ctx, "stalebox")
		connectDone <- connectResult{status: st, err: err}
	}()
	<-entered

	// Disconnect supersedes the in-flight attempt before it completes.
	disconnected, err := env.router.Disconnect("stalebox")
	if err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	close(release)
	select {
	case res := <-connectDone:
		if res.err != nil {
			t.Fatalf("Connect after disconnect: %v", res.err)
		}
		if res.status.Connected || res.status.State != protocol.HostStateDisconnected {
			t.Fatalf("late Connect returned %+v, want disconnected", res.status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Connect did not return after disconnect")
	}
	time.Sleep(60 * time.Millisecond)

	// The stale flight must not publish a connected status.
	for _, ev := range env.rec.payloads(protocol.EventHostStatus) {
		st := ev.(protocol.HostStatus)
		if st.Connected || st.State == protocol.HostStateConnected {
			t.Fatalf("stale attempt published connected status: %+v", st)
		}
	}
	current := mustStatus(t, env.router, "stalebox")
	if current.Connected || current.Attempt != disconnected.Attempt || current.State != protocol.HostStateDisconnected {
		t.Fatalf("status = %+v, want disconnected attempt %d", current, disconnected.Attempt)
	}

	// Late logs, progress and passive events from the replaced attempt are
	// dropped.
	eventsBefore := len(env.rec.snapshot())
	env.router.appendLog("stalebox", 1, "stale log line")
	env.router.reportProgress("stalebox", 1, 0.5, "stale-step")
	if got := len(env.rec.snapshot()); got != eventsBefore {
		t.Fatalf("stale callback emitted %d events", got-eventsBefore)
	}
	logRes, err := env.router.Log("stalebox", 0)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if strings.Contains(logRes.Text, "stale log line") {
		t.Fatalf("stale log line stored: %q", logRes.Text)
	}

	// Passive events are filtered by attempt before reaching session state or
	// the OnEvent callback.
	var seenMu sync.Mutex
	var seen []string
	r2 := New(Options{
		PulseInterval: -1,
		OnEvent: func(kind string, _ any) {
			seenMu.Lock()
			seen = append(seen, kind)
			seenMu.Unlock()
		},
	})
	defer r2.Close()
	r2.mu.Lock()
	r2.hosts["devbox"] = &hostState{state: protocol.HostStateConnected, attempt: 2}
	r2.sessions["chan:ch:top:mem"] = &remoteSession{host: "devbox", topicID: "top", attempt: "1"}
	r2.mu.Unlock()
	raw := json.RawMessage(`{"id":"chan:ch:top:mem","request_id":7,"channel_attempt":"1"}`)
	r2.handleRemoteEvent("devbox", 1, protocol.EventChannelInputClosed, raw)
	seenMu.Lock()
	if len(seen) != 0 {
		t.Fatalf("stale event delivered: %v", seen)
	}
	seenMu.Unlock()
	r2.handleRemoteEvent("devbox", 2, protocol.EventChannelInputClosed, raw)
	seenMu.Lock()
	if len(seen) != 1 || seen[0] != protocol.EventChannelInputClosed {
		t.Fatalf("current event delivered = %v", seen)
	}
	seenMu.Unlock()
}

func TestCallHostConcurrencyErrorsAndUnavailable(t *testing.T) {
	env := newPasswordTestEnv(t, "callbox", -1)
	ctx := context.Background()

	// Known but not connected.
	if _, err := env.router.CallHost(ctx, "callbox", "test.echo", json.RawMessage(`{"value":"x"}`)); hostUnavailableReason(err) != "disconnected" {
		t.Fatalf("unconnected CallHost: %v (reason %q)", err, hostUnavailableReason(err))
	}
	// Unknown host is rejected without any SSH attempt.
	if _, err := env.router.CallHost(ctx, "ghostbox", "test.echo", nil); hostUnavailableReason(err) != "not_configured" {
		t.Fatalf("unknown CallHost: %v (reason %q)", err, hostUnavailableReason(err))
	}
	// Invalid host is an invalid_params error.
	var pe *protocol.Error
	if _, err := env.router.CallHost(ctx, "-oProxyCommand=id", "test.echo", nil); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("invalid host CallHost: %v", err)
	}
	if _, err := env.router.CallHost(ctx, "callbox", "  ", nil); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("empty method CallHost: %v", err)
	}

	env.skipPassword()
	if _, err := env.router.Connect(ctx, "callbox"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	waitUntil(t, "connected", func() bool {
		st, err := env.router.StatusOf("callbox")
		return err == nil && st.Connected
	})

	// Concurrent calls are serialized safely and each reply matches its
	// request.
	const calls = 16
	var wg sync.WaitGroup
	errs := make(chan error, calls)
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			value := fmt.Sprintf("v-%02d", i)
			raw, err := env.router.CallHost(ctx, "callbox", "test.echo", mustJSON(map[string]string{"value": value}))
			if err != nil {
				errs <- err
				return
			}
			var got struct {
				Value string `json:"value"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				errs <- err
				return
			}
			if got.Value != value {
				errs <- fmt.Errorf("value = %q, want %q", got.Value, value)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent CallHost: %v", err)
	}

	// Remote protocol errors keep code, message and data.
	env.fake.mu.Lock()
	env.fake.echoErr = &protocol.Error{
		Code:    protocol.CodeNotFound,
		Message: "remote thing is missing",
		Data:    map[string]any{"detail": "gone"},
	}
	env.fake.mu.Unlock()
	_, err := env.router.CallHost(ctx, "callbox", "test.echo", json.RawMessage(`{"value":"x"}`))
	if !errors.As(err, &pe) || pe.Code != protocol.CodeNotFound || pe.Message != "remote thing is missing" {
		t.Fatalf("remote error = %v", err)
	}
	data, _ := pe.Data.(map[string]any)
	if data["detail"] != "gone" {
		t.Fatalf("remote error data = %#v", pe.Data)
	}
	env.fake.mu.Lock()
	env.fake.echoErr = nil
	env.fake.mu.Unlock()
	if st := mustStatus(t, env.router, "callbox"); !st.Connected {
		t.Fatalf("host disconnected after remote protocol error: %+v", st)
	}

	// Disabled hosts are rejected and hidden from the legacy status map.
	env2 := newPasswordTestEnv(t, "callbox2", -1)
	if err := env2.router.AddKnownHost("disabledbox"); err != nil {
		t.Fatal(err)
	}
	env2.router.SyncDisabledHosts([]string{"disabledbox"})
	if _, err := env2.router.CallHost(ctx, "disabledbox", "test.echo", nil); hostUnavailableReason(err) != "disabled" {
		t.Fatalf("disabled CallHost: %v (reason %q)", err, hostUnavailableReason(err))
	}
	legacy, ok := env2.router.Status().(map[string]HostStatus)
	if !ok {
		t.Fatalf("legacy Status type = %T", env2.router.Status())
	}
	if _, present := legacy["disabledbox"]; present {
		t.Fatalf("legacy status includes disabled host: %#v", legacy)
	}
	listed := env2.router.List()
	foundDisabled := false
	for _, st := range listed {
		if st.Host == "disabledbox" && st.Disabled && st.State == protocol.HostStateDisabled {
			foundDisabled = true
		}
	}
	if !foundDisabled {
		t.Fatalf("List() missing disabled host: %+v", listed)
	}

	// A dropped link is cleaned up and reported as disconnected.
	env.fake.dropAll()
	waitUntil(t, "link drop detected", func() bool {
		st, err := env.router.StatusOf("callbox")
		return err == nil && !st.Connected
	})
	if _, err := env.router.CallHost(ctx, "callbox", "test.echo", nil); hostUnavailableReason(err) != "disconnected" {
		t.Fatalf("CallHost after drop: %v (reason %q)", err, hostUnavailableReason(err))
	}
}

func TestTunnelForwardsBidirectionalBytes(t *testing.T) {
	fake := newFakeRemoteDaemon()
	var ticks atomic.Int32
	var serverClosed atomic.Int32
	openCount := atomic.Int32{}
	mode := atomic.Int32{} // 0 echo, 1 close-after-read
	router := New(Options{
		PulseInterval: -1,
		DialHost:      fakeDialHost(fake),
		TunnelSocket:  func(string) string { return filepath.Join(os.TempDir(), "cbht-"+shortHash("tunnelbox")+".sock") },
		OpenStdioConn: func(_ context.Context, _ string) (net.Conn, error) {
			n := openCount.Add(1)
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				if n == 3 || mode.Load() == 1 {
					var buf [16]byte
					_, _ = server.Read(buf[:])
					serverClosed.Add(1)
					return
				}
				buf := make([]byte, 64)
				for {
					rn, err := server.Read(buf)
					if rn > 0 {
						ticks.Add(1)
						if _, werr := server.Write(buf[:rn]); werr != nil {
							break
						}
					}
					if err != nil {
						break
					}
				}
				serverClosed.Add(1)
			}()
			return client, nil
		},
	})
	defer router.Close()
	socket := filepath.Join(os.TempDir(), "cbht-"+shortHash("tunnelbox")+".sock")
	if err := router.AddKnownHost("tunnelbox"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := router.Connect(ctx, "tunnelbox"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	waitUntil(t, "connected", func() bool {
		st, err := router.StatusOf("tunnelbox")
		return err == nil && st.Connected
	})
	status := mustStatus(t, router, "tunnelbox")
	if status.Tunnel != socket {
		t.Fatalf("status tunnel = %q, want %q", status.Tunnel, socket)
	}
	info, err := os.Stat(socket)
	if err != nil {
		t.Fatalf("tunnel socket: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("tunnel socket mode = %o, want 600", info.Mode().Perm())
	}

	// Two concurrent local clients each get their own remote stream and bytes
	// flow in both directions.
	client1, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial tunnel 1: %v", err)
	}
	defer client1.Close()
	client2, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial tunnel 2: %v", err)
	}
	defer client2.Close()
	msg1 := []byte("first-client-frame")
	msg2 := []byte("second-client-frame")
	if _, err := client1.Write(msg1); err != nil {
		t.Fatalf("write client1: %v", err)
	}
	if _, err := client2.Write(msg2); err != nil {
		t.Fatalf("write client2: %v", err)
	}
	got1 := make([]byte, len(msg1))
	if _, err := io.ReadFull(client1, got1); err != nil {
		t.Fatalf("read client1: %v", err)
	}
	if string(got1) != string(msg1) {
		t.Fatalf("client1 echo = %q, want %q", got1, msg1)
	}
	got2 := make([]byte, len(msg2))
	if _, err := io.ReadFull(client2, got2); err != nil {
		t.Fatalf("read client2: %v", err)
	}
	if string(got2) != string(msg2) {
		t.Fatalf("client2 echo = %q, want %q", got2, msg2)
	}

	// Closing a local client ends its remote stream too.
	_ = client1.Close()
	waitUntil(t, "remote stream closed after local close", func() bool { return serverClosed.Load() >= 1 })

	// When the remote side ends first, the local client observes EOF and the
	// tunnel closes both ends.
	mode.Store(1)
	client3, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial tunnel 3: %v", err)
	}
	defer client3.Close()
	_ = client3.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := client3.Write([]byte("bye")); err != nil {
		t.Fatalf("write client3: %v", err)
	}
	buf := make([]byte, 16)
	if n, err := client3.Read(buf); err == nil || n != 0 {
		t.Fatalf("client3 read after remote close = %d, %v; want EOF", n, err)
	}
	if ticks.Load() < 2 {
		t.Fatalf("echo ticks = %d, want >= 2", ticks.Load())
	}

	// Disconnect closes the listener and removes the socket.
	if _, err := router.Disconnect("tunnelbox"); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("tunnel socket still exists after disconnect: %v", err)
	}
	if _, err := net.DialTimeout("unix", socket, 300*time.Millisecond); err == nil {
		t.Fatal("tunnel socket still accepting after disconnect")
	}
}

func TestLogRingCapacityAndEvents(t *testing.T) {
	fake := newFakeRemoteDaemon()
	rec := &hostEventRecorder{}
	router := New(Options{
		PulseInterval: -1,
		LogCapacity:   4,
		OnHostEvent:   rec.on,
		DialHost:      fakeDialHost(fake),
	})
	defer router.Close()
	if err := router.AddKnownHost("logbox"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := router.Connect(ctx, "logbox"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	waitUntil(t, "host.log batch", func() bool { return rec.count(protocol.EventHostLog) > 0 })
	waitUntil(t, "ready", func() bool {
		st, err := router.StatusOf("logbox")
		return err == nil && st.Connected
	})
	res, err := router.Log("logbox", 2)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if len(res.Lines) != 2 || res.Host != "logbox" || strings.Join(res.Lines, "\n") != res.Text {
		t.Fatalf("Log tail=2 = %+v", res)
	}
	if !strings.Contains(res.Text, "connected to logbox") {
		t.Fatalf("last lines = %q", res.Text)
	}
	// Tail larger than capacity is clamped to the ring size.
	res, err = router.Log("logbox", 100)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if len(res.Lines) > 4 {
		t.Fatalf("Log lines = %d, want <= 4", len(res.Lines))
	}
	// Progress events include the terminal ready step.
	sawReady := false
	for _, ev := range rec.payloads(protocol.EventHostProgress) {
		pe := ev.(hostProgressEvent)
		if pe.Host == "logbox" && pe.Step == "ready" && pe.Frac == 1 {
			sawReady = true
		}
	}
	if !sawReady {
		t.Fatal("missing ready progress event")
	}
	if n := rec.count(protocol.EventHostStatus); n == 0 {
		t.Fatal("missing host.status events")
	}

	// Host RPC validation errors.
	var pe *protocol.Error
	if _, err := router.StatusOf("unknown-box"); !errors.As(err, &pe) || pe.Code != protocol.CodeHostUnavailable {
		t.Fatalf("StatusOf unknown: %v", err)
	}
	if _, err := router.Log("-bad", 0); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("Log invalid host: %v", err)
	}
}

// TestSubscribeAckBeforeDispatch pins the postmortem 005 rule: the event
// stream only becomes readable after the events.subscribe acknowledgement.
// Events pushed before the ACK are buffered and dispatched afterwards, in
// order, and never before the ACK is observed.
func TestSubscribeAckBeforeDispatch(t *testing.T) {
	callConn, callServer := net.Pipe()
	evConn, evServer := net.Pipe()
	t.Cleanup(func() {
		_ = callServer.Close()
		_ = evServer.Close()
	})

	go func() {
		c := ipc.NewClient(callServer)
		defer c.Close()
		for {
			frame, err := c.Read()
			if err != nil {
				return
			}
			if frame.Type != ipc.TypeRPC {
				continue
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(frame.Payload, &req) != nil {
				continue
			}
			if req.Method == protocol.MethodPing {
				_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, map[string]bool{"pong": true}, nil)})
			}
		}
	}()

	subscribed := make(chan struct{})
	release := make(chan struct{})
	var acked atomic.Bool
	server := ipc.NewClient(evServer)
	go func() {
		defer server.Close()
		frame, err := server.Read()
		if err != nil || frame.Type != ipc.TypeRPC {
			close(subscribed)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(frame.Payload, &req); err != nil || req.Method != "events.subscribe" {
			close(subscribed)
			return
		}
		early, _ := json.Marshal(protocol.Event{Type: protocol.EventAgentExit, Payload: json.RawMessage(`{"session":"early"}`)})
		_ = server.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: early})
		close(subscribed)
		<-release
		acked.Store(true)
		_ = server.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, protocol.SubscribeResult{}, nil)})
		live, _ := json.Marshal(protocol.Event{Type: protocol.EventAgentExit, Payload: json.RawMessage(`{"session":"live"}`)})
		_ = server.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: live})
	}()

	var dials atomic.Int32
	dial := func() (*ipc.Client, error) {
		switch dials.Add(1) {
		case 1:
			return ipc.NewClient(callConn), nil
		case 2:
			return ipc.NewClient(evConn), nil
		default:
			return nil, errors.New("unexpected dial")
		}
	}

	var mu sync.Mutex
	var delivered []string
	deliveredBeforeAck := false
	onEvent := func(_ string, _ uint64, kind string, raw json.RawMessage) {
		if kind != protocol.EventAgentExit {
			return
		}
		var payload struct {
			Session string `json:"session"`
		}
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		if !acked.Load() {
			deliveredBeforeAck = true
		}
		delivered = append(delivered, payload.Session)
		mu.Unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	linkCh := make(chan *hostLink, 1)
	errCh := make(chan error, 1)
	go func() {
		link, err := openHostLink(ctx, "devbox", 1, &channelmcp.Router{}, dial, nil, onEvent, nil)
		if err != nil {
			errCh <- err
			return
		}
		linkCh <- link
	}()

	select {
	case <-subscribed:
	case <-ctx.Done():
		t.Fatal("timed out waiting for events.subscribe request")
	}
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	if len(delivered) != 0 || deliveredBeforeAck {
		t.Fatalf("events dispatched before subscribe ACK: %v", delivered)
	}
	mu.Unlock()
	close(release)

	var link *hostLink
	select {
	case link = <-linkCh:
	case err := <-errCh:
		t.Fatalf("open host link: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for host link")
	}
	defer link.Close()

	waitUntil(t, "early and live events after ACK", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 2
	})
	mu.Lock()
	defer mu.Unlock()
	if deliveredBeforeAck {
		t.Fatalf("event delivered before ACK: %v", delivered)
	}
	if delivered[0] != "early" || delivered[1] != "live" {
		t.Fatalf("delivered order = %v, want [early live]", delivered)
	}
	if got := dials.Load(); got != 2 {
		t.Fatalf("dial count = %d, want 2 (call + events)", got)
	}
}

func TestRegisteredHostLifecycleRejectsHistoricalReferences(t *testing.T) {
	fake := newFakeRemoteDaemon()
	var mu sync.Mutex
	attempts := map[string]int{}
	r := New(Options{KnownHosts: func() []string { return []string{"valid", "disabled"} }, DialHost: func(ctx context.Context, host string) (func() (*ipc.Client, error), func(), error) {
		mu.Lock()
		attempts[host]++
		mu.Unlock()
		return fake.dial, nil, nil
	}, TunnelSocket: func(host string) string { return filepath.Join(t.TempDir(), "h.sock") }, PulseInterval: -1})
	defer r.Close()
	r.SyncDisabledHosts([]string{"disabled"})
	r.Prewarm([]string{"orphan", "disabled"})
	if _, err := r.ensureLink(context.Background(), "orphan"); err == nil {
		t.Fatal("historical reference could start SSH")
	}
	if _, err := r.ensureLink(context.Background(), "disabled"); err == nil {
		t.Fatal("disabled host could start SSH")
	}
	if _, err := r.Connect(context.Background(), "valid"); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	before := r.hosts["valid"].attempt
	r.mu.Unlock()
	r.SyncKnownHosts([]string{"disabled"})
	r.Prewarm([]string{"valid", "orphan"})
	if _, err := r.Connect(context.Background(), "valid"); err == nil {
		t.Fatal("removed host accepted")
	}
	if _, err := r.CallHost(context.Background(), "valid", "describe", nil); err == nil {
		t.Fatal("removed host routed")
	}
	r.reportProgress("valid", before, 1, "late")
	if out := r.List(); len(out) != 1 || out[0].Host != "disabled" {
		t.Fatalf("stale host stayed listed: %+v", out)
	}
	if got := r.Status().(map[string]HostStatus); len(got) != 0 {
		t.Fatalf("disabled/removed counted: %+v", got)
	}
	r.SyncKnownHosts([]string{"valid", "disabled"})
	r.SyncDisabledHosts(nil)
	if _, err := r.Connect(context.Background(), "valid"); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	after := r.hosts["valid"].attempt
	r.mu.Unlock()
	if after <= before {
		t.Fatal("attempt reused on re-registration")
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts["orphan"] != 0 || attempts["disabled"] != 0 || attempts["valid"] != 2 {
		t.Fatalf("incorrect dial inventory: %v", attempts)
	}
}

func TestExplicitEmptyHostInventoryDoesNotReviveReferences(t *testing.T) {
	known, _ := KnownHostSet(HostSources{Settings: map[string]any{SettingMachineHosts: []string{}}, ProjectRemotes: []string{"legacy"}, ChannelRemotes: []string{"orphan"}})
	if len(known) != 0 {
		t.Fatalf("empty inventory revived references: %v", known)
	}
	known, _ = KnownHostSet(HostSources{ProjectRemotes: []string{"legacy"}, ChannelRemotes: []string{"orphan"}})
	if len(known) != 1 || known[0] != "legacy" {
		t.Fatalf("legacy project inventory: %v", known)
	}
}

func TestDisableClosesOnlyOwnedAttemptOnCapableLivePeer(t *testing.T) {
	for _, capable := range []bool{true, false} {
		t.Run(fmt.Sprint(capable), func(t *testing.T) {
			fake := newFakeRemoteDaemon()
			if capable {
				fake.capabilities = append(fake.capabilities, "host.lifecycle.ownedClose")
			}
			r := New(Options{KnownHosts: func() []string { return []string{"one", "other"} }, DialHost: fakeDialHost(fake), TunnelSocket: func(host string) string { return filepath.Join(t.TempDir(), "h.sock") }, PulseInterval: -1})
			defer r.Close()
			if _, err := r.Connect(context.Background(), "one"); err != nil {
				t.Fatal(err)
			}
			r.mu.Lock()
			r.sessions["chan:c:t:m"] = &remoteSession{host: "one", attempt: "owned-attempt", started: true}
			r.sessions["chan:other:t:m"] = &remoteSession{host: "other", attempt: "other-attempt", started: true}
			r.mu.Unlock()
			r.SyncDisabledHosts([]string{"one"})
			fake.mu.Lock()
			got := fake.ownedCloses["chan:c:t:m"]
			other := fake.ownedCloses["chan:other:t:m"]
			fake.mu.Unlock()
			if capable && got != "owned-attempt" || !capable && got != "" || other != "" {
				t.Fatalf("wrong owned close: %q %q", got, other)
			}
			if _, err := r.ensureLink(context.Background(), "one"); err == nil {
				t.Fatal("disabled host reconnected")
			}
		})
	}
}

func TestAutomaticConnectFailureSharedBy58Callers(t *testing.T) {
	var calls atomic.Int32
	r := New(Options{KnownHosts: func() []string { return []string{"offline"} }, PulseInterval: -1, DialHost: func(ctx context.Context, host string) (func() (*ipc.Client, error), func(), error) {
		calls.Add(1)
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		return nil, nil, errors.New("probe remote architecture: exit status 255")
	}})
	defer r.Close()
	var wg sync.WaitGroup
	for i := 0; i < 58; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, err := r.ConnectAutomatic(context.Background(), "offline")
			if err != nil || status.State != protocol.HostStateFailed {
				t.Errorf("status=%+v err=%v", status, err)
			}
		}()
	}
	wg.Wait()
	r.Prewarm([]string{"offline"})
	if calls.Load() != 1 {
		t.Fatalf("58 automatic requests caused %d architecture probes", calls.Load())
	}
	if _, err := r.Connect(context.Background(), "offline"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatal("an explicit retry did not create exactly one fresh attempt")
	}
}

func TestCanceledQueuedHostRPCDoesNotReachPeer(t *testing.T) {
	fake := newFakeRemoteDaemon()
	r := New(Options{KnownHosts: func() []string { return []string{"fixture"} }, PulseInterval: -1, DialHost: fakeDialHost(fake), TunnelSocket: func(string) string { return filepath.Join(t.TempDir(), "h.sock") }})
	defer r.Close()
	if _, err := r.Connect(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	link := r.getLink("fixture")
	link.callMu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	_, err := callHostRaw(ctx, link, "test.echo", json.RawMessage(`{"value":"must not send"}`))
	cancel()
	link.callMu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued error=%v", err)
	}
	time.Sleep(30 * time.Millisecond)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, m := range fake.methods {
		if m == "test.echo" {
			t.Fatal("canceled queued RPC reached peer")
		}
	}
}
