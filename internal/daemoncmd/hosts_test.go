package daemoncmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fakeHostCall struct {
	Method string
	Params json.RawMessage
	Key    string
}

// fakeHostDaemon stands in for the remote daemon reached over SSH stdio. It
// serves the raw IPC frames the host router expects on its call/events links
// and on tunnel streams.
type fakeHostDaemon struct {
	meshPeer     *handler
	mu           sync.Mutex
	calls        []fakeHostCall
	evClients    []*ipc.Client
	conns        []net.Conn
	filesRead    any
	filesReadErr *protocol.Error
	password     string
	verified     bool
	dialCount    int
	remembered   []string
}

func (f *fakeHostDaemon) authProbe(_ context.Context, _ string, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.password != "" && password == f.password {
		f.verified = true
		return nil
	}
	return fmt.Errorf("Permission denied (publickey,password)")
}

func (f *fakeHostDaemon) rememberPassword(host, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.remembered = append(f.remembered, host)
	return nil
}

func newFakeHostDaemon() *fakeHostDaemon {
	return &fakeHostDaemon{
		filesRead: map[string]any{"path": "/srv/app/main.go", "content": "remote file body"},
	}
}

func (f *fakeHostDaemon) dialHost() func(context.Context, string) (func() (*ipc.Client, error), func(), error) {
	return func(context.Context, string) (func() (*ipc.Client, error), func(), error) {
		f.mu.Lock()
		f.dialCount++
		verified := f.verified
		password := f.password
		f.mu.Unlock()
		if password != "" && !verified {
			return nil, nil, fmt.Errorf("%w: Permission denied (publickey,password)", hostrouter.ErrPasswordRequired)
		}
		return f.openLink, nil, nil
	}
}

func (f *fakeHostDaemon) openLink() (*ipc.Client, error) {
	clientConn, serverConn := net.Pipe()
	f.mu.Lock()
	f.conns = append(f.conns, serverConn)
	f.mu.Unlock()
	server := ipc.NewClient(serverConn)
	go f.serve(server)
	return ipc.NewClient(clientConn), nil
}

func (f *fakeHostDaemon) serve(c *ipc.Client) {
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
			Params json.RawMessage `json:"params"`
			Key    string          `json:"idempotency_key"`
		}
		if err := json.Unmarshal(frame.Payload, &req); err != nil {
			continue
		}
		f.mu.Lock()
		f.calls = append(f.calls, fakeHostCall{Method: req.Method, Params: append(json.RawMessage(nil), req.Params...), Key: req.Key})
		filesErr := f.filesReadErr
		filesRead := f.filesRead
		f.mu.Unlock()
		if f.meshPeer != nil && strings.HasPrefix(req.Method, "mesh.") {
			reply := f.meshPeer.rpc.Handle(localRPCContext(), frame.Payload)
			_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: reply})
			continue
		}
		if req.Method == "events.subscribe" {
			f.mu.Lock()
			f.evClients = append(f.evClients, c)
			f.mu.Unlock()
			_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, map[string]any{"ok": true}, nil)})
			continue
		}
		var result any = map[string]any{"ok": true}
		switch req.Method {
		case protocol.MethodPing:
			result = map[string]any{"pong": true}
		case protocol.MethodDaemonDescribe:
			result = protocol.DescribeResult{Capabilities: []string{"context.engine"}}
		case protocol.MethodFilesRead:
			if filesErr != nil {
				_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, nil, filesErr)})
				continue
			}
			result = filesRead
		}
		_ = c.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)})
	}
}

// openStdio serves one tunnel stream: it answers the IPC handshake and a
// minimal set of RPCs so tests can verify byte forwarding end to end.
func (f *fakeHostDaemon) openStdio(_ context.Context, _ string) (net.Conn, error) {
	clientConn, serverConn := net.Pipe()
	f.mu.Lock()
	f.conns = append(f.conns, serverConn)
	f.mu.Unlock()
	server := ipc.NewClient(serverConn)
	go func() {
		defer server.Close()
		for {
			frame, err := server.Read()
			if err != nil {
				return
			}
			switch frame.Type {
			case ipc.TypeHello:
				_ = server.Send(ipc.Frame{Type: ipc.TypeWelcome, Payload: []byte(fmt.Sprintf(`{"version":%d}`, ipc.ProtocolVersion))})
			case ipc.TypeRPC:
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if err := json.Unmarshal(frame.Payload, &req); err != nil {
					continue
				}
				var result any = map[string]any{"ok": true}
				if req.Method == protocol.MethodPing {
					result = map[string]any{"pong": true}
				}
				_ = server.Send(ipc.Frame{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)})
			}
		}
	}()
	return clientConn, nil
}

