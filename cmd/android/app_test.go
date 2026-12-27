package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/mobilechat"
)

// fakeToken is an obvious test fixture, not a credential.
const fakeToken = "unit-test-token-fixture-not-a-credential-abcdefghij"

const fakeEndpoint = "100.64.0.5:8787"

// fakeAPI is an in-memory chatAPI for UI tests.
type fakeAPI struct {
	mu sync.Mutex

	groups    []mobilechat.Group
	groupsErr error

	topics    map[string][]mobilechat.Topic
	topicsErr map[string]error

	msgs       map[string][]mobilechat.Message
	msgErr     map[string]error
	msgGate    map[string]chan struct{}
	msgCalls   map[string]int
	msgBefores map[string][]int64
	msgHook    func(ctx context.Context, groupID, topicID string, before int64) error

	sendErr   error
	sendGate  chan struct{}
	sends     []fakeSend
	sendCalls int
	nextTopic int

	// pageSize overrides the server's 50-message page for paging tests.
	pageSize int

	dms          []mobilechat.DM
	dmsErr       error
	contacts     []mobilechat.Contact
	contactsErr  error
	openDMCalls  []string
	openDMErr    error
	openDMGate   chan struct{}
	openDMResult *mobilechat.DM
}

type fakeSend struct {
	group, topic, text string
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		topics:     map[string][]mobilechat.Topic{},
		topicsErr:  map[string]error{},
		msgs:       map[string][]mobilechat.Message{},
		msgErr:     map[string]error{},
		msgGate:    map[string]chan struct{}{},
		msgCalls:   map[string]int{},
		msgBefores: map[string][]int64{},
	}
}

func fakeKey(group, topic string) string { return group + "/" + topic }

func (f *fakeAPI) Groups(ctx context.Context) ([]mobilechat.Group, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.groupsErr != nil {
		return nil, f.groupsErr
	}
	out := make([]mobilechat.Group, len(f.groups))
	copy(out, f.groups)
	return out, nil
}

func (f *fakeAPI) Topics(ctx context.Context, groupID string) ([]mobilechat.Topic, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.topicsErr[groupID]; err != nil {
		return nil, err
	}
	out := make([]mobilechat.Topic, len(f.topics[groupID]))
	copy(out, f.topics[groupID])
	return out, nil
}

func (f *fakeAPI) CreateTopic(ctx context.Context, groupID, title string) (mobilechat.Topic, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextTopic++
	tp := mobilechat.Topic{ID: fmt.Sprintf("t-new%d", f.nextTopic), Title: title}
	f.topics[groupID] = append(f.topics[groupID], tp)
	return tp, nil
}

func (f *fakeAPI) Messages(ctx context.Context, groupID, topicID string, before int64) (mobilechat.MessagesResponse, error) {
	key := fakeKey(groupID, topicID)
	f.mu.Lock()
	f.msgCalls[key]++
	f.msgBefores[key] = append(f.msgBefores[key], before)
	gate := f.msgGate[key]
	hook := f.msgHook
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return mobilechat.MessagesResponse{}, ctx.Err()
		}
	}
	if hook != nil {
		if err := hook(ctx, groupID, topicID, before); err != nil {
			return mobilechat.MessagesResponse{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.msgErr[key]; err != nil {
		return mobilechat.MessagesResponse{}, err
	}
	all := append([]mobilechat.Message(nil), f.msgs[key]...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	end := len(all)
	if before > 0 {
		end = 0
		for end < len(all) && all[end].ID < before {
			end++
		}
	}
	limit := f.pageSize
	if limit <= 0 {
		limit = 50
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	page := append([]mobilechat.Message(nil), all[start:end]...)
	return mobilechat.MessagesResponse{Messages: page, HasMore: start > 0}, nil
}

func (f *fakeAPI) DMs(ctx context.Context) ([]mobilechat.DM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dmsErr != nil {
		return nil, f.dmsErr
	}
	out := make([]mobilechat.DM, len(f.dms))
	copy(out, f.dms)
	return out, nil
}

func (f *fakeAPI) Contacts(ctx context.Context) ([]mobilechat.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.contactsErr != nil {
		return nil, f.contactsErr
	}
	out := make([]mobilechat.Contact, len(f.contacts))
	copy(out, f.contacts)
	return out, nil
}

func (f *fakeAPI) OpenDM(ctx context.Context, handle string) (mobilechat.DM, error) {
	f.mu.Lock()
	f.openDMCalls = append(f.openDMCalls, handle)
	gate := f.openDMGate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return mobilechat.DM{}, ctx.Err()
		}
	}
	f.mu.Lock()
	res, err := f.openDMResult, f.openDMErr
	f.mu.Unlock()
	if err != nil {
		return mobilechat.DM{}, err
	}
	if res != nil {
		return *res, nil
	}
	dm := mobilechat.DM{
		ID:      "dm-" + handle,
		TopicID: "tdm-" + handle,
		Peer:    mobilechat.Member{Handle: handle, Name: handle},
		Title:   handle,
	}
	f.mu.Lock()
	f.dms = append(f.dms, dm)
	f.mu.Unlock()
	return dm, nil
}

func (f *fakeAPI) SendMessage(ctx context.Context, groupID, topicID, text string) error {
	f.mu.Lock()
	f.sendCalls++
	gate := f.sendGate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sends = append(f.sends, fakeSend{groupID, topicID, text})
	return nil
}

func (f *fakeAPI) addMessage(group, topic string, m mobilechat.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeKey(group, topic)
	list := f.msgs[key]
	replaced := false
	for i := range list {
		if list[i].ID == m.ID {
			list[i] = m
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, m)
	}
	f.msgs[key] = list
}

func (f *fakeAPI) setStatus(group, topic string, id int64, status string) {
	f.mu.Lock()
	key := fakeKey(group, topic)
	list := f.msgs[key]
	for i := range list {
		if list[i].ID == id {
			list[i].Status = status
		}
	}
	f.mu.Unlock()
}

func (f *fakeAPI) setMsgErr(group, topic string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeKey(group, topic)
	if err == nil {
		delete(f.msgErr, key)
		return
	}
	f.msgErr[key] = err
}

func (f *fakeAPI) setMsgGate(group, topic string, gate chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeKey(group, topic)
	if gate == nil {
		delete(f.msgGate, key)
		return
	}
	f.msgGate[key] = gate
}

func (f *fakeAPI) messageBefores(group, topic string) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.msgBefores[fakeKey(group, topic)]...)
}

func (f *fakeAPI) setMsgHook(hook func(ctx context.Context, groupID, topicID string, before int64) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgHook = hook
}

func (f *fakeAPI) messagesCalls(group, topic string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.msgCalls[fakeKey(group, topic)]
}

func (f *fakeAPI) sentTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.sends))
	for i, s := range f.sends {
		out[i] = s.text
	}
	return out
}

func (f *fakeAPI) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendCalls
}

var (
	testPairCode     = strings.Repeat("A", 43)
	pairSessionToken = strings.Repeat("ab", 32)
)

func testPairQR(endpoint, code string) string {
	return fmt.Sprintf(`{"type":"codebay.chat.pair","v":1,"endpoint":%q,"code":%q}`, endpoint, code)
}

// fakePairDriver stands in for POST /v1/pair. It records how many times the
// app redeemed a scanned code so tests can assert no automatic retries and no
// duplicate submissions.
type fakePairDriver struct {
	mu           sync.Mutex
	calls        int
	lastEndpoint string
	token        string
	err          error
	gate         chan struct{}
	hook         func(ctx context.Context, invite mobilechat.PairInvite) (string, error)
}

