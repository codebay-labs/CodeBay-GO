package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestFeishuDaemonInputMirror(t *testing.T) {
	a := &App{settingsValues: map[string]any{"notifications": map[string]any{"isEnabled": false}}}
	st := &channelsState{sessions: map[string]*channelMemberSession{}}
	a.channels = st
	id := channels.SessionKey("c", "t", "m")
	emit := func(kind string, data any) {
		raw, e := json.Marshal(data)
		if e != nil {
			t.Fatal(e)
		}
		a.applyAgentEvent(protocol.Event{Type: kind, Payload: raw})
	}
	p := acpservice.RequestEvent{ID: id, ChannelAttempt: "turn", RequestID: 1, Request: acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "test"}}}
	emit(protocol.EventChannelApproval, p)
	if st.sessions[id] == nil || st.sessions[id].request == nil {
		t.Fatal("daemon approval not mirrored")
	}
	emit(protocol.EventChannelApproval, acpservice.ElicitEvent{ID: id, ChannelAttempt: "turn", RequestID: 2, Request: acp.ElicitationRequest{Message: "question"}})
	emit(protocol.EventChannelInputClosed, p)
	if st.sessions[id].request != nil || st.sessions[id].elicit == nil {
		t.Fatal("wrong request cleared")
	}
	p.RequestID = 2
	p.ChannelAttempt = "stale"
	emit(protocol.EventChannelInputClosed, p)
	if st.sessions[id].elicit == nil {
		t.Fatal("stale attempt cleared live input")
	}
	p.ChannelAttempt = "turn"
	emit(protocol.EventChannelInputClosed, p)
	if st.sessions[id].elicit != nil {
		t.Fatal("resolved input retained")
	}
}

// TestFeishuCrossTurnInputClosed proves a new approval card advances the
// mirrored attempt, so a late EventChannelInputClosed from an older turn can
// never clear the live card (and the live turn's own close still does).
func TestFeishuCrossTurnInputClosed(t *testing.T) {
	a := &App{settingsValues: map[string]any{"notifications": map[string]any{"isEnabled": false}}}
	st := &channelsState{sessions: map[string]*channelMemberSession{}}
	a.channels = st
	id := channels.SessionKey("c", "t", "m")
	emit := func(kind string, data any) {
		raw, e := json.Marshal(data)
		if e != nil {
			t.Fatal(e)
		}
		a.applyAgentEvent(protocol.Event{Type: kind, Payload: raw})
	}
	approval := func(attempt string, reqID int64) acpservice.RequestEvent {
		return acpservice.RequestEvent{
			ID: id, ChannelAttempt: attempt, RequestID: reqID,
			Request: acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "test"}},
		}
	}
	elicit := func(attempt string, reqID int64) acpservice.ElicitEvent {
		return acpservice.ElicitEvent{
			ID: id, ChannelAttempt: attempt, RequestID: reqID,
			Request: acp.ElicitationRequest{Message: "question"},
		}
	}

	// Turn 1 is answered and closed.
	emit(protocol.EventChannelApproval, approval("turn-1", 1))
	if st.sessions[id] == nil || st.sessions[id].request == nil {
		t.Fatal("turn-1 approval not mirrored")
	}
	emit(protocol.EventChannelInputClosed, approval("turn-1", 1))
	if st.sessions[id].request != nil {
		t.Fatal("turn-1 approval not cleared")
	}

	// Turn 2 arrives; a late close from turn 1 must not clear it.
	emit(protocol.EventChannelApproval, approval("turn-2", 2))
	if sess := st.sessions[id]; sess.attempt != "turn-2" || sess.request == nil {
		t.Fatalf("turn-2 approval state: attempt=%q request=%v", sess.attempt, sess.request)
	}
	emit(protocol.EventChannelInputClosed, approval("turn-1", 2))
	if st.sessions[id].request == nil {
		t.Fatal("stale turn-1 close cleared the turn-2 approval")
	}
	emit(protocol.EventChannelInputClosed, approval("turn-2", 2))
	if st.sessions[id].request != nil {
		t.Fatal("turn-2 approval not cleared by its own close")
	}

	// The same cross-turn rule applies to elicitation cards.
	emit(protocol.EventChannelApproval, approval("turn-3", 3))
	emit(protocol.EventChannelInputClosed, approval("turn-3", 3))
	emit(protocol.EventChannelApproval, elicit("turn-4", 4))
	if sess := st.sessions[id]; sess.attempt != "turn-4" || sess.elicit == nil {
		t.Fatalf("turn-4 elicitation state: attempt=%q elicit=%v", sess.attempt, sess.elicit)
	}
	emit(protocol.EventChannelInputClosed, approval("turn-3", 4))
	if st.sessions[id].elicit == nil {
		t.Fatal("stale turn-3 close cleared the turn-4 elicitation")
	}
	emit(protocol.EventChannelInputClosed, elicit("turn-4", 4))
	if st.sessions[id].elicit != nil {
		t.Fatal("turn-4 elicitation not cleared by its own close")
	}
}

