package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// stubChannelDriver records turns and cancellations without launching real ACP
// agents. Channel daemon tests pass it through channelsapi.Options.Driver.
type stubChannelDriver struct {
	mu       sync.Mutex
	turns    []channels.TurnRequest
	canceled []string
	onSend   func(req channels.TurnRequest)
}

func (d *stubChannelDriver) SendTurn(_ context.Context, req channels.TurnRequest) error {
	d.mu.Lock()
	d.turns = append(d.turns, req)
	cb := d.onSend
	d.mu.Unlock()
	if cb != nil {
		cb(req)
	}
	return nil
}

func (d *stubChannelDriver) CancelMember(channelID, topicID, memberID string) {
	d.mu.Lock()
	d.canceled = append(d.canceled, channels.SessionKey(channelID, topicID, memberID))
	d.mu.Unlock()
}

func (d *stubChannelDriver) CloseMember(string, string, string) {}

func (d *stubChannelDriver) Turns() []channels.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]channels.TurnRequest(nil), d.turns...)
}

func (d *stubChannelDriver) Canceled() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.canceled...)
}

// channelsTestDaemon wires an App to an in-process channelsapi.Service over the
// authenticated control-plane RPC path. Store, Hub and the driver live in the
// daemon fixture only; the App itself runs in pure daemon-backed mode.
type channelsTestDaemon struct {
	t      *testing.T
	app    *App
	svc    *channelsapi.Service
	store  *channels.Store
	hub    *channels.Hub
	driver *stubChannelDriver
	reg    *rpc.Registry

	clientConn net.Conn
	serverConn net.Conn
	pipeDone   chan struct{}

	mu           sync.Mutex
	methods      map[string]int
	beforeMethod func(string)

	qmu        sync.Mutex
	qcond      *sync.Cond
	queue      []protocol.Event
	pumping    bool
	delivering bool
	stopped    bool
	pumpDone   chan struct{}
}

// mountChannelsDaemon attaches an in-process channels daemon to app. A nil
// driver keeps the daemon's production driver (useful for remote bridge tests);
// pass a *stubChannelDriver (or another channels.Driver) to intercept turns.
func mountChannelsDaemon(t *testing.T, app *App, driver channels.Driver) *channelsTestDaemon {
	t.Helper()
	if app == nil {
		t.Fatal("mountChannelsDaemon requires an App")
	}
	h := &channelsTestDaemon{t: t, app: app, methods: map[string]int{}}
	h.qcond = sync.NewCond(&h.qmu)

	if stub, ok := driver.(*stubChannelDriver); ok {
		h.driver = stub
	}

	dbPath := filepath.Join(t.TempDir(), "daemon-channels.sqlite")
	svc, err := channelsapi.New(channelsapi.Options{
		DBPath:    dbPath,
		Driver:    driver,
		Broadcast: h.broadcast,
	})
	if err != nil {
		t.Fatalf("start channels daemon: %v", err)
	}
	h.svc = svc
	h.store = svc.Store()
	h.hub = svc.Hub()

	reg := rpc.NewRegistry()
	h.reg = reg
	svc.Register(reg)
	registerTestFilesAndGitRPCs(reg)
	// Agent discovery is a daemon call; keep channel fixtures independent of
	// locally installed binaries and model background refreshes deterministically.
	reg.RegisterWithMeta(protocol.MethodAgentsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead),
		func(context.Context, json.RawMessage) (any, error) {
			installed := make(map[string]string)
			for _, kind := range launch.BuiltinKinds() {
				installed[string(kind)] = "/test/" + string(kind)
			}
			return map[string]any{"installed": installed}, nil
		})
	reg.Use(rpc.AuthMiddleware(reg, nil))
	idem, err := rpc.OpenIdempotencyStore(filepath.Join(t.TempDir(), "rpc-idempotency.sqlite"))
	if err != nil {
		svc.Close()
		t.Fatalf("open idempotency store: %v", err)
	}
	reg.Use(rpc.IdempotencyMiddleware(reg, idem, time.Now))

	clientConn, serverConn := net.Pipe()
	h.clientConn, h.serverConn = clientConn, serverConn
	h.pipeDone = make(chan struct{})
	go h.pipeLoop(reg, serverConn)

	app.initChannels()
	if app.channelUIRev == nil {
		app.channelUIRev = ui.NewSignal(uint64(0))
	}
	app.channels.daemonMethods = map[string]bool{}
	for _, m := range reg.Methods() {
		app.channels.daemonMethods[m] = true
	}
	app.agentRPC = newAgentClientForTest(ipc.NewClient(clientConn))
	app.daemonUnavailable = false
	if snap, err := svc.RuntimeSnapshot(); err == nil {
		app.channels.daemonRuntime = convertRuntimeSnapshot(snap)
	}
	h.seedSkillScans()
	h.pumpDone = make(chan struct{})
	go h.pump()

	channelsDaemonRegistry.Lock()
	channelsDaemonRegistry.byApp[app] = h
	channelsDaemonRegistry.Unlock()
	t.Cleanup(func() {
		channelsDaemonRegistry.Lock()
		if channelsDaemonRegistry.byApp[app] == h {
			delete(channelsDaemonRegistry.byApp, app)
		}
		channelsDaemonRegistry.Unlock()
		h.shutdown()
		_ = idem.Close()
		svc.Close()
	})
	return h
}