func (p *fakePairDriver) pair(ctx context.Context, invite mobilechat.PairInvite) (string, error) {
	p.mu.Lock()
	p.calls++
	p.lastEndpoint = invite.Endpoint.String()
	gate, hook, token, err := p.gate, p.hook, p.token, p.err
	p.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if hook != nil {
		return hook(ctx, invite)
	}
	if err != nil {
		return "", err
	}
	if token == "" {
		return pairSessionToken, nil
	}
	return token, nil
}

func (p *fakePairDriver) callsCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *fakePairDriver) setErr(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
}

func (p *fakePairDriver) setGate(gate chan struct{}) {
	p.mu.Lock()
	p.gate = gate
	p.mu.Unlock()
}

func (p *fakePairDriver) setHook(hook func(ctx context.Context, invite mobilechat.PairInvite) (string, error)) {
	p.mu.Lock()
	p.hook = hook
	p.mu.Unlock()
}

func (p *fakePairDriver) endpoint() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastEndpoint
}

// fakeCamera serves the scanner session interface without touching real
// hardware, and tracks open/close calls and late callbacks.
type fakeCamera struct {
	mu      sync.Mutex
	seq     int
	current int
	opens   int
	closes  int
	active  bool
	onCode  func(string)
	fail    error
}

func (c *fakeCamera) newScanner(onCode func(string)) (*scannerSession, error) {
	c.mu.Lock()
	if c.fail != nil {
		err := c.fail
		c.mu.Unlock()
		return nil, err
	}
	c.seq++
	id := c.seq
	c.current = id
	c.opens++
	c.active = true
	c.onCode = onCode
	c.mu.Unlock()
	return &scannerSession{
		view: &ui.TestWebView{},
		closeFn: func() {
			c.mu.Lock()
			if c.current == id && c.active {
				c.active = false
				c.closes++
			}
			c.mu.Unlock()
		},
	}, nil
}

func (c *fakeCamera) setFail(err error) {
	c.mu.Lock()
	c.fail = err
	c.mu.Unlock()
}

func (c *fakeCamera) emit(text string) bool {
	c.mu.Lock()
	fn, active := c.onCode, c.active
	c.mu.Unlock()
	if fn == nil || !active {
		return false
	}
	fn(text)
	return true
}

func (c *fakeCamera) callback() func(string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.onCode
}

func (c *fakeCamera) stats() (opens, closes int, active bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opens, c.closes, c.active
}

// fakePermissions drives the injectable camera permission hooks.
type fakePermissions struct {
	mu            sync.Mutex
	checkStatus   cameraPermission
	requestStatus cameraPermission
	checkErr      error
	requestErr    error
	checks        int
	requests      int
	requestGate   chan struct{}
}

func newFakePermissions() *fakePermissions {
	return &fakePermissions{checkStatus: camGranted, requestStatus: camGranted}
}

func (p *fakePermissions) check() (cameraPermission, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checks++
	return p.checkStatus, p.checkErr
}

func (p *fakePermissions) request(ctx context.Context) (cameraPermission, error) {
	p.mu.Lock()
	p.requests++
	st, err, gate := p.requestStatus, p.requestErr, p.requestGate
	p.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return camUnknown, ctx.Err()
		}
	}
	return st, err
}

func (p *fakePermissions) setCheck(st cameraPermission) {
	p.mu.Lock()
	p.checkStatus = st
	p.mu.Unlock()
}

func (p *fakePermissions) setRequest(st cameraPermission) {
	p.mu.Lock()
	p.requestStatus = st
	p.mu.Unlock()
}

func (p *fakePermissions) setRequestGate(gate chan struct{}) {
	p.mu.Lock()
	p.requestGate = gate
	p.mu.Unlock()
}

func (p *fakePermissions) counts() (checks, requests int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checks, p.requests
}

type fakeSettings struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (s *fakeSettings) open() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.err
}

func (s *fakeSettings) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// testHarness bundles the app with its fake pairing backend, camera and
// permission hooks.
type testHarness struct {
	f        *fakeAPI
	app      *app
	pair     *fakePairDriver
	cam      *fakeCamera
	perms    *fakePermissions
	settings *fakeSettings
}

func newHarness(f *fakeAPI, mutate ...func(*Options)) *testHarness {
	h := &testHarness{
		f:        f,
		pair:     &fakePairDriver{},
		cam:      &fakeCamera{},
		perms:    newFakePermissions(),
		settings: &fakeSettings{},
	}
	opts := Options{
		NewAPI:             func(ep mobilechat.Endpoint, token string) (chatAPI, error) { return f, nil },
		Pair:               h.pair.pair,
		NewScanner:         h.cam.newScanner,
		CheckCamera:        h.perms.check,
		RequestCamera:      h.perms.request,
		OpenCameraSettings: h.settings.open,
		Poll:               mobilechat.PollOptions{Interval: 15 * time.Millisecond, MaxBackoff: 40 * time.Millisecond},
	}
	for _, m := range mutate {
		m(&opts)
	}
	h.app = NewApp(opts)
	return h
}

func newTestApp(f *fakeAPI) *app {
	return newHarness(f).app
}