func (f *fakeHostDaemon) dropAll() {
	f.mu.Lock()
	conns := append([]net.Conn(nil), f.conns...)
	f.conns = nil
	f.evClients = nil
	f.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (f *fakeHostDaemon) snapshotCalls() []fakeHostCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeHostCall(nil), f.calls...)
}

func (f *fakeHostDaemon) snapshotDialCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dialCount
}

type hostsE2EEnv struct {
	h            *handler
	fake         *fakeHostDaemon
	tunnelSocket string
}

// newHostsE2EEnv wires the daemon handler to a fake remote transport. The
// tunnel socket lives in the OS temp directory because the default runtime
// directory may not be writable in sandboxed test runs.
func newHostsE2EEnv(t *testing.T) *hostsE2EEnv {
	t.Helper()
	fake := newFakeHostDaemon()
	tunnelSocket := filepath.Join(os.TempDir(), fmt.Sprintf("cbhd-%d.sock", time.Now().UnixNano()))
	_ = os.Remove(tunnelSocket)
	previous := newHostRouter
	newHostRouter = func(opts hostrouter.Options) *hostrouter.Router {
		opts.DialHost = fake.dialHost()
		opts.AuthProbe = fake.authProbe
		opts.RememberPassword = fake.rememberPassword
		opts.OpenStdioConn = fake.openStdio
		opts.TunnelSocket = func(string) string { return tunnelSocket }
		opts.PulseInterval = -1
		opts.ReconnectDelay = 10 * time.Millisecond
		opts.ConnectTimeout = 2 * time.Second
		return previous(opts)
	}
	t.Cleanup(func() { newHostRouter = previous })
	h := newMetaTestHandler(t)
	t.Cleanup(func() {
		h.runShutdownHooks()
		_ = os.Remove(tunnelSocket)
	})
	if h.metaErr != nil {
		t.Fatalf("handler metadata invalid: %v", h.metaErr)
	}
	return &hostsE2EEnv{h: h, fake: fake, tunnelSocket: tunnelSocket}
}

func (e *hostsE2EEnv) setMachineHosts(t *testing.T, hosts ...string) {
	t.Helper()
	res := callTestRPC(t, e.h, localRPCContext(), protocol.MethodSettingsPatch, map[string]any{
		"patch": map[string]any{"projectMachineHosts": hosts},
	})
	if res.Error != nil {
		t.Fatalf("settings.patch projectMachineHosts: %+v", res.Error)
	}
}