var channelsDaemonRegistry = struct {
	sync.Mutex
	byApp map[*App]*channelsTestDaemon
}{byApp: map[*App]*channelsTestDaemon{}}

// daemonFor returns the in-process channels daemon fixture mounted on app.
func daemonFor(t *testing.T, app *App) *channelsTestDaemon {
	t.Helper()
	channelsDaemonRegistry.Lock()
	defer channelsDaemonRegistry.Unlock()
	h := channelsDaemonRegistry.byApp[app]
	if h == nil {
		t.Fatal("no channels daemon fixture mounted on this App")
	}
	return h
}

// newChannelsDaemon creates a fresh App in a temporary data home and attaches
// an in-process channels daemon with a stub driver.
func newChannelsDaemon(t *testing.T) *channelsTestDaemon {
	t.Helper()
	settingsTestHome(t)
	a := New()
	return mountChannelsDaemon(t, a, &stubChannelDriver{})
}

// register adds a test-only handler to the in-process daemon registry, for
// RPCs that production daemon wiring serves outside channelsapi (agent.*,
// verify.run, ...).
func (h *channelsTestDaemon) register(method string, meta rpc.MethodMeta, handler rpc.Handler) {
	h.t.Helper()
	h.reg.RegisterWithMeta(method, meta, handler)
}

// attachAgentStub forwards agent.* and verify.run RPCs sent by the app to the
// fake daemon server, so tests can keep asserting on server.started/closed/...
func (h *channelsTestDaemon) attachAgentStub(t *testing.T, server *startServer) {
	t.Helper()
	methods := []string{
		protocol.MethodAgentStart, protocol.MethodAgentClose,
		protocol.MethodAgentSetPolicies, protocol.MethodVerifyRun,
		protocol.MethodAgentSetConfig, protocol.MethodAgentAutoApprove,
		protocol.MethodAgentList, protocol.MethodSessionsArchive,
		protocol.MethodSessionsList,
	}
	for _, m := range methods {
		method := m
		h.register(method, rpc.LocalOnlyMeta(true, true), func(_ context.Context, params json.RawMessage) (any, error) {
			reqRaw, err := json.Marshal(protocol.Request{ID: json.RawMessage("1"), Method: method, Params: params})
			if err != nil {
				return nil, err
			}
			frames, err := server.Handle("", ipc.Frame{Type: ipc.TypeRPC, Payload: reqRaw})
			if err != nil || len(frames) == 0 {
				return nil, err
			}
			var resp protocol.Response
			if err := json.Unmarshal(frames[0].Payload, &resp); err != nil {
				return nil, err
			}
			if resp.Error != nil {
				return nil, resp.Error
			}
			return resp.Result, nil
		})
	}
}

