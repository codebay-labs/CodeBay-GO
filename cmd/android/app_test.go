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

func newTestApp(f *fakeAPI) *app {
	return NewApp(Options{
		NewAPI: func(ep mobilechat.Endpoint, token string) (chatAPI, error) { return f, nil },
		Poll:   mobilechat.PollOptions{Interval: 15 * time.Millisecond, MaxBackoff: 40 * time.Millisecond},
	})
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

func connectViaUI(t *testing.T, tt *ui.Tester, endpoint, token string) {
	t.Helper()
	if err := tt.Focus("桥接地址"); err != nil {
		t.Fatalf("focus address: %v; texts=%q", err, tt.Texts())
	}
	tt.Type(endpoint)
	if err := tt.Focus("访问令牌"); err != nil {
		t.Fatalf("focus token: %v; texts=%q", err, tt.Texts())
	}
	tt.Type(token)
	if err := tt.Click("连接"); err != nil {
		t.Fatalf("click connect: %v; texts=%q", err, tt.Texts())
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

func TestConnectValidation(t *testing.T) {
	t.Run("non-tailscale address rejected", func(t *testing.T) {
		f := newFakeAPI()
		calls := 0
		a := NewApp(Options{
			NewAPI: func(ep mobilechat.Endpoint, token string) (chatAPI, error) {
				calls++
				return f, nil
			},
			Poll: mobilechat.PollOptions{Interval: 15 * time.Millisecond, MaxBackoff: 40 * time.Millisecond},
		})
		tt := ui.NewTester(a.View, 390, 800)
		defer a.Close()
		tt.Frame()
		connectViaUI(t, tt, "192.168.1.20:8787", fakeToken)
		waitUntil(t, tt, "address error", func() bool {
			return tt.HasText("地址必须是 Tailscale IPv4 加端口，例如 100.x.x.x:8787")
		})
		if calls != 0 {
			t.Fatalf("NewAPI called %d times for invalid address", calls)
		}
	})

	t.Run("weak token rejected", func(t *testing.T) {
		f := newFakeAPI()
		calls := 0
		a := NewApp(Options{
			NewAPI: func(ep mobilechat.Endpoint, token string) (chatAPI, error) {
				calls++
				return f, nil
			},
			Poll: mobilechat.PollOptions{Interval: 15 * time.Millisecond, MaxBackoff: 40 * time.Millisecond},
		})
		tt := ui.NewTester(a.View, 390, 800)
		defer a.Close()
		tt.Frame()
		connectViaUI(t, tt, fakeEndpoint, "short-token")
		waitUntil(t, tt, "token error", func() bool {
			return tt.HasText("令牌格式无效（需要 32–512 位可打印字符）")
		})
		if calls != 0 {
			t.Fatalf("NewAPI called %d times for weak token", calls)
		}
	})
}

func TestChatFlowAndStreaming(t *testing.T) {
	f := basicFake()
	var gotEP string
	var gotToken string
	a := NewApp(Options{
		NewAPI: func(ep mobilechat.Endpoint, token string) (chatAPI, error) {
			gotEP = ep.String()
			gotToken = token
			return f, nil
		},
		Poll: mobilechat.PollOptions{Interval: 15 * time.Millisecond, MaxBackoff: 40 * time.Millisecond},
	})
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()

	connectViaUI(t, tt, fakeEndpoint, fakeToken)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if gotEP != fakeEndpoint || gotToken != fakeToken {
		t.Fatalf("NewAPI got endpoint=%q token match=%v", gotEP, gotToken == fakeToken)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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

func TestConnectUnauthorized(t *testing.T) {
	f := newFakeAPI()
	f.groupsErr = &mobilechat.APIError{StatusCode: 401, Message: "unauthorized"}
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
	waitUntil(t, tt, "unauthorized message", func() bool {
		return tt.HasText("令牌无效或已过期，请重新连接")
	})
	if tt.HasText("断开连接") {
		t.Fatalf("should stay on the connect page after 401")
	}
}

func TestOfflineReconnectAndRetry(t *testing.T) {
	f := basicFake()
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	if err := tt.Click("断开连接"); err != nil {
		t.Fatalf("click disconnect: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "back on connect page", func() bool { return !tt.HasText("研发群") && tt.HasText("连接") })
	if tok := a.token.Peek(); tok != "" {
		t.Fatalf("token still in memory after disconnect (len=%d)", len(tok))
	}
	if a.api != nil || a.connected.Peek() {
		t.Fatalf("session not cleared after disconnect")
	}
}

func TestEnglishLocaleAndDarkTheme(t *testing.T) {
	f := basicFake()
	a := newTestApp(f)
	tt := ui.NewTesterWith(a.View, 390, 800, ui.TesterOptions{Dark: true})
	defer a.Close()
	tt.SetLocale("en-US")
	tt.Frame()
	if !tt.HasText("Connect") || !tt.HasText("Bridge address") {
		t.Fatalf("english labels missing; texts=%q", tt.Texts())
	}
	if err := tt.Focus("Bridge address"); err != nil {
		t.Fatalf("focus bridge address: %v", err)
	}
	tt.Type(fakeEndpoint)
	if err := tt.Focus("Access token"); err != nil {
		t.Fatalf("focus access token: %v", err)
	}
	tt.Type(fakeToken)
	if err := tt.Click("Connect"); err != nil {
		t.Fatalf("click connect: %v", err)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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
	a := newTestApp(f)
	tt := ui.NewTester(a.View, 390, 800)
	defer a.Close()
	tt.Frame()
	connectViaUI(t, tt, fakeEndpoint, fakeToken)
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
