package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/mobilechat"
)

func connectedFeishuHarness(t *testing.T, f *fakeAPI) (*testHarness, *ui.Tester) {
	t.Helper()
	h := newHarness(f)
	tt := ui.NewTester(h.app.View, 390, 800)
	t.Cleanup(h.app.Close)
	tt.Frame()
	h.connectViaUI(t, tt, fakeEndpoint)
	waitUntil(t, tt, "groups page", func() bool { return tt.HasText("研发群") })
	return h, tt
}

func TestHomeAggregatesGroupsDMsTopicsAndFilters(t *testing.T) {
	f := basicFake()
	f.dms = []mobilechat.DM{{
		ID: "dm1", TopicID: "tdm1",
		Peer:  mobilechat.Member{Handle: "lin", Name: "林夏"},
		Title: "林夏",
	}}
	f.contacts = []mobilechat.Contact{{Handle: "lin", Name: "林夏"}}
	h, tt := connectedFeishuHarness(t, f)
	_ = h
	waitUntil(t, tt, "home feed with topics and dms", func() bool {
		return tt.HasText("发布计划") && tt.HasText("林夏") && tt.HasText("群聊") && tt.HasText("私聊") && tt.HasText("话题")
	})
	// Topic rows from prefetch and DM rows appear together in the All feed.
	if !tt.HasText("研发群") {
		t.Fatalf("group missing from feed; texts=%q", tt.Texts())
	}
	// Filter to DMs only.
	if err := tt.Click("私聊"); err != nil {
		t.Fatalf("click dm filter: %v", err)
	}
	waitUntil(t, tt, "dm-only feed", func() bool {
		return tt.HasText("林夏") && !tt.HasText("研发群") && !tt.HasText("发布计划")
	})
	// Filter to groups only.
	if err := tt.Click("群聊"); err != nil {
		t.Fatalf("click group filter: %v", err)
	}
	waitUntil(t, tt, "group-only feed", func() bool {
		return tt.HasText("研发群") && !tt.HasText("林夏") && !tt.HasText("发布计划")
	})
	// Filter to topics only.
	if err := tt.Click("话题"); err != nil {
		t.Fatalf("click topic filter: %v", err)
	}
	waitUntil(t, tt, "topic-only feed", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		rows := h.app.homeRows.Peek()
		if len(rows) != 1 || rows[0].Kind != "topic" || rows[0].Title != "发布计划" || rows[0].ID != "g1" {
			return false
		}
		return tt.HasText("发布计划") && !tt.HasText("林夏")
	})
	// A topic row opens the conversation directly.
	if err := tt.Click("发布计划"); err != nil {
		t.Fatalf("click topic row: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "topic chat from feed", func() bool { return tt.HasText("大家好") })
}

func TestContactsOpensDMAndChats(t *testing.T) {
	f := basicFake()
	f.contacts = []mobilechat.Contact{{Handle: "lin", Name: "林夏"}}
	h, tt := connectedFeishuHarness(t, f)
	_ = h
	if err := tt.Click("通讯录"); err != nil {
		t.Fatalf("click contacts tab: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "contacts page", func() bool { return tt.HasText("林夏") && tt.HasText("@lin") })
	if err := tt.Click("林夏"); err != nil {
		t.Fatalf("click contact: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "dm chat opened", func() bool {
		return tt.HasText("还没有消息，发一条开始对话。")
	})
	f.mu.Lock()
	opens := append([]string(nil), f.openDMCalls...)
	f.mu.Unlock()
	if len(opens) != 1 || opens[0] != "lin" {
		t.Fatalf("OpenDM calls = %v, want [lin]", opens)
	}
	// DM chat sends to the DM conversation and topic, with no @ mentions.
	if err := tt.Focus("消息"); err != nil {
		t.Fatalf("focus dm composer: %v; texts=%q", err, tt.Texts())
	}
	tt.Type("你好，私聊一下")
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("send dm: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "dm send recorded", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.sends) != 1 {
			return false
		}
		return f.sends[0].group == "dm-lin" && f.sends[0].topic == "tdm-lin" && f.sends[0].text == "你好，私聊一下"
	})
	if tt.HasText("@lin") && tt.HasText("Dev") {
		t.Fatalf("dm composer should not show group mention chips; texts=%q", tt.Texts())
	}
	// Back returns to contacts; existing DM is reused without a new write.
	if err := tt.Click("‹ 返回"); err != nil {
		t.Fatalf("back to contacts: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "contacts again", func() bool { return tt.HasText("通讯录") && tt.HasText("@lin") })
	if err := tt.Click("林夏"); err != nil {
		t.Fatalf("click contact again: %v", err)
	}
	waitUntil(t, tt, "dm chat reopened", func() bool { return tt.HasText("还没有消息，发一条开始对话。") })
	f.mu.Lock()
	opens = append([]string(nil), f.openDMCalls...)
	f.mu.Unlock()
	if len(opens) != 1 {
		t.Fatalf("existing DM must be reused, OpenDM calls = %v", opens)
	}
}

func TestOpenDMDeduplicatesAndShowsSanitizedError(t *testing.T) {
	f := basicFake()
	f.contacts = []mobilechat.Contact{{Handle: "lin", Name: "林夏"}}
	const secret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	h, tt := connectedFeishuHarness(t, f)
	_ = h
	if err := tt.Click("通讯录"); err != nil {
		t.Fatalf("click contacts tab: %v", err)
	}
	waitUntil(t, tt, "contacts page", func() bool { return tt.HasText("林夏") })
	gate := make(chan struct{})
	f.mu.Lock()
	f.openDMGate = gate
	f.mu.Unlock()
	if err := tt.Click("林夏"); err != nil {
		t.Fatalf("click contact: %v", err)
	}
	waitUntil(t, tt, "open dm in flight", func() bool { return tt.HasText("正在打开私聊…") })
	// A second tap while opening must not issue another POST.
	f.mu.Lock()
	gateOpen := f.openDMGate
	f.openDMErr = errors.New("upstream rejected bearer " + secret)
	f.mu.Unlock()
	_ = gateOpen
	if err := tt.Click("林夏"); err != nil {
		t.Fatalf("second click contact: %v", err)
	}
	pumpFor(tt, 30*time.Millisecond)
	f.mu.Lock()
	calls := len(f.openDMCalls)
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("OpenDM calls while in flight = %d, want 1", calls)
	}
	close(gate)
	// The error is surfaced on the contacts page; the raw error is sanitized
	// by the client/describeErr layer and never shown as a token.
	waitUntil(t, tt, "open dm error shown", func() bool {
		return !tt.HasText("正在打开私聊…") && len(tt.Texts()) > 0
	})
	texts := strings.Join(tt.Texts(), " ")
	if strings.Contains(texts, secret) {
		t.Fatalf("secret leaked in UI texts: %q", texts)
	}
	if !tt.HasText("通讯录") {
		t.Fatalf("should remain on contacts page; texts=%q", tt.Texts())
	}
	// No automatic retry after failure.
	pumpFor(tt, 80*time.Millisecond)
	f.mu.Lock()
	calls = len(f.openDMCalls)
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("OpenDM must not auto-retry, calls = %d", calls)
	}
}

func TestMeTabStatsAndDisconnect(t *testing.T) {
	f := basicFake()
	f.contacts = []mobilechat.Contact{{Handle: "lin", Name: "林夏"}}
	f.dms = []mobilechat.DM{{
		ID: "dm1", TopicID: "tdm1",
		Peer:  mobilechat.Member{Handle: "lin", Name: "林夏"},
		Title: "林夏",
	}}
	h, tt := connectedFeishuHarness(t, f)
	waitUntil(t, tt, "directory loaded", func() bool { return tt.HasText("私聊") })
	if err := tt.Click("我的"); err != nil {
		t.Fatalf("click me tab: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "me page", func() bool {
		return tt.HasText("连接状态") && tt.HasText("已连接") && tt.HasText("断开连接")
	})
	if err := tt.Click("断开连接"); err != nil {
		t.Fatalf("disconnect from me: %v; texts=%q", err, tt.Texts())
	}
	waitUntil(t, tt, "root after disconnect", func() bool {
		return tt.HasText("扫码配对") && !tt.HasText("研发群")
	})
	if h.app.token != "" || h.app.api != nil || h.app.connected.Peek() {
		t.Fatal("session not cleared after disconnect")
	}
}

func TestOpenDMCanceledWhenDisconnected(t *testing.T) {
	f := basicFake()
	f.contacts = []mobilechat.Contact{{Handle: "lin", Name: "林夏"}}
	h, tt := connectedFeishuHarness(t, f)
	if err := tt.Click("通讯录"); err != nil {
		t.Fatalf("click contacts: %v", err)
	}
	waitUntil(t, tt, "contacts", func() bool { return tt.HasText("林夏") })
	gate := make(chan struct{})
	f.mu.Lock()
	f.openDMGate = gate
	f.mu.Unlock()
	if err := tt.Click("林夏"); err != nil {
		t.Fatalf("click contact: %v", err)
	}
	waitUntil(t, tt, "opening", func() bool { return tt.HasText("正在打开私聊…") })
	// Disconnect via app method while the request is in flight.
	h.app.disconnect()
	close(gate)
	pumpFor(tt, 80*time.Millisecond)
	if h.app.connected.Peek() {
		t.Fatal("stale OpenDM response reconnected the session")
	}
	if h.app.token != "" {
		t.Fatal("token restored after disconnect")
	}
	if !tt.HasText("扫码配对") {
		t.Fatalf("should stay on pairing page; texts=%q", tt.Texts())
	}
}

func TestHomeRefreshErrorKeepsConversations(t *testing.T) {
	f := basicFake()
	h, tt := connectedFeishuHarness(t, f)
	f.mu.Lock()
	f.dmsErr = &mobilechat.APIError{StatusCode: 502, Message: "bridge down"}
	f.mu.Unlock()
	if err := tt.Click("刷新"); err != nil {
		t.Fatalf("click refresh: %v", err)
	}
	waitUntil(t, tt, "dm error shown but group kept", func() bool {
		return tt.HasText("bridge down") && tt.HasText("研发群")
	})
	if !h.app.connected.Peek() {
		t.Fatal("directory refresh failure must not drop the session")
	}
}

func TestDMHelperUsesContext(t *testing.T) {
	// Sanity guard that fake OpenDM respects context cancellation used by the
	// app's timeout path.
	f := newFakeAPI()
	gate := make(chan struct{})
	f.openDMGate = gate
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.OpenDM(ctx, "lin"); !errors.Is(err, context.Canceled) {
		t.Fatalf("OpenDM ctx cancellation = %v", err)
	}
	close(gate)
}