func (h *channelsTestDaemon) pipeLoop(reg *rpc.Registry, conn net.Conn) {
	defer close(h.pipeDone)
	defer conn.Close()
	for {
		frame, err := ipc.ReadFrame(conn)
		if err != nil {
			return
		}
		var head struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(frame.Payload, &head)
		h.mu.Lock()
		h.methods[head.Method]++
		hook := h.beforeMethod
		h.mu.Unlock()
		if hook != nil {
			hook(head.Method)
		}
		ctx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
		reply := reg.Handle(ctx, frame.Payload)
		if err := ipc.WriteFrame(conn, ipc.Frame{Type: ipc.TypeRPC, Payload: reply}); err != nil {
			return
		}
	}
}

func (h *channelsTestDaemon) broadcast(kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.enqueue(protocol.Event{Type: kind, Payload: raw})
}

func (h *channelsTestDaemon) enqueue(ev protocol.Event) {
	h.qmu.Lock()
	if !h.stopped {
		h.queue = append(h.queue, ev)
		h.qcond.Signal()
	}
	h.qmu.Unlock()
}

// seedSkillScans records fresh skill scans for every known member when a test
// has no UI loop to serialize background scan callbacks. Without this the async
// skill scan goroutine would call a.post synchronously in headless tests and
// race direct state access. Explicit seeds (including empty env) are preserved.
func (h *channelsTestDaemon) seedSkillScans() {
	a := h.app
	if a == nil || a.channels == nil || h.store == nil {
		return
	}
	chans, err := h.store.ListChannels()
	if err != nil {
		return
	}
	now := time.Now()
	for _, ch := range chans {
		for _, m := range ch.Members {
			if !m.Enabled || m.EffectiveSkillMode() == channels.SkillOff {
				continue
			}
			env := memberSkillEnvKey(m.Remote, m.AgentKind, m.WorkDir)
			if sc, ok := a.channels.skills.get(m.ID); ok && (sc.env == "" || sc.env == env) {
				continue
			}
			a.channels.skills.put(m.ID, skillScan{at: now, env: env})
		}
	}
}

func (h *channelsTestDaemon) pump() {
	defer close(h.pumpDone)
	for {
		h.qmu.Lock()
		for len(h.queue) == 0 && !h.stopped {
			h.qcond.Wait()
		}
		if h.stopped {
			h.qmu.Unlock()
			return
		}
		if h.headless() {
			// Headless tests have no UI loop. Leave queued events for the test
			// goroutine to drain in settle(), which keeps event application
			// serialized with direct app calls instead of racing on the pump.
			h.qmu.Unlock()
			time.Sleep(2 * time.Millisecond)
			continue
		}
		ev := h.queue[0]
		h.queue = h.queue[1:]
		h.delivering = true
		h.qmu.Unlock()

		h.deliverEvent(ev)

		h.qmu.Lock()
		h.delivering = false
		h.qcond.Broadcast()
		h.qmu.Unlock()
	}
}

func (h *channelsTestDaemon) headless() bool {
	return h.app.win == nil && h.app.currentModelContext() == nil
}

// drainHeadless applies queued events on the calling (test) goroutine.
func (h *channelsTestDaemon) drainHeadless() {
	for {
		h.qmu.Lock()
		if len(h.queue) == 0 {
			h.qmu.Unlock()
			return
		}
		ev := h.queue[0]
		h.queue = h.queue[1:]
		h.delivering = true
		h.qmu.Unlock()

		h.deliverEvent(ev)

		h.qmu.Lock()
		h.delivering = false
		h.qcond.Broadcast()
		h.qmu.Unlock()
	}
}