func TestFeishuLegacyDaemonDetection(t *testing.T) {
	for _, tc := range []struct {
		methods []string
		legacy  bool
	}{
		{[]string{protocol.MethodFeishuRPCV2, protocol.MethodFeishuRPCV3}, true},
		{nil, false}, {[]string{"feishu.panel"}, true}, {[]string{protocol.MethodFeishuRPC}, true},
		{[]string{protocol.MethodFeishuRPC, protocol.MethodFeishuRPCV2}, true},
		{[]string{protocol.MethodFeishuRPCV4, protocol.MethodFeishuRPC}, false},
	} {
		if legacyFeishuDaemon(tc.methods) != tc.legacy {
			t.Errorf("incorrect Feishu capability check: %v", tc.methods)
		}
	}
}

func tinyQRPNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.Black)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestFeishuNativeSettingsPage(t *testing.T) {
	qr := tinyQRPNG(t)
	var savedApp string
	a, _, _ := newFakeFeishuApp(t, feishuViewState{
		App:        "cli_demo",
		Enabled:    true,
		Connection: "online",
		Bindings:   map[string]feishuBinding{},
		Channels:   []feishuChannelInfo{{ID: "ch-1", Name: "研发", Project: "CodeBay"}},
	}, func(op string, payload map[string]any, view *feishuViewState) any {
		switch op {
		case "save":
			savedApp, _ = payload["app"].(string)
			view.App = savedApp
			view.Enabled, _ = payload["enabled"].(bool)
			return map[string]any{"ok": true}
		case "begin":
			return map[string]any{"png": qr}
		case "poll":
			return map[string]any{"pending": true}
		}
		return map[string]any{"ok": true}
	})
	a.OpenSettingsPageForRender(settingsPageIndex("im"))
	tt := ui.NewTester(bindTestView(a, a.SettingsViewForRender()), 1060, 720)
	waitForCondition(t, tt, func() bool { return tt.HasText("已连接") }, "online badge")
	if !tt.HasText("IM 设置") || !tt.HasText("飞书") || tt.HasText("飞书集成") {
		t.Fatal("missing IM settings or Feishu tab")
	}
	if err := tt.Click("飞书"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("应用机器人") {
		t.Fatal("Feishu settings hidden")
	}

	if err := tt.Click("保存连接"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return savedApp == "cli_demo" && tt.HasText("飞书连接配置已保存") }, "save confirmation")

	if err := tt.Click("扫码创建机器人"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return a.feishuState().qrActive && tt.HasText("取消扫码") }, "QR image shown")

	if err := tt.Click("取消扫码"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return !a.feishuState().qrActive }, "QR cancelled")
}