// waitUntil pumps frames until cond holds, so posted UI updates land.
func waitUntil(t *testing.T, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		tt.Frame()
		if cond() {
			// Let route transitions finish before the next tap.
			tt.Advance(600 * time.Millisecond)
			tt.Frame()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s\ntexts: %q", what, tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// pump frames while sleeping, to let poll ticks run.
func pumpFor(tt *ui.Tester, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
}

// scanOnRoot taps the root scan button, waits for the camera and emits qr.
func (h *testHarness) scanOnRoot(t *testing.T, tt *ui.Tester, qr string) {
	t.Helper()
	if err := tt.Click("扫码配对"); err != nil {
		t.Fatalf("click scan to pair: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "camera scanning", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
	if !h.cam.emit(qr) {
		t.Fatal("camera was not active for emit")
	}
}

func (h *testHarness) connectViaUI(t *testing.T, tt *ui.Tester, endpoint string) {
	t.Helper()
	h.scanOnRoot(t, tt, testPairQR(endpoint, testPairCode))
	waitUntil(t, tt, "connected", func() bool { return h.app.connected.Peek() })
}

// rescan taps the failed-scan retry button, waits for the camera and emits qr.
func (h *testHarness) rescan(t *testing.T, tt *ui.Tester, qr string) {
	t.Helper()
	if err := tt.Click("重新扫码"); err != nil {
		t.Fatalf("click scan again: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "camera scanning again", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
	if !h.cam.emit(qr) {
		t.Fatal("camera was not active for rescan emit")
	}
}

func openChat(t *testing.T, tt *ui.Tester, group, topic string) {
	t.Helper()
	if err := tt.Click(group); err != nil {
		t.Fatalf("click group %q: %v; texts=%q", group, err, tt.Texts())
	}
	waitUntil(t, tt, "topics page", func() bool { return tt.HasText(topic) })
	if err := tt.Click(topic); err != nil {
		t.Fatalf("click topic %q: %v; texts=%q", topic, err, tt.Texts())
	}
}

// basicFake sets up one group, one topic and two messages.
func basicFake() *fakeAPI {
	f := newFakeAPI()
	f.groups = []mobilechat.Group{{
		ID:   "g1",
		Name: "研发群",
		Members: []mobilechat.Member{
			{Handle: "dev", Name: "Dev"},
			{Handle: "ops", Name: "Ops"},
		},
	}}
	f.topics["g1"] = []mobilechat.Topic{{ID: "t1", Title: "发布计划"}}
	f.addMessage("g1", "t1", mobilechat.Message{ID: 1, Sender: "Dev", Kind: mobilechat.KindMember, Text: "大家好", Status: mobilechat.StatusDone})
	f.addMessage("g1", "t1", mobilechat.Message{ID: 2, Sender: "Dev", Kind: mobilechat.KindMember, Text: "正在处理中", Status: mobilechat.StatusRunning})
	return f
}

func TestPairingRootHasNoManualInputs(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()
	if !tt.HasText("扫码配对") {
		t.Fatalf("scan-to-pair button missing; texts=%q", tt.Texts())
	}
	for _, manual := range []string{"桥接地址", "访问令牌", "Tailscale 地址", "令牌仅保存于内存"} {
		if tt.HasText(manual) {
			t.Fatalf("manual input UI still present (%s); texts=%q", manual, tt.Texts())
		}
		if err := tt.Focus(manual); err == nil {
			t.Fatalf("unexpected focusable manual input %q", manual)
		}
	}
}

func TestPairingInvalidQRRequiresRescan(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()

	if err := tt.Click("扫码配对"); err != nil {
		t.Fatalf("click scan to pair: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "camera scanning", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
	// Private-range endpoint is not a Tailscale IPv4 and must be rejected
	// before any network call.
	if !h.cam.emit(testPairQR("192.168.1.20:8787", testPairCode)) {
		t.Fatal("camera was not active")
	}
	waitUntil(t, tt, "invalid qr message", func() bool {
		return tt.HasText("二维码无效，请在电脑端刷新二维码后重新扫码。")
	})
	if n := h.pair.callsCount(); n != 0 {
		t.Fatalf("Pair called %d times for an invalid QR", n)
	}
	if _, _, active := h.cam.stats(); active {
		t.Fatal("camera must be released after a QR frame is handled")
	}
	if h.app.connected.Peek() {
		t.Fatal("must not connect after an invalid QR")
	}

	// A fresh scan succeeds.
	h.rescan(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if n := h.pair.callsCount(); n != 1 {
		t.Fatalf("Pair calls = %d, want 1", n)
	}
	if got := h.pair.endpoint(); got != fakeEndpoint {
		t.Fatalf("paired endpoint = %q, want %q", got, fakeEndpoint)
	}
}

func TestPairingRejectedCodeNoAutoRetryAndRescan(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	h.pair.setErr(&mobilechat.APIError{StatusCode: 401, Message: "pairing code rejected"})
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()

	h.scanOnRoot(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "rejected code message", func() bool {
		return tt.HasText("配对码无效、已过期或已被使用，请在电脑端刷新二维码后重新扫码。")
	})
	pumpFor(tt, 120*time.Millisecond)
	if n := h.pair.callsCount(); n != 1 {
		t.Fatalf("Pair calls = %d, want 1 (no automatic retry)", n)
	}
	if h.app.connected.Peek() {
		t.Fatal("must not connect on rejected code")
	}
	if _, _, active := h.cam.stats(); active {
		t.Fatal("camera must stay released after pairing rejection")
	}

	// The desktop refreshes the QR code; rescanning with a fresh code works.
	h.pair.setErr(nil)
	h.rescan(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if n := h.pair.callsCount(); n != 2 {
		t.Fatalf("Pair calls = %d, want 2 after rescan", n)
	}
}

func TestPairingSingleSubmissionAndStaleCallbacks(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	gate := make(chan struct{})
	h.pair.setGate(gate)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()

	h.scanOnRoot(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "pairing in flight", func() bool {
		return h.pair.callsCount() == 1 && tt.HasText("正在配对…")
	})
	oldCB := h.cam.callback()
	if oldCB == nil {
		t.Fatal("camera callback missing")
	}
	// A second frame while the first redemption is in flight must be dropped.
	if h.cam.emit(testPairQR(fakeEndpoint, testPairCode)) {
		t.Fatal("camera should have been released once the first frame was accepted")
	}
	oldCB(testPairQR(fakeEndpoint, testPairCode))
	oldCB(testPairQR(fakeEndpoint, testPairCode))
	pumpFor(tt, 50*time.Millisecond)
	if n := h.pair.callsCount(); n != 1 {
		t.Fatalf("Pair calls = %d while one was in flight, want 1", n)
	}
	close(gate)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })

	// Late callback from the old camera must not cross into the new session.
	oldCB(testPairQR(fakeEndpoint, testPairCode))
	pumpFor(tt, 60*time.Millisecond)
	if n := h.pair.callsCount(); n != 1 {
		t.Fatalf("stale callback triggered another Pair: calls=%d", n)
	}
	if !h.app.connected.Peek() || !tt.HasText("研发群") {
		t.Fatal("stale callback disturbed the established session")
	}

	// A brand-new scan after disconnecting uses a fresh generation; the old
	// callback still must not pair or replace the new session.
	if err := tt.Click("断开连接"); err != nil {
		t.Fatalf("disconnect: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "root page", func() bool { return tt.HasText("扫码配对") })
	h.scanOnRoot(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "reconnected", func() bool { return h.app.connected.Peek() })
	if n := h.pair.callsCount(); n != 2 {
		t.Fatalf("Pair calls after reconnect = %d, want 2", n)
	}
	oldCB(testPairQR(fakeEndpoint, testPairCode))
	pumpFor(tt, 60*time.Millisecond)
	if n := h.pair.callsCount(); n != 2 {
		t.Fatalf("stale pre-disconnect callback triggered Pair: calls=%d", n)
	}
}

func TestPairingInvalidSessionTokenRejected(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	h.pair.mu.Lock()
	h.pair.token = "not-a-valid-session-token"
	h.pair.mu.Unlock()
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()

	h.scanOnRoot(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "invalid response message", func() bool {
		return tt.HasText("配对响应无效，请在电脑端刷新二维码后重新扫码。")
	})
	if h.app.connected.Peek() || h.app.api != nil || h.app.token != "" {
		t.Fatal("invalid session token must not establish a session")
	}
	if n := h.pair.callsCount(); n != 1 {
		t.Fatalf("Pair calls = %d, want 1", n)
	}
	// The bad token value must never appear in UI text.
	for _, text := range tt.Texts() {
		if strings.Contains(text, "not-a-valid-session-token") {
			t.Fatalf("invalid token value leaked into UI: %q", text)
		}
	}

	h.pair.mu.Lock()
	h.pair.token = pairSessionToken
	h.pair.mu.Unlock()
	h.rescan(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "groups after valid rescan", func() bool { return tt.HasText("研发群") })
	if h.app.token != pairSessionToken {
		t.Fatal("valid session token was not installed after rescan")
	}
}

func TestPairingErrorsSanitized(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"expired or used", &mobilechat.APIError{StatusCode: 401, Message: "pairing code rejected"}, "配对码无效、已过期或已被使用，请在电脑端刷新二维码后重新扫码。"},
		{"tailscale offline", &mobilechat.APIError{StatusCode: 403, Message: "peer offline"}, "当前 Tailscale 连接不可用，请确认两端 Tailscale 在线后重新扫码。"},
		{"timeout", context.DeadlineExceeded, "请求超时，请检查 Tailscale 连接后重新扫码。"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAPI()
			h := newHarness(f)
			h.pair.setErr(tc.err)
			tt := ui.NewTester(h.app.View, 390, 800)
			defer h.app.Close()
			tt.Frame()
			h.scanOnRoot(t, tt, testPairQR(fakeEndpoint, testPairCode))
			waitUntil(t, tt, tc.name+" message", func() bool { return tt.HasText(tc.want) })
			if n := h.pair.callsCount(); n != 1 {
				t.Fatalf("Pair calls = %d, want 1", n)
			}
		})
	}

	t.Run("upstream error cannot echo code or qr", func(t *testing.T) {
		f := newFakeAPI()
		h := newHarness(f)
		qr := testPairQR(fakeEndpoint, testPairCode)
		h.pair.setErr(&mobilechat.APIError{StatusCode: 500, Message: "rejected " + testPairCode + " " + qr})
		tt := ui.NewTester(h.app.View, 390, 800)
		defer h.app.Close()
		tt.Frame()
		h.scanOnRoot(t, tt, qr)
		waitUntil(t, tt, "sanitized error", func() bool {
			return tt.HasText("rejected *** ***")
		})
		for _, text := range tt.Texts() {
			if strings.Contains(text, testPairCode) || strings.Contains(text, `"codebay.chat.pair"`) {
				t.Fatalf("secret leaked into UI text: %q", text)
			}
		}
	})
}

func TestPairingGroupsUnauthorizedDropsSession(t *testing.T) {
	f := newFakeAPI()
	f.groupsErr = &mobilechat.APIError{StatusCode: 401, Message: "unauthorized"}
	h := newHarness(f)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()

	h.scanOnRoot(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "paired session rejected", func() bool {
		return tt.HasText("配对后的会话已失效，请重新扫码。")
	})
	if tt.HasText("断开连接") {
		t.Fatal("should stay on the scan page after a rejected session")
	}
	if h.app.connected.Peek() || h.app.api != nil || h.app.token != "" {
		t.Fatal("rejected session must be cleared")
	}
	if n := h.pair.callsCount(); n != 1 {
		t.Fatalf("Pair calls = %d, want 1 (no automatic retry)", n)
	}
	if _, _, active := h.cam.stats(); active {
		t.Fatal("camera must be released after the session is dropped")
	}
}

func TestCameraPermissionDeniedAndSettings(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	h.perms.setCheck(camNotDetermined)
	h.perms.setRequest(camDenied)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()

	if err := tt.Click("扫码配对"); err != nil {
		t.Fatalf("click scan: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "permission denied message", func() bool {
		return tt.HasText("需要相机权限才能扫码。请在系统设置中允许相机权限后重试。")
	})
	if opens, _, _ := h.cam.stats(); opens != 0 {
		t.Fatalf("camera opened %d times without permission", opens)
	}
	if checks, requests := h.perms.counts(); checks != 1 || requests != 1 {
		t.Fatalf("permission calls check=%d request=%d, want 1/1", checks, requests)
	}
	if n := h.pair.callsCount(); n != 0 {
		t.Fatalf("Pair called %d times without camera", n)
	}

	if err := tt.Click("打开系统设置"); err != nil {
		t.Fatalf("open settings: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "settings opened", func() bool { return h.settings.count() == 1 })

	// Returning from settings with permission granted succeeds on retry.
	h.perms.setRequest(camGranted)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("retry permission: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "camera scanning after grant", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
	if !h.cam.emit(testPairQR(fakeEndpoint, testPairCode)) {
		t.Fatal("camera not active after permission grant")
	}
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
}

func TestCameraPermissionGrantedSkipsPrompt(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()
	if err := tt.Click("扫码配对"); err != nil {
		t.Fatalf("click scan: %v", err)
	}
	waitUntil(t, tt, "camera scanning", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
	if checks, requests := h.perms.counts(); checks != 1 || requests != 0 {
		t.Fatalf("permission calls check=%d request=%d, want 1/0", checks, requests)
	}
}

func TestCameraRestrictedShowsRetry(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	h.perms.setCheck(camRestricted)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()
	if err := tt.Click("扫码配对"); err != nil {
		t.Fatalf("click scan: %v", err)
	}
	waitUntil(t, tt, "restricted message", func() bool {
		return tt.HasText("系统限制了相机权限，无法扫码配对。")
	})
	if opens, _, _ := h.cam.stats(); opens != 0 {
		t.Fatalf("camera opened %d times when restricted", opens)
	}
	h.perms.setCheck(camGranted)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	waitUntil(t, tt, "camera scanning", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
}

func TestCameraStartFailureCanRetry(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	h.cam.setFail(errors.New("camera hardware busy"))
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()
	if err := tt.Click("扫码配对"); err != nil {
		t.Fatalf("click scan: %v", err)
	}
	waitUntil(t, tt, "camera start error", func() bool {
		return tt.HasText("无法启动相机，请检查相机权限后重试。")
	})
	if opens, _, active := h.cam.stats(); opens != 0 || active {
		t.Fatalf("unexpected camera state opens=%d active=%v", opens, active)
	}
	h.cam.setFail(nil)
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	waitUntil(t, tt, "camera scanning", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
}

func TestCameraReleasedOnSuspendAndBack(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()

	if err := tt.Click("扫码配对"); err != nil {
		t.Fatalf("click scan: %v", err)
	}
	waitUntil(t, tt, "camera active", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
	opens, closes, active := h.cam.stats()
	if opens != 1 || closes != 0 || !active {
		t.Fatalf("camera stats before suspend opens=%d closes=%d active=%v", opens, closes, active)
	}

	// Backgrounding must release the camera promptly and require a new scan.
	a.PostSuspend()
	waitUntil(t, tt, "camera released on suspend", func() bool {
		_, closes, active := h.cam.stats()
		return !active && closes == 1
	})
	if a.scanState.Peek() != scanIdle {
		t.Fatalf("scanState after suspend = %q, want idle", a.scanState.Peek())
	}
	a.PostResume()
	pumpFor(tt, 60*time.Millisecond)
	if _, _, active := h.cam.stats(); active {
		t.Fatal("camera must not reopen automatically on resume")
	}
	if err := tt.Click("开始扫码"); err != nil {
		t.Fatalf("start scanning after resume: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "camera active again", func() bool {
		opens, _, active := h.cam.stats()
		return active && opens == 2
	})

	// Leaving the scan page through the system back button releases it too.
	if err := tt.Click("‹ 返回"); err != nil {
		t.Fatalf("back from scan: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "root page after back", func() bool {
		_, closes, active := h.cam.stats()
		return !active && closes == 2 && tt.HasText("扫码配对")
	})
	if n := h.pair.callsCount(); n != 0 {
		t.Fatalf("Pair called %d times during cancelled scans", n)
	}
}

func TestSuspendCancelsInFlightPairing(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	gate := make(chan struct{})
	h.pair.setGate(gate)
	tt := ui.NewTester(h.app.View, 390, 800)
	defer h.app.Close()
	tt.Frame()

	h.scanOnRoot(t, tt, testPairQR(fakeEndpoint, testPairCode))
	waitUntil(t, tt, "pairing in flight", func() bool {
		return h.pair.callsCount() == 1 && tt.HasText("正在配对…")
	})
	h.app.PostSuspend()
	waitUntil(t, tt, "scan cancelled by suspend", func() bool {
		return h.app.scanState.Peek() == scanIdle
	})
	close(gate)
	pumpFor(tt, 80*time.Millisecond)
	if h.app.connected.Peek() {
		t.Fatal("cancelled pairing must not establish a session after resume")
	}
	if !tt.HasText("开始扫码") {
		t.Fatalf("scan page should offer a fresh scan; texts=%q", tt.Texts())
	}
}

func TestChatFlowAndStreaming(t *testing.T) {
	f := basicFake()
	var gotEP string
	var gotToken string
	h := newHarness(f, func(o *Options) {
		o.NewAPI = func(ep mobilechat.Endpoint, token string) (chatAPI, error) {
			gotEP = ep.String()
			gotToken = token
			return f, nil
		}
	})
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()

	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if gotEP != fakeEndpoint || gotToken != pairSessionToken {
		t.Fatalf("NewAPI got endpoint=%q token match=%v", gotEP, gotToken == pairSessionToken)
	}
	if !tt.HasText("2 位成员 · Dev, Ops") {
		t.Fatalf("group subtitle missing; texts=%q", tt.Texts())
	}

	openChat(t, tt, "研发群", "发布计划")
	waitUntil(t, tt, "initial messages", func() bool {
		return tt.HasText("大家好") && tt.HasText("正在处理中")
	})
	if !tt.HasText("回复中…") {
		t.Fatalf("running status badge missing; texts=%q", tt.Texts())
	}

	// Streaming: same ID flips from running to done in a later poll.
	f.setStatus("g1", "t1", 2, mobilechat.StatusDone)
	waitUntil(t, tt, "running badge cleared", func() bool { return !tt.HasText("回复中…") })
	if !tt.HasText("正在处理中") {
		t.Fatalf("done message lost; texts=%q", tt.Texts())
	}

	// Mention chip appends "@dev " to the draft.
	vm := a.chats[mobilechat.ChatKey{GroupID: "g1", TopicID: "t1"}]
	if vm == nil {
		t.Fatal("chat view model missing")
	}
	if err := tt.Focus("消息"); err != nil {
		t.Fatalf("focus composer: %v; texts=%q", err, tt.Texts())
	}
	tt.Type("hello")
	waitUntil(t, tt, "draft typed", func() bool { return vm.draft.Peek() == "hello" })
	if err := tt.Click("@dev"); err != nil {
		t.Fatalf("click mention chip: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "mention inserted", func() bool { return vm.draft.Peek() == "hello @dev " })

	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click send: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "message sent", func() bool { return len(f.sentTexts()) == 1 })
	if got := f.sentTexts()[0]; got != "hello @dev" {
		t.Fatalf("sent text = %q, want %q", got, "hello @dev")
	}
	waitUntil(t, tt, "draft cleared", func() bool { return vm.draft.Peek() == "" })

	// The reply dispatched by the bridge shows up on the next refresh.
	f.addMessage("g1", "t1", mobilechat.Message{ID: 3, Sender: "Dev", Kind: mobilechat.KindMember, Text: "收到，处理中", Status: mobilechat.StatusRunning})
	waitUntil(t, tt, "reply appears", func() bool { return tt.HasText("收到，处理中") })
	f.setStatus("g1", "t1", 3, mobilechat.StatusDone)
	waitUntil(t, tt, "reply done", func() bool { return !tt.HasText("回复中…") })
}

func TestOlderPaging(t *testing.T) {
	f := basicFake()
	f.pageSize = 3
	f.mu.Lock()
	f.msgs = map[string][]mobilechat.Message{}
	f.mu.Unlock()
	for i := 1; i <= 5; i++ {
		f.addMessage("g1", "t1", mobilechat.Message{
			ID:     int64(i),
			Sender: "Dev",
			Kind:   mobilechat.KindMember,
			Text:   fmt.Sprintf("消息%02d", i),
			Status: mobilechat.StatusDone,
		})
	}
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	openChat(t, tt, "研发群", "发布计划")

	vm := a.chats[mobilechat.ChatKey{GroupID: "g1", TopicID: "t1"}]
	waitUntil(t, tt, "latest page", func() bool { return tt.HasText("消息05") && tt.HasText("消息03") })
	if tt.HasText("消息02") {
		t.Fatalf("messages before the latest page should not be loaded yet")
	}
	if err := tt.Click("加载更早消息"); err != nil {
		t.Fatalf("click load older: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "older page", func() bool { return tt.HasText("消息01") && tt.HasText("消息02") })
	waitUntil(t, tt, "no older notice", func() bool { return tt.HasText("没有更早的消息了") })

	msgs := vm.msgs.Peek()
	if len(msgs) != 5 {
		t.Fatalf("loaded %d messages, want 5", len(msgs))
	}
	for i, m := range msgs {
		if m.ID != int64(i+1) {
			t.Fatalf("messages not in ascending ID order at %d: id=%d", i, m.ID)
		}
	}
}

func TestSendFailureKeepsDraftAndBlocksDuplicates(t *testing.T) {
	f := basicFake()
	gate := make(chan struct{})
	f.sendGate = gate
	f.sendErr = &mobilechat.APIError{StatusCode: 503, Message: "bridge unavailable"}
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	openChat(t, tt, "研发群", "发布计划")
	vm := a.chats[mobilechat.ChatKey{GroupID: "g1", TopicID: "t1"}]
	waitUntil(t, tt, "messages", func() bool { return tt.HasText("大家好") })

	if err := tt.Focus("消息"); err != nil {
		t.Fatalf("focus composer: %v; texts=%q", err, tt.Texts())
	}
	tt.Type("请重试这条")
	waitUntil(t, tt, "draft typed", func() bool { return vm.draft.Peek() == "请重试这条" })
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click send: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "sending state", func() bool { return tt.HasText("发送中…") })
	// A second tap while the first write is in flight must not send again.
	if err := tt.Click("发送中…"); err == nil {
		// The button is disabled: a tap must be a no-op, not a second write.
		tt.Frame()
	}
	if n := f.calls(); n != 1 {
		t.Fatalf("SendMessage called %d times while one was in flight", n)
	}
	close(gate)
	waitUntil(t, tt, "send error shown", func() bool { return tt.HasText("bridge unavailable") && !tt.HasText("发送中…") })
	if got := vm.draft.Peek(); got != "请重试这条" {
		t.Fatalf("draft after failure = %q, want kept text", got)
	}

	// Retry succeeds and clears the draft.
	f.mu.Lock()
	f.sendErr = nil
	f.mu.Unlock()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click retry send: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "retry sent", func() bool { return len(f.sentTexts()) == 1 })
	if got := f.sentTexts()[0]; got != "请重试这条" {
		t.Fatalf("retried text = %q", got)
	}
	waitUntil(t, tt, "draft cleared", func() bool { return vm.draft.Peek() == "" })
	waitUntil(t, tt, "send error cleared", func() bool { return !tt.HasText("bridge unavailable") })
}

func TestSessionUnauthorizedPromptsRescan(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	openChat(t, tt, "研发群", "发布计划")
	waitUntil(t, tt, "messages", func() bool { return tt.HasText("大家好") })

	f.setMsgErr("g1", "t1", &mobilechat.APIError{StatusCode: 401, Message: "unauthorized"})
	waitUntil(t, tt, "unauthorized banner", func() bool {
		return tt.HasText("令牌无效或已过期，请重新连接")
	})
	if err := tt.Click("重新连接"); err != nil {
		t.Fatalf("click reconnect: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "root scan page after 401", func() bool {
		return tt.HasText("扫码配对") && a.token == "" && !a.connected.Peek()
	})
	if a.api != nil {
		t.Fatal("api still set after reconnect reset")
	}
}

func TestOfflineReconnectAndRetry(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	openChat(t, tt, "研发群", "发布计划")
	waitUntil(t, tt, "messages", func() bool { return tt.HasText("大家好") })

	// Upstream goes down: banner appears, polling keeps retrying.
	f.setMsgErr("g1", "t1", &mobilechat.APIError{StatusCode: 503, Message: "upstream down"})
	waitUntil(t, tt, "offline banner", func() bool { return tt.HasText("连接中断：upstream down") })

	// Automatic recovery on the next backoff tick.
	f.setMsgErr("g1", "t1", nil)
	f.addMessage("g1", "t1", mobilechat.Message{ID: 3, Sender: "Dev", Kind: mobilechat.KindMember, Text: "自动恢复后的消息", Status: mobilechat.StatusDone})
	waitUntil(t, tt, "auto recovered", func() bool {
		return tt.HasText("自动恢复后的消息") && !tt.HasText("连接中断：upstream down")
	})

	// Manual retry restarts the loop immediately.
	f.setMsgErr("g1", "t1", &mobilechat.APIError{StatusCode: 503, Message: "upstream down"})
	waitUntil(t, tt, "offline banner again", func() bool { return tt.HasText("连接中断：upstream down") })
	f.setMsgErr("g1", "t1", nil)
	f.addMessage("g1", "t1", mobilechat.Message{ID: 4, Sender: "Dev", Kind: mobilechat.KindMember, Text: "手动重试后的消息", Status: mobilechat.StatusDone})
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("click retry: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "manual recovered", func() bool {
		return tt.HasText("手动重试后的消息") && !tt.HasText("连接中断：upstream down")
	})
}

func TestSuspendResumeCatchUp(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	openChat(t, tt, "研发群", "发布计划")
	waitUntil(t, tt, "messages", func() bool { return tt.HasText("大家好") })

	// Background: polling stops and the paused notice shows.
	a.PostSuspend()
	waitUntil(t, tt, "paused notice", func() bool { return tt.HasText("已暂停刷新，回到前台后自动恢复") })
	before := f.messagesCalls("g1", "t1")
	f.addMessage("g1", "t1", mobilechat.Message{ID: 3, Sender: "Dev", Kind: mobilechat.KindMember, Text: "后台期间的消息", Status: mobilechat.StatusDone})
	pumpFor(tt, 120*time.Millisecond)
	if after := f.messagesCalls("g1", "t1"); after != before {
		t.Fatalf("polling continued in background: calls %d -> %d", before, after)
	}
	if tt.HasText("后台期间的消息") {
		t.Fatalf("message fetched while suspended")
	}

	// Foreground: immediate catch-up fetch.
	a.PostResume()
	waitUntil(t, tt, "catch-up message", func() bool {
		return tt.HasText("后台期间的消息") && !tt.HasText("已暂停刷新，回到前台后自动恢复")
	})
}

func TestSwitchTopicsNoCrossTalk(t *testing.T) {
	f := basicFake()
	f.topics["g1"] = []mobilechat.Topic{{ID: "t1", Title: "话题一"}, {ID: "t2", Title: "话题二"}}
	f.addMessage("g1", "t1", mobilechat.Message{ID: 1, Sender: "Dev", Kind: mobilechat.KindMember, Text: "话题一的内容", Status: mobilechat.StatusDone})
	f.addMessage("g1", "t2", mobilechat.Message{ID: 1, Sender: "Ops", Kind: mobilechat.KindMember, Text: "话题二的内容", Status: mobilechat.StatusDone})
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if err := tt.Click("研发群"); err != nil {
		t.Fatalf("click group: %v", err)
	}
	waitUntil(t, tt, "topics page", func() bool { return tt.HasText("话题一") && tt.HasText("话题二") })

	// Enter topic one, then immediately go back before its poll returns.
	gate := make(chan struct{})
	f.setMsgGate("g1", "t1", gate)
	if err := tt.Click("话题一"); err != nil {
		t.Fatalf("click topic one: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "topic one poll started", func() bool { return f.messagesCalls("g1", "t1") > 0 })
	// Go back to topics using the back button.
	if err := tt.Click("‹ 返回"); err != nil {
		t.Fatalf("go back: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "topics page again", func() bool { return tt.HasText("话题二") })
	// Enter topic two and load its messages.
	if err := tt.Click("话题二"); err != nil {
		t.Fatalf("click topic two: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "topic two messages", func() bool { return tt.HasText("话题二的内容") })
	// Release the stale topic-one response: it must not appear in topic two.
	close(gate)
	pumpFor(tt, 80*time.Millisecond)
	if tt.HasText("话题一的内容") {
		t.Fatalf("topic one response leaked into topic two; texts=%q", tt.Texts())
	}
	if !tt.HasText("话题二的内容") {
		t.Fatalf("topic two message disappeared; texts=%q", tt.Texts())
	}

	// Switch back to topic one: now its messages load.
	f.setMsgGate("g1", "t1", nil)
	if err := tt.Click("‹ 返回"); err != nil {
		t.Fatalf("go back: %v", err)
	}
	waitUntil(t, tt, "topics page third", func() bool { return tt.HasText("话题一") })
	if err := tt.Click("话题一"); err != nil {
		t.Fatalf("click topic one again: %v", err)
	}
	waitUntil(t, tt, "topic one messages", func() bool { return tt.HasText("话题一的内容") })
	if tt.HasText("话题二的内容") {
		t.Fatalf("topic two message leaked into topic one")
	}
}

func TestNewTopicFlow(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if err := tt.Click("研发群"); err != nil {
		t.Fatalf("click group: %v", err)
	}
	waitUntil(t, tt, "topics page", func() bool { return tt.HasText("发布计划") })
	if err := tt.Click("新建话题"); err != nil {
		t.Fatalf("click new topic: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "new topic page", func() bool { return tt.HasText("话题标题（最多 200 字）") })
	if err := tt.Focus("话题标题"); err != nil {
		t.Fatalf("focus title: %v; texts=%q", err, tt.Texts())
	}
	tt.Type("新话题")
	waitUntil(t, tt, "title typed", func() bool { return a.newTopicTitle.Peek() == "新话题" })
	if err := tt.Click("创建"); err != nil {
		t.Fatalf("click create: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "entered new topic", func() bool { return tt.HasText("还没有消息，发一条开始对话。") })
	if err := tt.Click("‹ 返回"); err != nil {
		t.Fatalf("back: %v", err)
	}
	waitUntil(t, tt, "new topic in list", func() bool { return tt.HasText("新话题") })
}

func TestDisconnectClearsToken(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if err := tt.Click("断开连接"); err != nil {
		t.Fatalf("click disconnect: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "back on scan-to-pair page", func() bool {
		return !tt.HasText("研发群") && tt.HasText("扫码配对")
	})
	if tok := a.token; tok != "" {
		t.Fatalf("token still in memory after disconnect (len=%d)", len(tok))
	}
	if a.api != nil || a.connected.Peek() {
		t.Fatalf("session not cleared after disconnect")
	}
	if _, _, active := h.cam.stats(); active {
		t.Fatal("camera active after disconnect")
	}
}

func TestEnglishLocaleAndDarkTheme(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTesterWith(a.View, 390, 800, ui.TesterOptions{Dark: true})
	defer a.Close()
	tt.SetLocale("en-US")
	tt.Frame()
	if !tt.HasText("Scan to pair") {
		t.Fatalf("english scan button missing; texts=%q", tt.Texts())
	}
	for _, manual := range []string{"Bridge address", "Access token", "Tailscale address"} {
		if tt.HasText(manual) {
			t.Fatalf("manual input label %q present in A2 UI; texts=%q", manual, tt.Texts())
		}
	}
	if err := tt.Click("Scan to pair"); err != nil {
		t.Fatalf("click scan to pair: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "english camera scanning", func() bool {
		_, _, active := h.cam.stats()
		return active
	})
	if !h.cam.emit(testPairQR(fakeEndpoint, testPairCode)) {
		t.Fatal("camera not active (english locale)")
	}
	waitUntil(t, tt, "english groups page", func() bool { return tt.HasText("Groups") && tt.HasText("Disconnect") })
	if err := tt.Click("研发群"); err != nil {
		t.Fatalf("click group: %v", err)
	}
	waitUntil(t, tt, "english topics page", func() bool { return tt.HasText("New topic") })
	tt.SetDark(false)
	tt.Frame()
}

func TestMentionRanges(t *testing.T) {
	col := s.Palette.Accent
	got := mentionRanges("你好 @dev 和 @ops", col)
	if len(got) != 2 {
		t.Fatalf("got %d ranges, want 2: %+v", len(got), got)
	}
	if got[0].Start != 3 || got[0].End != 7 {
		t.Fatalf("first range = [%d,%d), want [3,7)", got[0].Start, got[0].End)
	}
	if got[1].Start != 10 || got[1].End != 14 {
		t.Fatalf("second range = [%d,%d), want [10,14)", got[1].Start, got[1].End)
	}
	if got := mentionRanges("plain text", col); got != nil {
		t.Fatalf("plain text should have no ranges: %+v", got)
	}
	if got := mentionRanges("email@example.com", col); got != nil {
		t.Fatalf("email-like text should not highlight: %+v", got)
	}
}

// Ensure errors.Is works with the fake's error plumbing.
var _ = errors.Is
var _ = strings.Contains

func msgIDs(list []mobilechat.Message) []int64 {
	out := make([]int64, len(list))
	for i, m := range list {
		out[i] = m.ID
	}
	return out
}

func TestFetchLatestWithCatchUpNonContiguous(t *testing.T) {
	f := newFakeAPI()
	f.pageSize = 4
	for _, id := range []int64{10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110, 120} {
		f.addMessage("g1", "t1", mobilechat.Message{ID: id, Text: fmt.Sprintf("m%d", id)})
	}
	resp, older, err := fetchLatestWithCatchUp(context.Background(), f, "g1", "t1", 30)
	if err != nil {
		t.Fatalf("fetchLatestWithCatchUp: %v", err)
	}
	if got := msgIDs(resp.Messages); fmt.Sprint(got) != "[90 100 110 120]" {
		t.Fatalf("latest ids = %v", got)
	}
	if len(older) != 2 {
		t.Fatalf("older pages = %d, want 2", len(older))
	}
	if got := msgIDs(older[0].Messages); fmt.Sprint(got) != "[50 60 70 80]" {
		t.Fatalf("older[0] ids = %v", got)
	}
	if got := msgIDs(older[1].Messages); fmt.Sprint(got) != "[10 20 30 40]" {
		t.Fatalf("older[1] ids = %v", got)
	}
	if got := fmt.Sprint(f.messageBefores("g1", "t1")); got != "[0 90 50]" {
		t.Fatalf("before sequence = %s, want [0 90 50]", got)
	}

	// A latest window that already overlaps the known boundary needs no walk.
	f2 := newFakeAPI()
	f2.pageSize = 4
	for id := int64(1); id <= 10; id++ {
		f2.addMessage("g1", "t1", mobilechat.Message{ID: id})
	}
	resp, older, err = fetchLatestWithCatchUp(context.Background(), f2, "g1", "t1", 9)
	if err != nil || len(older) != 0 || len(resp.Messages) != 4 {
		t.Fatalf("overlap fetch: resp=%d older=%d err=%v", len(resp.Messages), len(older), err)
	}
	if got := fmt.Sprint(f2.messageBefores("g1", "t1")); got != "[0]" {
		t.Fatalf("overlap before sequence = %s, want [0]", got)
	}
}

func TestFetchLatestWithCatchUpFailureAndRetry(t *testing.T) {
	f := newFakeAPI()
	f.pageSize = 4
	for id := int64(1); id <= 12; id++ {
		f.addMessage("g1", "t1", mobilechat.Message{ID: id})
	}
	boom := &mobilechat.APIError{StatusCode: 503, Message: "bridge unavailable"}
	f.setMsgHook(func(ctx context.Context, groupID, topicID string, before int64) error {
		if before == 5 {
			return boom
		}
		return nil
	})
	resp, older, err := fetchLatestWithCatchUp(context.Background(), f, "g1", "t1", 3)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if len(resp.Messages) != 0 || len(older) != 0 {
		t.Fatalf("failed catch-up must be discarded: resp=%d older=%d", len(resp.Messages), len(older))
	}
	// Retry from the unchanged boundary succeeds with the full chain.
	f.setMsgHook(nil)
	resp, older, err = fetchLatestWithCatchUp(context.Background(), f, "g1", "t1", 3)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(older) != 2 || len(resp.Messages) != 4 {
		t.Fatalf("retry got resp=%d older=%d, want 4 and 2", len(resp.Messages), len(older))
	}
	if got := fmt.Sprint(f.messageBefores("g1", "t1")); got != "[0 9 5 0 9 5]" {
		t.Fatalf("before sequence = %s", got)
	}
}

func TestFetchLatestWithCatchUpCanceled(t *testing.T) {
	f := newFakeAPI()
	f.pageSize = 4
	for id := int64(1); id <= 12; id++ {
		f.addMessage("g1", "t1", mobilechat.Message{ID: id})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.setMsgHook(func(hctx context.Context, groupID, topicID string, before int64) error {
		if before == 5 {
			cancel()
			<-hctx.Done()
			return hctx.Err()
		}
		return nil
	})
	resp, older, err := fetchLatestWithCatchUp(ctx, f, "g1", "t1", 3)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(resp.Messages) != 0 || len(older) != 0 {
		t.Fatalf("canceled catch-up must be discarded")
	}
}

func TestResumeCatchUpFillsPageGap(t *testing.T) {
	f := basicFake()
	f.mu.Lock()
	f.msgs = map[string][]mobilechat.Message{}
	f.mu.Unlock()
	for i := 1; i <= 50; i++ {
		f.addMessage("g1", "t1", mobilechat.Message{
			ID:     int64(i),
			Sender: "Dev",
			Kind:   mobilechat.KindMember,
			Text:   fmt.Sprintf("旧消息%03d", i),
			Status: mobilechat.StatusDone,
		})
	}
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	openChat(t, tt, "研发群", "发布计划")
	vm := a.chats[mobilechat.ChatKey{GroupID: "g1", TopicID: "t1"}]
	waitUntil(t, tt, "initial page", func() bool {
		return tt.HasText("旧消息050") && len(vm.msgs.Peek()) == 50
	})

	// 60 messages arrive while the app is in the background: more than one
	// 50-message page, so a plain latest fetch would return 61..110 only.
	a.PostSuspend()
	waitUntil(t, tt, "paused notice", func() bool { return tt.HasText("已暂停刷新，回到前台后自动恢复") })
	for i := 51; i <= 110; i++ {
		f.addMessage("g1", "t1", mobilechat.Message{
			ID:     int64(i),
			Sender: "Dev",
			Kind:   mobilechat.KindMember,
			Text:   fmt.Sprintf("新消息%03d", i),
			Status: mobilechat.StatusDone,
		})
	}
	a.PostResume()
	waitUntil(t, tt, "catch-up completes", func() bool {
		return len(vm.msgs.Peek()) == 110 && tt.HasText("新消息110")
	})
	msgs := vm.msgs.Peek()
	for i, m := range msgs {
		if m.ID != int64(i+1) {
			t.Fatalf("gap in merged messages at %d: id=%d", i, m.ID)
		}
	}
	if !tt.HasText("新消息110") {
		t.Fatalf("newest message missing; texts=%q", tt.Texts())
	}
	var seen61 int
	var found51 bool
	for _, m := range msgs {
		if m.ID == 51 && m.Text == "新消息051" {
			found51 = true
		}
	}
	if !found51 {
		t.Fatal("message 51 was skipped during catch-up")
	}
	for _, before := range f.messageBefores("g1", "t1") {
		if before == 61 {
			seen61++
		}
	}
	if seen61 != 1 {
		t.Fatalf("expected exactly one catch-up request before=61, got %d (befores=%v)", seen61, f.messageBefores("g1", "t1"))
	}
	if vm.chat.HasMore {
		t.Fatal("HasMore must stay false: catch-up did not reach the oldest loaded message")
	}
}

func TestForbiddenRecoversAndKeepsDraft(t *testing.T) {
	f := basicFake()
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	openChat(t, tt, "研发群", "发布计划")
	vm := a.chats[mobilechat.ChatKey{GroupID: "g1", TopicID: "t1"}]
	waitUntil(t, tt, "messages", func() bool { return tt.HasText("大家好") })
	if err := tt.Focus("消息"); err != nil {
		t.Fatalf("focus composer: %v; texts=%q", err, tt.Texts())
	}
	tt.Type("草稿不丢")
	waitUntil(t, tt, "draft typed", func() bool { return vm.draft.Peek() == "草稿不丢" })

	// 403 from the bridge (peer node temporarily offline) is recoverable.
	f.setMsgErr("g1", "t1", &mobilechat.APIError{StatusCode: 403, Message: "对端节点暂时离线"})
	waitUntil(t, tt, "offline banner for 403", func() bool {
		return tt.HasText("连接中断：对端节点暂时离线")
	})
	if tt.HasText("令牌无效或已过期，请重新连接") {
		t.Fatalf("403 must not be reported as an invalid token; texts=%q", tt.Texts())
	}
	if a.connState.Peek() == stateUnauthorized {
		t.Fatal("403 must not mark the session unauthorized")
	}
	if a.poll == nil || a.api == nil {
		t.Fatal("403 must not stop polling or clear the session")
	}
	if got := vm.draft.Peek(); got != "草稿不丢" {
		t.Fatalf("draft after 403 poll = %q", got)
	}

	// Bridge recovers: next poll returns 200 and resumes normal updates.
	f.setMsgErr("g1", "t1", nil)
	f.addMessage("g1", "t1", mobilechat.Message{ID: 3, Sender: "Dev", Kind: mobilechat.KindMember, Text: "403 恢复后的消息", Status: mobilechat.StatusDone})
	waitUntil(t, tt, "recovered after 403", func() bool {
		return tt.HasText("403 恢复后的消息") && !tt.HasText("连接中断：对端节点暂时离线")
	})
	if a.connState.Peek() != stateOnline {
		t.Fatalf("connState = %q, want online", a.connState.Peek())
	}
	if got := vm.draft.Peek(); got != "草稿不丢" {
		t.Fatalf("draft after recovery = %q", got)
	}

	// A 403 on send keeps the draft, allows a manual retry, and does not
	// stop polling or mark the token invalid.
	f.mu.Lock()
	f.sendErr = &mobilechat.APIError{StatusCode: 403, Message: "对端节点暂时不可达"}
	f.mu.Unlock()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click send: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "send 403 shown", func() bool {
		return tt.HasText("对端节点暂时不可达") && !tt.HasText("发送中…")
	})
	if f.calls() != 1 {
		t.Fatalf("SendMessage calls = %d, want 1 (no automatic retry)", f.calls())
	}
	if got := vm.draft.Peek(); got != "草稿不丢" {
		t.Fatalf("draft after send 403 = %q", got)
	}
	if a.connState.Peek() == stateUnauthorized || a.poll == nil {
		t.Fatal("send 403 must not turn the session unauthorized")
	}
	f.mu.Lock()
	f.sendErr = nil
	f.mu.Unlock()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("click retry send: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "send retry succeeds", func() bool { return len(f.sentTexts()) == 1 })
	if got := f.sentTexts()[0]; got != "草稿不丢" {
		t.Fatalf("sent text = %q", got)
	}
	waitUntil(t, tt, "draft cleared", func() bool { return vm.draft.Peek() == "" })
}

func TestTopicsFilterVerifySheetToolsAndThreads(t *testing.T) {
	f := newFakeAPI()
	f.groups = []mobilechat.Group{{ID: "g1", Name: "研发群", Members: []mobilechat.Member{{Handle: "dev", Name: "Dev"}}}}
	f.topics["g1"] = []mobilechat.Topic{
		{ID: "t1", Title: "发布计划", Status: "open", DoneMeans: "完成标准：全部通过",
			Verify: mobilechat.Verify{State: "fail", Command: "go test ./...", At: "2026-01-02T03:04:05Z"}},
		{ID: "t2", Title: "回归检查", Status: "resolved", DoneMeans: "回归通过",
			Verify: mobilechat.Verify{State: "pass", Command: "make build"}},
		{ID: "t3", Title: "正在验收", Verify: mobilechat.Verify{State: "running"}},
		{ID: "t4", Title: "根因复核", ParentMsgID: 10},
	}
	f.addMessage("g1", "t1", mobilechat.Message{
		ID: 10, Sender: "Dev", SenderHandle: "dev", Kind: mobilechat.KindMember,
		Text: "回归用例已补全", Status: mobilechat.StatusDone, CreatedAt: "2026-01-02T03:04:05Z", DurationMs: 1500,
		Tools: []mobilechat.Tool{
			{Name: "run_tests", Kind: "shell", Status: "done", DurationMs: 500},
			{Name: "read_file", Kind: "file", Status: "done", DurationMs: 300},
		},
	})
	h := newHarness(f)
	a := h.app
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if err := tt.Click("研发群"); err != nil {
		t.Fatalf("click group: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "topics page", func() bool { return tt.HasText("发布计划") && tt.HasText("FAIL 1") })
	for _, label := range []string{"全部 4", "PASS 1", "验收中 1", "FAIL 1"} {
		if !tt.HasText(label) {
			t.Fatalf("missing filter chip %q; texts=%q", label, tt.Texts())
		}
	}
	if err := tt.Click("FAIL 1"); err != nil {
		t.Fatalf("click fail filter: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "fail filter", func() bool {
		return tt.HasText("发布计划") && !tt.HasText("回归检查") && !tt.HasText("正在验收")
	})
	if err := tt.Click("全部 4"); err != nil {
		t.Fatalf("click all filter: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "all filter", func() bool { return tt.HasText("回归检查") && tt.HasText("正在验收") })
	if err := tt.Click("发布计划"); err != nil {
		t.Fatalf("open topic: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "chat page", func() bool {
		return tt.HasText("回归用例已补全")
	})
	for _, want := range []string{"完成标准：全部通过", "@dev", "▸ 已调用 2 项工具 · 1.5s", "关联话题：根因复核"} {
		if !tt.HasText(want) {
			t.Fatalf("chat missing %q; texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("完成标准：完成标准") {
		t.Fatalf("done-means prefix duplicated; texts=%q", tt.Texts())
	}
	if err := tt.Click("▸ 已调用 2 项工具 · 1.5s"); err != nil {
		t.Fatalf("expand tools: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "tools expanded", func() bool {
		return tt.HasText("· run_tests · shell · done · 500ms") && tt.HasText("· read_file · file · done · 300ms")
	})
	if err := tt.Click("▾ 已调用 2 项工具 · 1.5s"); err != nil {
		t.Fatalf("collapse tools: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "tools collapsed", func() bool { return !tt.HasText("· run_tests · shell · done · 500ms") })

	if err := tt.Click("验收详情"); err != nil {
		t.Fatalf("open verify: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "verify sheet", func() bool {
		return tt.HasText("FAIL · 验收未通过") && tt.HasText("机器验收") &&
			tt.HasText("go test ./...") && tt.HasText("完成标准")
	})
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("close verify: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "verify closed", func() bool { return !tt.HasText("FAIL · 验收未通过") })

	if err := tt.Click("关联话题：根因复核"); err != nil {
		t.Fatalf("open thread: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "thread chat", func() bool { return tt.HasText("还没有消息，发一条开始对话。") })
}