func (h *channelsTestDaemon) deliverEvent(ev protocol.Event) {
	apply := func() {
		if isLocalDataEvent(ev) {
			h.app.applyLocalEventAsync(ev)
			return
		}
		h.app.applyAgentEvent(ev)
	}
	// Headless tests run a.post synchronously; event handlers already post
	// their own UI follow-ups, so wrapping the dispatch in a.post would re-enter
	// stateMu. UI tests need the dispatch queued on the UI loop instead.
	if h.headless() {
		h.seedSkillScans()
		apply()
		return
	}
	h.app.post(apply)
}

// emit feeds one ACP event into the daemon's channel driver and the app event
// stream, mirroring the daemon's local agent callback (channels.OnAgentEvent +
// broadcast). It blocks until the queued UI events and runtime snapshot settle.
func (h *channelsTestDaemon) emit(typ string, payload any) {
	h.t.Helper()
	if h.svc != nil {
		h.svc.OnAgentEvent(typ, payload)
	}
	if raw, err := json.Marshal(payload); err == nil {
		h.enqueue(protocol.Event{Type: typ, Payload: raw})
	}
	h.settle()
}

// settle waits until all queued broadcast events have been delivered and the
// runtime snapshot reflects the daemon's current state. In headless tests
// (synchronous a.post) it also forces the runtime cache to match the daemon.
func (h *channelsTestDaemon) settle() {
	h.t.Helper()
	if !h.headless() {
		h.qmu.Lock()
		for len(h.queue) > 0 || h.delivering {
			h.qcond.Wait()
		}
		h.qmu.Unlock()
		return
	}
	for {
		h.seedSkillScans()
		h.drainHeadless()
		h.qmu.Lock()
		if len(h.queue) == 0 && !h.delivering {
			h.qmu.Unlock()
			break
		}
		h.qmu.Unlock()
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := h.svc.RuntimeSnapshot()
		if err != nil {
			return
		}
		want := convertRuntimeSnapshot(snap)
		h.app.stateMu.Lock()
		st := h.app.channels
		if st == nil {
			h.app.stateMu.Unlock()
			return
		}
		if st.runtimeFetching {
			h.app.stateMu.Unlock()
			time.Sleep(2 * time.Millisecond)
			continue
		}
		if runtimeSnapshotsEqual(st.daemonRuntime, want) {
			h.app.stateMu.Unlock()
			return
		}
		st.daemonRuntime = want
		st.revision++
		h.app.stateMu.Unlock()
		h.app.notifyChannelsUI()
		return
	}
}

func runtimeSnapshotsEqual(a, b channelRuntimeSnapshot) bool {
	if a.RunningCount != b.RunningCount || len(a.Topics) != len(b.Topics) {
		return false
	}
	for id, at := range a.Topics {
		bt, ok := b.Topics[id]
		if !ok || at.Paused != bt.Paused || len(at.Members) != len(bt.Members) {
			return false
		}
		for mid, am := range at.Members {
			bm, ok := bt.Members[mid]
			if !ok || !reflect.DeepEqual(am, bm) {
				return false
			}
		}
	}
	return true
}

func convertRuntimeSnapshot(snap channelsapi.RuntimeSnapshot) channelRuntimeSnapshot {
	out := channelRuntimeSnapshot{RunningCount: snap.RunningCount, Topics: map[string]channelTopicRuntimeSnapshot{}}
	for id, ts := range snap.Topics {
		members := map[string]channels.MemberRuntime{}
		for mid, m := range ts.Members {
			members[mid] = m
		}
		out.Topics[id] = channelTopicRuntimeSnapshot{Paused: ts.Paused, Members: members}
	}
	return out
}

// selectTopic selects a topic and settles the resulting refresh/event traffic.
func (h *channelsTestDaemon) selectTopic(channelID, topicID string) {
	h.t.Helper()
	h.seedSkillScans()
	h.app.selectTopic(channelID, topicID)
	h.settle()
}

// refreshChannelsCache refreshes the UI cache and settles queued events.
func (h *channelsTestDaemon) refreshChannelsCache(channelID, topicID string) {
	h.t.Helper()
	h.seedSkillScans()
	h.app.refreshChannelsCache(channelID, topicID)
	h.settle()
}