func eventually(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

// broadcastEventPayloads returns the raw payloads of every event of kind that
// is currently in the daemon event ring.
func broadcastEventPayloads(h *handler, kind string) []json.RawMessage {
	h.evMu.Lock()
	defer h.evMu.Unlock()
	var out []json.RawMessage
	for _, ev := range h.evRing {
		if ev.typ == kind {
			out = append(out, append(json.RawMessage(nil), ev.payload...))
		}
	}
	return out
}

func hostStatusEvents(h *handler) []protocol.HostStatus {
	var out []protocol.HostStatus
	for _, raw := range broadcastEventPayloads(h, protocol.EventHostStatus) {
		var status protocol.HostStatus
		if json.Unmarshal(raw, &status) == nil {
			out = append(out, status)
		}
	}
	return out
}

func hostAuthEvents(h *handler, kind string) []map[string]any {
	var out []map[string]any
	for _, raw := range broadcastEventPayloads(h, kind) {
		var payload map[string]any
		if json.Unmarshal(raw, &payload) == nil {
			out = append(out, payload)
		}
	}
	return out
}

func hasHostAuthEvent(h *handler, kind, host, challengeID, reason string) bool {
	for _, payload := range hostAuthEvents(h, kind) {
		if payload["host"] != host {
			continue
		}
		if challengeID != "" && payload["challenge_id"] != challengeID {
			continue
		}
		if reason != "" && payload["reason"] != reason {
			continue
		}
		return true
	}
	return false
}

func hostUnavailableReason(t *testing.T, err *protocol.Error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	if err.Code != protocol.CodeHostUnavailable {
		t.Fatalf("error code = %q, want %q (%v)", err.Code, protocol.CodeHostUnavailable, err)
	}
	data, ok := err.Data.(map[string]any)
	if !ok {
		t.Fatalf("error data = %#v, want map with reason", err.Data)
	}
	reason, _ := data["reason"].(string)
	return reason
}

func hostsHostStatus(t *testing.T, h *handler, host string) protocol.HostStatus {
	t.Helper()
	var status protocol.HostStatus
	mustCallTestRPC(t, h, localRPCContext(), protocol.MethodHostsStatus, map[string]any{"host": host}, &status)
	return status
}

func hostsRPCMethods() []string {
	return []string{
		protocol.MethodHostsConnect,
		protocol.MethodHostsRetry,
		protocol.MethodHostsDisconnect,
		protocol.MethodHostsProbe,
		protocol.MethodHostsSetPassword,
		protocol.MethodHostsCancelPassword,
		protocol.MethodHostsList,
		protocol.MethodHostsStatus,
		protocol.MethodHostsLog,
	}
}

func TestHostsRPCsLocalOnlyAndValidation(t *testing.T) {
	h := newMetaTestHandler(t)
	t.Cleanup(h.runShutdownHooks)
	if h.metaErr != nil {
		t.Fatalf("handler metadata invalid: %v", h.metaErr)
	}
	local := localRPCContext()

	// Every hosts.* method must be declared, local-only and callable locally.
	for _, method := range hostsRPCMethods() {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || !meta.Declared {
			t.Fatalf("%s is not declared", method)
		}
		if !meta.LocalOnly {
			t.Fatalf("%s must be LocalOnly", method)
		}
	}

	// Paired devices must never reach local-only host management.
	paired := pairedRPCContext("dev-1", 1, protocol.DefaultMobileScopes()...)
	for _, method := range hostsRPCMethods() {
		res := callTestRPC(t, h, paired, method, map[string]any{"host": "devbox"})
		wantProtocolError(t, res, protocol.CodeLocalOnly)
	}

	// Missing or malformed parameters are rejected before touching the router.
	for _, method := range []string{
		protocol.MethodHostsConnect,
		protocol.MethodHostsRetry,
		protocol.MethodHostsDisconnect,
		protocol.MethodHostsProbe,
		protocol.MethodHostsStatus,
		protocol.MethodHostsLog,
	} {
		res := callTestRPC(t, h, local, method, map[string]any{})
		wantProtocolError(t, res, protocol.CodeInvalidParams)
		res = callTestRPC(t, h, local, method, map[string]any{"host": "   "})
		wantProtocolError(t, res, protocol.CodeInvalidParams)
		res = callTestRPC(t, h, local, method, map[string]any{"host": "-oProxyCommand=touch /tmp/x"})
		wantProtocolError(t, res, protocol.CodeInvalidParams)
	}
	for _, raw := range []string{
		`{"id":1,"method":"hosts.connect"}`,
		`{"id":1,"method":"hosts.connect","params":null}`,
		`{"id":1,"method":"hosts.connect","params":"oops"}`,
	} {
		res := callHandlerRPC(t, h, local, raw)
		wantProtocolError(t, res, protocol.CodeInvalidParams)
	}

	// setPassword / cancelPassword require challenge_id and password.
	wantProtocolError(t, callTestRPC(t, h, local, protocol.MethodHostsSetPassword, map[string]any{"host": "devbox"}), protocol.CodeInvalidParams)
	wantProtocolError(t, callTestRPC(t, h, local, protocol.MethodHostsSetPassword, map[string]any{"host": "devbox", "challenge_id": "pw-1-1"}), protocol.CodeInvalidParams)
	wantProtocolError(t, callTestRPC(t, h, local, protocol.MethodHostsCancelPassword, map[string]any{"host": "devbox"}), protocol.CodeInvalidParams)
	wantProtocolError(t, callTestRPC(t, h, local, protocol.MethodHostsCancelPassword, map[string]any{"host": "devbox", "challenge_id": "  "}), protocol.CodeInvalidParams)

	// Unknown hosts never start SSH or leak as configured.
	res := callTestRPC(t, h, local, protocol.MethodHostsStatus, map[string]any{"host": "unknownbox"})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
	if got := hostUnavailableReason(t, res.Error); got != "not_configured" {
		t.Fatalf("status unknown host reason = %q, want not_configured", got)
	}
	res = callTestRPC(t, h, local, protocol.MethodHostsLog, map[string]any{"host": "unknownbox"})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
	res = callTestRPC(t, h, local, protocol.MethodHostsConnect, map[string]any{"host": "unknownbox"})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
	if got := hostUnavailableReason(t, res.Error); got != "not_configured" {
		t.Fatalf("connect unknown host reason = %q, want not_configured", got)
	}

	// An empty inventory lists no hosts with a non-nil slice.
	var listed protocol.HostsListResult
	mustCallTestRPC(t, h, local, protocol.MethodHostsList, map[string]any{}, &listed)
	if listed.Hosts == nil {
		t.Fatal("hosts.list returned a nil slice")
	}
	if len(listed.Hosts) != 0 {
		t.Fatalf("hosts.list = %+v, want empty", listed.Hosts)
	}
}

func TestHostsEndToEndHostRoutingAndTunnel(t *testing.T) {
	env := newHostsE2EEnv(t)
	local := localRPCContext()
	env.setMachineHosts(t, "devbox")

	var listed protocol.HostsListResult
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsList, map[string]any{}, &listed)
	if len(listed.Hosts) != 1 || listed.Hosts[0].Host != "devbox" || !listed.Hosts[0].Known {
		t.Fatalf("hosts.list = %+v, want devbox known", listed.Hosts)
	}

	// Before connecting, host-routed files.read reports host_unavailable.
	res := callTestRPC(t, env.h, local, protocol.MethodFilesRead, map[string]any{"host": "devbox", "path": "/srv/app/main.go"})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
	if got := hostUnavailableReason(t, res.Error); got != "disconnected" {
		t.Fatalf("files.read before connect reason = %q, want disconnected", got)
	}

	var connected protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "devbox"}, &connected)
	if !connected.Connected || connected.State != protocol.HostStateConnected {
		t.Fatalf("hosts.connect = %+v, want connected", connected)
	}
	if connected.Tunnel != env.tunnelSocket {
		t.Fatalf("status tunnel = %q, want %q", connected.Tunnel, env.tunnelSocket)
	}
	if connected.Progress.Frac != 1 || connected.Progress.Step != "ready" {
		t.Fatalf("status progress = %+v, want ready", connected.Progress)
	}

	// The broadcast stream carries the connected status and ready progress.
	eventually(t, "host.status connected event", func() bool {
		for _, status := range hostStatusEvents(env.h) {
			if status.Host == "devbox" && status.Connected && status.Tunnel == env.tunnelSocket {
				return true
			}
		}
		return false
	})
	eventually(t, "host.progress ready event", func() bool {
		for _, raw := range broadcastEventPayloads(env.h, protocol.EventHostProgress) {
			var payload struct {
				Host string  `json:"host"`
				Frac float64 `json:"frac"`
				Step string  `json:"step"`
			}
			if json.Unmarshal(raw, &payload) == nil && payload.Host == "devbox" && payload.Frac == 1 && payload.Step == "ready" {
				return true
			}
		}
		return false
	})

	// A paired device with files:read may forward host-routed calls.
	deviceID, _ := setupPairedHandler(t, env.h)
	device, err := env.h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeFilesRead})
	if err != nil {
		t.Fatalf("setDeviceScopes(files:read): %v", err)
	}
	paired := pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeFilesRead)
	var readResult map[string]any
	mustCallTestRPC(t, env.h, paired, protocol.MethodFilesRead, map[string]any{"host": "devbox", "path": "/srv/app/main.go"}, &readResult)
	if readResult["content"] != "remote file body" || readResult["path"] != "/srv/app/main.go" {
		t.Fatalf("files.read result = %#v", readResult)
	}
	var forwarded fakeHostCall
	for _, call := range env.fake.snapshotCalls() {
		if call.Method == protocol.MethodFilesRead {
			forwarded = call
		}
	}
	if forwarded.Method == "" {
		t.Fatal("fake remote daemon did not receive files.read")
	}
	var forwardedParams map[string]any
	if err := json.Unmarshal(forwarded.Params, &forwardedParams); err != nil {
		t.Fatalf("forwarded params: %v", err)
	}
	if _, ok := forwardedParams["host"]; ok {
		t.Fatalf("forwarded params still contain host: %s", forwarded.Params)
	}
	if forwardedParams["path"] != "/srv/app/main.go" {
		t.Fatalf("forwarded params = %s", forwarded.Params)
	}

	// A paired device without the required scope is rejected before forwarding.
	beforeCalls := len(env.fake.snapshotCalls())
	device, err = env.h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeRuntimeRead})
	if err != nil {
		t.Fatalf("setDeviceScopes(runtime:read): %v", err)
	}
	noScope := pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeRuntimeRead)
	res = callTestRPC(t, env.h, noScope, protocol.MethodFilesRead, map[string]any{"host": "devbox", "path": "/srv/app/main.go"})
	wantProtocolError(t, res, protocol.CodeForbiddenScope)
	if afterCalls := len(env.fake.snapshotCalls()); afterCalls != beforeCalls {
		t.Fatalf("forbidden files.read still reached remote daemon (%d -> %d calls)", beforeCalls, afterCalls)
	}
	// Restore files:read on the device for the remaining routed calls.
	device, err = env.h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeFilesRead})
	if err != nil {
		t.Fatalf("restore files:read scope: %v", err)
	}
	paired = pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeFilesRead)

	// Remote protocol errors are preserved verbatim and do not kill the link.
	env.fake.mu.Lock()
	env.fake.filesReadErr = &protocol.Error{
		Code:    protocol.CodeNotFound,
		Message: "remote file is missing",
		Data:    map[string]any{"path": "/srv/app/missing.go"},
	}
	env.fake.mu.Unlock()
	res = callTestRPC(t, env.h, paired, protocol.MethodFilesRead, map[string]any{"host": "devbox", "path": "/srv/app/missing.go"})
	remoteErr := wantProtocolError(t, res, protocol.CodeNotFound)
	if remoteErr.Message != "remote file is missing" {
		t.Fatalf("remote error message = %q", remoteErr.Message)
	}
	env.fake.mu.Lock()
	env.fake.filesReadErr = nil
	env.fake.mu.Unlock()
	if status := hostsHostStatus(t, env.h, "devbox"); !status.Connected {
		t.Fatalf("link dropped after remote error: %+v", status)
	}

	// The tunnel socket proxies raw IPC frames to the remote daemon.
	info, err := os.Stat(env.tunnelSocket)
	if err != nil {
		t.Fatalf("stat tunnel socket: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("tunnel socket mode = %o, want 600", info.Mode().Perm())
	}
	tunnelClient, err := ipc.Dial(env.tunnelSocket)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	defer tunnelClient.Close()
	tunnelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tunnelClient.ProbeHello(tunnelCtx); err != nil {
		t.Fatalf("tunnel hello: %v", err)
	}
	frames, err := tunnelClient.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(`{"id":1,"method":"ping","params":{}}`)}, func(frameType ipc.Type) bool {
		return frameType == ipc.TypeRPC || frameType == ipc.TypeError
	})
	if err != nil {
		t.Fatalf("tunnel ping: %v", err)
	}
	var pong struct {
		Result map[string]bool `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(frames[len(frames)-1].Payload, &pong); err != nil {
		t.Fatalf("decode tunnel ping: %v", err)
	}
	if !pong.Result["pong"] {
		t.Fatalf("tunnel ping result = %+v", pong)
	}

	// Dropping the remote connections surfaces host_unavailable(disconnected).
	env.fake.dropAll()
	eventually(t, "host status leaves connected", func() bool {
		return !hostsHostStatus(t, env.h, "devbox").Connected
	})
	res = callTestRPC(t, env.h, local, protocol.MethodFilesRead, map[string]any{"host": "devbox", "path": "/srv/app/main.go"})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
	if got := hostUnavailableReason(t, res.Error); got != "disconnected" {
		t.Fatalf("files.read after drop reason = %q, want disconnected", got)
	}

	// Disconnect tears the tunnel down and removes its socket.
	var disconnected protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsDisconnect, map[string]any{"host": "devbox"}, &disconnected)
	if disconnected.Connected || disconnected.State != protocol.HostStateDisconnected {
		t.Fatalf("hosts.disconnect = %+v, want disconnected", disconnected)
	}
	eventually(t, "tunnel socket removed", func() bool {
		_, err := os.Stat(env.tunnelSocket)
		return os.IsNotExist(err)
	})
	if _, err := ipc.Dial(env.tunnelSocket); err == nil {
		t.Fatal("tunnel socket still accepts connections after disconnect")
	}
}

func TestHostsPasswordRPCsAndCancel(t *testing.T) {
	env := newHostsE2EEnv(t)
	local := localRPCContext()
	env.fake.mu.Lock()
	env.fake.password = "secret"
	env.fake.mu.Unlock()
	env.setMachineHosts(t, "pwbox", "cancelbox")

	// The first connect suspends on a password challenge.
	var pending protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "pwbox"}, &pending)
	if !pending.Auth.Pending || pending.Auth.Kind != "password" || pending.Auth.ChallengeID == "" {
		t.Fatalf("connect pending auth = %+v", pending.Auth)
	}
	if pending.State != protocol.HostStateFailed || pending.Error == nil || pending.Error.Reason != "auth_required" {
		t.Fatalf("connect pending status = %+v", pending)
	}
	challengeID := pending.Auth.ChallengeID
	pendingAttempt := pending.Attempt
	eventually(t, "host.auth.required event", func() bool {
		return hasHostAuthEvent(env.h, protocol.EventHostAuthRequired, "pwbox", challengeID, "")
	})

	// A stale challenge id is rejected with conflict.
	res := callTestRPC(t, env.h, local, protocol.MethodHostsSetPassword, map[string]any{
		"host": "pwbox", "challenge_id": "pw-stale", "password": "secret",
	})
	wantProtocolError(t, res, protocol.CodeConflict)

	// A wrong password keeps the same challenge and attempt for a retry.
	var failed protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsSetPassword, map[string]any{
		"host": "pwbox", "challenge_id": challengeID, "password": "wrong",
	}, &failed)
	if failed.Auth.ChallengeID != challengeID || failed.Auth.Attempt != pendingAttempt || failed.Attempt != pendingAttempt {
		t.Fatalf("failed password changed challenge/attempt: %+v", failed)
	}
	if failed.Error == nil || failed.Error.Reason != "auth_failed" {
		t.Fatalf("failed password error = %+v", failed.Error)
	}
	if !hasHostAuthEvent(env.h, protocol.EventHostAuthFailed, "pwbox", challengeID, "invalid_password") {
		t.Fatalf("missing host.auth.failed event; have %+v", hostAuthEvents(env.h, protocol.EventHostAuthFailed))
	}
	if status := hostsHostStatus(t, env.h, "pwbox"); !status.Auth.Pending || status.Auth.ChallengeID != challengeID {
		t.Fatalf("status after failed password = %+v", status.Auth)
	}

	// The correct password resolves the challenge and starts a fresh attempt.
	env.fake.mu.Lock()
	env.fake.verified = true
	env.fake.mu.Unlock()
	var resolving protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsSetPassword, map[string]any{
		"host": "pwbox", "challenge_id": challengeID, "password": "secret", "remember": true,
	}, &resolving)
	if resolving.Attempt != pendingAttempt+1 {
		t.Fatalf("attempt after password = %d, want %d", resolving.Attempt, pendingAttempt+1)
	}
	if !hasHostAuthEvent(env.h, protocol.EventHostAuthResolved, "pwbox", challengeID, "") {
		t.Fatalf("missing host.auth.resolved event; have %+v", hostAuthEvents(env.h, protocol.EventHostAuthResolved))
	}
	eventually(t, "pwbox connected after password", func() bool {
		return hostsHostStatus(t, env.h, "pwbox").Connected
	})

	// Retry is an explicit reconnect and clears a declined challenge.
	env.fake.mu.Lock()
	env.fake.verified = false
	env.fake.mu.Unlock()
	var cancelled protocol.HostStatus
	var cancelPending protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "cancelbox"}, &cancelPending)
	if !cancelPending.Auth.Pending || cancelPending.Auth.ChallengeID == "" {
		t.Fatalf("cancelbox pending auth = %+v", cancelPending.Auth)
	}
	cancelChallenge := cancelPending.Auth.ChallengeID
	wantProtocolError(t, callTestRPC(t, env.h, local, protocol.MethodHostsCancelPassword, map[string]any{
		"host": "cancelbox", "challenge_id": "pw-wrong",
	}), protocol.CodeConflict)

	mustCallTestRPC(t, env.h, local, protocol.MethodHostsCancelPassword, map[string]any{
		"host": "cancelbox", "challenge_id": cancelChallenge,
	}, &cancelled)
	if !cancelled.Auth.Declined || cancelled.Auth.Pending || cancelled.Error == nil || cancelled.Error.Reason != "auth_cancelled" {
		t.Fatalf("cancelled status = %+v", cancelled)
	}
	if !hasHostAuthEvent(env.h, protocol.EventHostAuthClosed, "cancelbox", cancelChallenge, "cancelled") {
		t.Fatalf("missing host.auth.closed event; have %+v", hostAuthEvents(env.h, protocol.EventHostAuthClosed))
	}

	// A declined host never re-prompts on its own: status stays declined and no
	// new challenge is issued until the user explicitly connects again.
	requiredBefore := len(hostAuthEvents(env.h, protocol.EventHostAuthRequired))
	dialsBefore := env.fake.snapshotDialCount()
	time.Sleep(80 * time.Millisecond)
	declined := hostsHostStatus(t, env.h, "cancelbox")
	if !declined.Auth.Declined || declined.Auth.Pending || declined.Connected {
		t.Fatalf("declined host status = %+v", declined)
	}
	if got := len(hostAuthEvents(env.h, protocol.EventHostAuthRequired)); got != requiredBefore {
		t.Fatalf("declined host re-emitted host.auth.required (%d -> %d)", requiredBefore, got)
	}
	if got := env.fake.snapshotDialCount(); got != dialsBefore {
		t.Fatalf("declined host dialed again (%d -> %d)", dialsBefore, got)
	}

	// Explicit hosts.connect clears declined and starts attempt N+1.
	var reconnected protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "cancelbox"}, &reconnected)
	if !reconnected.Auth.Pending || reconnected.Auth.Declined {
		t.Fatalf("reconnect after cancel auth = %+v", reconnected.Auth)
	}
	if reconnected.Attempt <= cancelPending.Attempt {
		t.Fatalf("reconnect attempt = %d, want > %d", reconnected.Attempt, cancelPending.Attempt)
	}
	if reconnected.Auth.ChallengeID == cancelChallenge {
		t.Fatalf("reconnect reused cancelled challenge %q", cancelChallenge)
	}
	eventually(t, "fresh host.auth.required event", func() bool {
		return len(hostAuthEvents(env.h, protocol.EventHostAuthRequired)) == requiredBefore+1
	})

	// Connection logs are exposed through hosts.log.
	var logResult protocol.HostsLogResult
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsLog, map[string]any{"host": "cancelbox", "tail": 50}, &logResult)
	if logResult.Host != "cancelbox" || len(logResult.Lines) == 0 {
		t.Fatalf("hosts.log = %+v, want connection log lines", logResult)
	}
	joined := strings.Join(logResult.Lines, "\n")
	if !strings.Contains(joined, "cancelbox") {
		t.Fatalf("hosts.log lines do not mention host: %q", joined)
	}
}

func TestHostsRPCDeletedProfileReferenceDoesNotPrewarm(t *testing.T) {
	env := newHostsE2EEnv(t)
	local := localRPCContext()
	env.setMachineHosts(t, "valid")
	store := env.h.channels.Store()
	profile, err := store.CreateMemberProfile(channels.MemberProfile{Name: "fixture", AgentKind: "codex", Remote: "retired", WorkDir: "/tmp/fixture"})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := store.FindOrCreateDMByProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Members) != 1 || ch.Members[0].Remote != "retired" {
		t.Fatal("fixture did not retain historical profile host")
	}
	env.h.channels.PrewarmRemotes()
	env.fake.mu.Lock()
	dials := env.fake.dialCount
	env.fake.mu.Unlock()
	if dials != 0 {
		t.Fatalf("orphan launched %d SSH dials", dials)
	}
	var listed protocol.HostsListResult
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsList, map[string]any{}, &listed)
	if len(listed.Hosts) != 1 || listed.Hosts[0].Host != "valid" {
		t.Fatalf("unexpected registered inventory: %+v", listed)
	}
	env.setMachineHosts(t, "valid", "retired")
	var status protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "retired"}, &status)
	if !status.Connected {
		t.Fatalf("explicit registration failed: %+v", status)
	}
	env.setMachineHosts(t, "valid")
	env.h.channels.PrewarmRemotes()
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsList, map[string]any{}, &listed)
	if len(listed.Hosts) != 1 || listed.Hosts[0].Host != "valid" {
		t.Fatalf("removed machine remained: %+v", listed)
	}
	wantProtocolError(t, callTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "retired"}), protocol.CodeHostUnavailable)
	kept, err := store.GetChannel(ch.ID)
	if err != nil || len(kept.Members) != 1 || kept.Members[0].Remote != "retired" {
		t.Fatal("historical member/profile was altered")
	}
}