func TestFeishuNativeChannelDockSync(t *testing.T) {
	var savedOpts feishuOptions
	a, cur, _ := newFakeFeishuApp(t, feishuViewState{
		App:        "cli_demo",
		Enabled:    true,
		Connection: "online",
		Bindings:   map[string]feishuBinding{},
	}, func(op string, payload map[string]any, view *feishuViewState) any {
		switch op {
		case "pair":
			cid, _ := payload["cid"].(string)
			view.Pair = feishuPairing{Channel: cid, Chat: "oc_123", Owner: "ou_owner"}
		case "confirm":
			cid, _ := payload["cid"].(string)
			view.Pair = feishuPairing{}
			view.Bindings[cid] = feishuBinding{
				Chat:  "oc_123",
				Owner: "ou_owner",
				feishuOptions: feishuOptions{
					Enabled: true, Auto: true, Notify: true, Reply: true, Control: true,
				},
			}
		case "channel":
			raw, _ := json.Marshal(payload["options"])
			_ = json.Unmarshal(raw, &savedOpts)
			cid, _ := payload["cid"].(string)
			b := view.Bindings[cid]
			b.feishuOptions = savedOpts
			view.Bindings[cid] = b
		}
		return map[string]any{"ok": true}
	})
	h := daemonFor(t, a)
	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay", Name: "研发"})
	if err != nil {
		t.Fatal(err)
	}
	h.selectTopic(ch.ID, ch.Topics[0].ID)
	a.channels.dock.topicID = ch.Topics[0].ID
	cur.Channels = []feishuChannelInfo{{ID: ch.ID, Name: ch.Name, Project: ch.ProjectKey}}
	a.feishuState().view.Channels = cur.Channels
	a.feishuState().loaded = true
	a.openEditChannelModalTab(ch, 3)

	tt := ui.NewTester(bindTestView(a, func() { a.channelsModals() }), 720, 900)
	tt.Frame()
	if err := tt.Click("生成绑定码"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("确认绑定") }, "confirm binding button")

	if err := tt.Click("确认绑定"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("保存群聊配置") && tt.HasText("oc_123") }, "bound channel controls")

	tt.Scroll(ui.Point{X: 360, Y: 450}, 0, 600)
	tt.Frame()
	if err := tt.Click("保存群聊配置"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return savedOpts.Enabled && tt.HasText("群聊飞书配置已保存") }, "channel saved")
}