// refreshTopicMessages refreshes one topic and settles queued events.
func (h *channelsTestDaemon) refreshTopicMessages(topicID string) {
	h.t.Helper()
	h.seedSkillScans()
	h.app.refreshTopicMessages(topicID)
	h.settle()
}

// syncRuntime fetches the daemon runtime snapshot and installs it on the app.
func (h *channelsTestDaemon) syncRuntime() {
	h.t.Helper()
	snap, err := h.svc.RuntimeSnapshot()
	if err != nil {
		h.t.Fatalf("runtime snapshot: %v", err)
	}
	want := convertRuntimeSnapshot(snap)
	h.app.post(func() {
		if h.app.channels == nil {
			return
		}
		h.app.channels.daemonRuntime = want
		h.app.channels.runtimeFetching = false
		h.app.channels.revision++
		h.app.notifyChannelsUI()
	})
	h.settle()
}

func (h *channelsTestDaemon) shutdown() {
	if h == nil || h.stopped {
		return
	}
	h.qmu.Lock()
	h.stopped = true
	h.qcond.Broadcast()
	h.qmu.Unlock()
	if h.pumpDone != nil {
		<-h.pumpDone
	}
	if h.clientConn != nil {
		_ = h.clientConn.Close()
	}
	if h.serverConn != nil {
		_ = h.serverConn.Close()
	}
	if h.pipeDone != nil {
		<-h.pipeDone
	}
	if h.app != nil {
		h.app.closeChannels()
	}
}

func (h *channelsTestDaemon) count(method string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.methods[method]
}

func (h *channelsTestDaemon) totalCalls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	total := 0
	for _, n := range h.methods {
		total += n
	}
	return total
}

func (h *channelsTestDaemon) resetCounts() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.methods = map[string]int{}
}

func (h *channelsTestDaemon) callCounts() map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]int, len(h.methods))
	for k, v := range h.methods {
		out[k] = v
	}
	return out
}

func bindTestView(a *App, draw func()) func() {
	return func() {
		a.bindUIContext()
		draw()
	}
}

func waitForCondition(t *testing.T, tt *ui.Tester, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; texts=%v", desc, tt.Texts())
}

func testerTextField(tt *ui.Tester, placeholder string) (ui.AccessInfo, bool) {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Placeholder == placeholder {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func clickTesterTextField(t *testing.T, tt *ui.Tester, placeholder string) {
	t.Helper()
	info, ok := testerTextField(tt, placeholder)
	if !ok {
		t.Fatalf("text field %q missing; texts = %v", placeholder, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("text field %q did not take focus", placeholder)
	}
}

// policyTestApp wires a channel with two members on two machines into an
// in-process daemon fixture, the smallest setup where a prohibition and an
// acceptance check both mean something.
func policyTestApp(tst *testing.T, rules []policy.Rule) (*App, channels.Channel, channels.Member, channels.Member) {
	tst.Helper()
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	stub := &stubChannelDriver{}
	h := mountChannelsDaemon(tst, state, stub)
	// A stub driver keeps these tests about routing and verdicts: launching a
	// real agent would reach for SSH and npx.
	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "联调群"})
	if err != nil {
		tst.Fatal(err)
	}
	for _, r := range rules {
		r.ChannelID = ch.ID
		if _, err := h.store.AddPolicy(r); err != nil {
			tst.Fatal(err)
		}
	}
	vm, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力", AgentKind: "claudeCode",
		Remote: "vm121", WorkDir: "/work/app", Enabled: true, SkillMode: channels.SkillOff,
	})
	if err != nil {
		tst.Fatal(err)
	}
	mac, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "Mac", DisplayName: "Mac", AgentKind: "claudeCode",
		Remote: "", WorkDir: root, Enabled: true, SkillMode: channels.SkillOff,
	})
	if err != nil {
		tst.Fatal(err)
	}
	// Pre-seed mac's scan cache so headless tests never start a background
	// skills RPC whose UI notification would race the test goroutine.
	state.channels.skills.put(mac.ID, skillScan{at: time.Now()})
	// The remote member's agent has "spoken": with a command list on its session
	// mirror, no folder scan is started, so these tests never reach a real SSH
	// host and leave a master socket behind for other tests to trip over.
	remoteSess := state.channelSession(ch.ID, ch.Topics[0].ID, vm.ID, vm.Remote)
	state.channels.sessMu.Lock()
	remoteSess.commands = []acp.Command{{Name: "noop", Description: "test fixture"}}
	state.channels.sessMu.Unlock()
	h.selectTopic(ch.ID, ch.Topics[0].ID)
	fresh, err := h.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	return state, fresh, vm, mac
}

// makeTestPNGBase64 returns a solid-colour PNG encoded as base64 for image
// attachment tests.
func makeTestPNGBase64(tst *testing.T, w, h int, c color.RGBA) string {
	tst.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		tst.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// noopChannelDriver is a Hub driver that records nothing and launches nothing.
type noopChannelDriver struct{}

func (noopChannelDriver) SendTurn(context.Context, channels.TurnRequest) error { return nil }
func (noopChannelDriver) CancelMember(string, string, string)                  {}
func (noopChannelDriver) CloseMember(string, string, string)                   {}

// assertDialogControlVisible checks that a dialog control renders inside the
// given window bounds.
func assertDialogControlVisible(tst *testing.T, tt *ui.Tester, label string, w, h float32) {
	tst.Helper()
	r, ok := tt.Find(label)
	if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > w || r.Y+r.H > h {
		tst.Errorf("%q outside %.0fx%.0f: %+v", label, w, h, r)
	}
}

func themeLabel(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}

func setTestAppearance(a *App, dark bool) {
	a.appearance = "light"
	if dark {
		a.appearance = "dark"
		a.systemDark = true
	}
}

// attachFakeDaemon points the app at a fake local daemon socket.
func attachFakeDaemon(tst *testing.T, state *App, server *startServer) {
	tst.Helper()
	dir, err := os.MkdirTemp("/tmp", "codebay-policy-")
	if err != nil {
		tst.Fatal(err)
	}
	tst.Cleanup(func() { _ = os.RemoveAll(dir) })
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), server)
	if err != nil {
		tst.Fatal(err)
	}
	tst.Cleanup(func() { listener.Close() })
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		tst.Fatal(err)
	}
	tst.Cleanup(func() { client.Close() })
	state.agentRPC = client
}

// newFakeFeishuApp mounts an in-process channel daemon and stubs the Feishu RPC
// surface so tests can drive the bridge view without network calls.
func newFakeFeishuApp(t *testing.T, view feishuViewState, hook func(op string, payload map[string]any, view *feishuViewState) any) (*App, *feishuViewState, *[]string) {
	t.Helper()
	settingsTestHome(t)
	a := New()
	mountChannelsDaemon(t, a, &stubChannelDriver{})
	t.Cleanup(func() {
		a.stopFeishuTimers()
		a.closeChannels()
	})
	var mu sync.Mutex
	var ops []string
	cur := view
	if cur.Bindings == nil {
		cur.Bindings = map[string]feishuBinding{}
	}
	f := a.feishuState()
	f.view = cur
	f.rpcFn = func(op string, payload map[string]any, out any) error {
		mu.Lock()
		defer mu.Unlock()
		ops = append(ops, op)
		var resp any
		if op == "view" {
			resp = cur
		} else if hook != nil {
			resp = hook(op, payload, &cur)
		} else {
			resp = map[string]any{"ok": true}
		}
		if out != nil && resp != nil {
			raw, err := json.Marshal(resp)
			if err != nil {
				return err
			}
			return json.Unmarshal(raw, out)
		}
		return nil
	}
	return a, &cur, &ops
}