func TestFeishuNativeTopicModal(t *testing.T) {
	a, cur, _ := newFakeFeishuApp(t, feishuViewState{
		App:        "cli_demo",
		Enabled:    true,
		Connection: "online",
		Bindings:   map[string]feishuBinding{},
	}, func(op string, payload map[string]any, view *feishuViewState) any {
		cid, _ := payload["cid"].(string)
		tid, _ := payload["tid"].(string)
		for i := range view.Channels {
			if view.Channels[i].ID != cid {
				continue
			}
			for j := range view.Channels[i].Topics {
				if view.Channels[i].Topics[j].ID != tid {
					continue
				}
				l := view.Channels[i].Topics[j].Link
				if l == nil {
					l = &feishuLink{Root: "om_root"}
					view.Channels[i].Topics[j].Link = l
				}
				switch op {
				case "pause":
					l.Paused = true
				case "resume":
					l.Paused = false
					l.Detached = false
				case "topic":
					var opts feishuOptions
					raw, _ := json.Marshal(payload["options"])
					_ = json.Unmarshal(raw, &opts)
					l.Override = &opts
				case "inherit":
					l.Override = nil
				case "detach":
					l.Detached = true
					l.Root = ""
				}
			}
		}
		return map[string]any{"ok": true}
	})
	h := daemonFor(t, a)
	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay", Name: "研发"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	f := a.feishuState()
	cur.Bindings[ch.ID] = feishuBinding{
		Chat:  "oc_123",
		Owner: "ou_owner",
		feishuOptions: feishuOptions{
			Enabled: true, Notify: true, Reply: true,
		},
	}
	cur.Channels = []feishuChannelInfo{{
		ID: ch.ID, Name: ch.Name, Project: ch.ProjectKey,
		Topics: []feishuTopicInfo{{ID: top.ID, Title: top.Title, Link: &feishuLink{Root: "om_root"}}},
	}}
	f.view.Bindings = map[string]feishuBinding{ch.ID: cur.Bindings[ch.ID]}
	// Simulate an RPC snapshot rather than sharing the fake server's links.
	data, err := json.Marshal(cur.Channels)
	if err != nil {
		t.Fatal(err)
	}
	f.view.Channels = nil
	if err = json.Unmarshal(data, &f.view.Channels); err != nil {
		t.Fatal(err)
	}
	f.loaded = true
	h.selectTopic(ch.ID, top.ID)
	// Mount the tester first so background refreshes posted while the modal
	// opens are queued onto the UI context instead of racing the mount.
	tt := ui.NewTester(bindTestView(a, func() { a.channelsModals() }), 900, 720)
	tt.Frame()
	a.openFeishuTopicModal(ch.ID, top.ID)
	waitForCondition(t, tt, func() bool { return tt.HasText("暂停同步") }, "topic modal open")

	if err := tt.Click("暂停同步"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("恢复同步") }, "topic paused")

	if err := tt.Click("话题独立配置"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("保存独立配置") }, "override mode")
	if err := tt.Click("保存独立配置"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("已保存话题独立配置") }, "override saved")

	if err := tt.Click("恢复继承"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("已恢复继承群聊配置") }, "inherit reset")

	if err := tt.Click("解除绑定"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("确认解绑") }, "confirm detach")
	if err := tt.Click("确认解绑"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("立即同步") }, "topic detached")
}

func TestFeishuNativeAccessSettings(t *testing.T) {
	b := feishuBinding{Chat: "chat", Owner: "admin", feishuOptions: feishuOptions{Enabled: true}}
	a, _, _ := newFakeFeishuApp(t, feishuViewState{Enabled: true, Connection: "online", AccessRequest: feishuPairing{Owner: "admin", Chat: "dm"}, Bindings: map[string]feishuBinding{"a": b}, Channels: []feishuChannelInfo{{ID: "a", Name: "开发群", Project: "CodeBay"}}}, func(op string, p map[string]any, v *feishuViewState) any {
		if op == "authorize" && p["owner"] == "admin" && p["chat"] == "dm" {
			v.PersonalOwner = "admin"
		}
		if op == "unbind" && p["cid"] == "a" && p["chat"] == "chat" {
			v.Bindings = map[string]feishuBinding{}
		}
		return map[string]any{"ok": true}
	})
	a.OpenSettingsPageForRender(settingsPageIndex("im"))
	tt := ui.NewTester(bindTestView(a, a.SettingsViewForRender()), 1060, 950)
	waitForCondition(t, tt, func() bool { return tt.HasText("确认本人身份") && !a.feishuState().loading }, "verify")
	if err := tt.Click("确认本人身份"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, tt, func() bool { return tt.HasText("已确认本人身份") }, "verified")
	for _, label := range []string{"解绑群聊", "确认解绑"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	waitForCondition(t, tt, func() bool {
		return tt.HasText("已解绑会话") && !tt.HasText("开发群 · CodeBay") && tt.HasText("已确认本人身份")
	}, "unlinked")
}

func TestFeishuIMSettingsSearch(t *testing.T) {
	page := settingsPageIndex("im")
	if page == 0 || settingsPageIndex("feishu") != page || settingsPageIcon("im") != "channels" {
		t.Fatal("IM routing")
	}
	for _, q := range []string{"IM", "飞书", "Feishu"} {
		found := false
		for _, r := range settingsSearchResults(q) {
			if r.page == page {
				found = true
			}
		}
		if !found {
			t.Errorf("missing IM page for %q", q)
		}
	}
}
