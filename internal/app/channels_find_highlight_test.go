package app

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// highlightColors counts pixels inside r that look like the find bar's
// ordinary (yellow) or current (orange) TextHighlight marks. The native
// defaults are translucent yellow/orange; blending them over either the light
// or dark card ground leaves R > G > B with a much wider R-G gap on the
// current orange mark than on an ordinary yellow mark.
func highlightColors(img *image.RGBA, r ui.Rect) (yellow, orange int) {
	x0 := max(int(r.X)-1, 0)
	y0 := max(int(r.Y)-1, 0)
	x1 := min(int(r.X+r.W)+2, img.Rect.Max.X)
	y1 := min(int(r.Y+r.H)+2, img.Rect.Max.Y)
	isOrange := func(c color.RGBA) bool {
		if !(c.R > c.G && c.G > c.B) {
			return false
		}
		rg := int(c.R) - int(c.G)
		gb := int(c.G) - int(c.B)
		return rg >= 40 && gb >= 20
	}
	isYellow := func(c color.RGBA) bool {
		if !(c.R > c.G && c.G > c.B) {
			return false
		}
		rg := int(c.R) - int(c.G)
		gb := int(c.G) - int(c.B)
		return gb-rg >= 15 && gb >= 15
	}
	// Native Intel and ARM font rasterizers blend the edge of the orange
	// current mark slightly differently. A warm pixel within two pixels
	// of an orange band is its antialias fringe, not a separate ordinary
	// match. Keep the same >=12 negative/positive threshold for genuinely
	// separate yellow bands, even if they are adjacent to the current match.
	nearOrange := func(x, y int) bool {
		for py := max(y-2, y0); py < min(y+3, y1); py++ {
			for px := max(x-2, x0); px < min(x+3, x1); px++ {
				if isOrange(img.RGBAAt(px, py)) {
					return true
				}
			}
		}
		return false
	}
	for y := y0; y < y1; y++ {
		orun, yrun := 0, 0
		flushOrange := func() {
			// The current-match mark is a translucent background band, so it
			// forms long horizontal runs. Red error glyphs can blend into the
			// same hue pixel-by-pixel, but never produce a band like this.
			if orun >= 6 {
				orange += orun
			}
			orun = 0
		}
		flushYellow := func() {
			if yrun >= 4 {
				yellow += yrun
			}
			yrun = 0
		}
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if isOrange(c) {
				orun++
				flushYellow()
				continue
			}
			flushOrange()
			if isYellow(c) && !nearOrange(x, y) {
				yrun++
				continue
			}
			flushYellow()
		}
		flushOrange()
		flushYellow()
	}
	return yellow, orange
}

func assertHighlightMark(t *testing.T, img *image.RGBA, r ui.Rect, where string, wantYellow, wantOrange bool) {
	t.Helper()
	yellow, orange := highlightColors(img, r)
	if wantYellow && yellow < 12 {
		t.Errorf("%s: yellow (ordinary) highlight pixels = %d, want >= 12", where, yellow)
	}
	// Antialiasing at an orange mark edge can leave a few yellow pixels.
	if !wantYellow && yellow >= 12 {
		t.Errorf("%s: unexpected yellow (ordinary) highlight pixels = %d", where, yellow)
	}
	if wantOrange && orange < 12 {
		t.Errorf("%s: orange (current) highlight pixels = %d, want >= 12; yellow=%d", where, orange, yellow)
	}
	if !wantOrange && orange != 0 {
		t.Errorf("%s: unexpected orange (current) highlight pixels = %d", where, orange)
	}
}

func selectCurrentChannelSearchResult(tst *testing.T, tt *ui.Tester, a *App) {
	tst.Helper()
	st := a.channels
	if st.findIdx < 0 || st.findIdx >= len(st.findMatches) {
		tst.Fatal("no selected search result")
	}
	id := st.findMatches[st.findIdx]
	if err := tt.Click(fmt.Sprintf(t("搜索结果 #%d", "Search result #%d"), id)); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if st.findOpen || !st.channelFindHighlightState().Active {
		tst.Fatal("result should close dialog and retain highlight")
	}
}

func TestChannelFindHighlightsTextAcrossMessagesAndThemes(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		dark := dark
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			settingsTestHome(tst)
			a, ch, _, mac := policyTestApp(tst, nil)
			h := daemonFor(tst, a)
			setTestAppearance(a, dark)
			a.palette = PaletteFor("", dark).onGround(a.terminalGround())
			top := ch.Topics[0]
			now := time.Now().Add(-10 * time.Minute)

			userText := "排查 AlphaToken 告警：alphatoken 重复出现"
			memberText := "日志 AlphaToken 已核查，另见 alphatoken 记录"
			toolOut := "found alphatoken and AlphaToken in handler.go"
			mUser, err := h.store.AppendMessage(channels.Message{
				ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
				Text: userText, Status: channels.MessageDone, CreatedAt: now,
			})
			if err != nil {
				tst.Fatal(err)
			}
			mMember, err := h.store.AppendMessage(channels.Message{
				ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
				SenderID: mac.ID, SenderName: mac.Label(),
				Text: memberText, Status: channels.MessageDone, CreatedAt: now.Add(time.Minute),
			})
			if err != nil {
				tst.Fatal(err)
			}
			mTool, err := h.store.AppendMessage(channels.Message{
				ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
				SenderID: mac.ID, SenderName: mac.Label(),
				Text: "工具调用完毕",
				Tools: []channels.ToolSummary{{
					Name: "bash", Command: "inspect handler.go", Output: toolOut,
					Status: "completed", EndedMs: 20, StartedMs: 10,
				}},
				Status: channels.MessageDone, CreatedAt: now.Add(2 * time.Minute),
			})
			if err != nil {
				tst.Fatal(err)
			}

			h.selectTopic(ch.ID, top.ID)
			a.switchMode(workspace.Channels)
			a.dockCollapsed = false
			h.refreshChannelsCache(ch.ID, top.ID)
			tt := ui.NewTester(a.View, 1280, 900)
			if dark {
				tt.SetDark(true)
			}
			tt.Frame()
			tt.Frame()

			findRect := func(text string) ui.Rect {
				tst.Helper()
				r, ok := tt.Find(text)
				if !ok {
					tst.Fatalf("text %q not rendered; texts = %v", text, tt.Texts())
				}
				return r
			}
			userRect := findRect(userText)
			memberRect := findRect(memberText)
			assertHighlightMark(tst, tt.Image(), userRect, "before search user", false, false)
			assertHighlightMark(tst, tt.Image(), memberRect, "before search member", false, false)

			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Type("AlphaToken")
			tt.Frame()
			tt.Frame()
			if !tt.HasText("3/3") {
				tst.Fatalf("expected 3 matches, texts = %v", tt.Texts())
			}
			if a.channels.highlightMsgID != mTool.ID || !a.channels.expandedTools[mTool.ID] {
				tst.Fatalf("expected newest tool match #%d focused and expanded; highlight=#%d expanded=%v",
					mTool.ID, a.channels.highlightMsgID, a.channels.expandedTools[mTool.ID])
			}
			// Search controls themselves must not contain message highlight paint.
			assertHighlightMark(tst, tt.Image(), findRect(t("搜索当前话题内容", "Search in this topic")), "find input", false, false)
			assertHighlightMark(tst, tt.Image(), findRect("3/3"), "find counter", false, false)
			selectCurrentChannelSearchResult(tst, tt, a)
			// Expand the nested tool item so its output detail is visible. The
			// clickable tool header itself is a control and stays unmarked.
			if err := tt.Click("inspect handler.go"); err != nil {
				tst.Fatalf("expand tool detail: %v; texts = %v", err, tt.Texts())
			}
			tt.Frame()
			toolRect := findRect(toolOut)
			img := tt.Image()
			assertHighlightMark(tst, img, findRect("inspect handler.go"), "tool header control", false, false)
			assertHighlightMark(tst, img, toolRect, fmt.Sprintf("%s current tool output", themeLabel(dark)), true, true)
			assertHighlightMark(tst, img, userRect, "ordinary user message", true, false)
			assertHighlightMark(tst, img, memberRect, "ordinary member message", true, false)

			// Previous 3/3 -> 2/3: the member message becomes current (first
			// occurrence orange, second yellow); the tool output turns all yellow.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if err := tt.Click(t("上一处", "Previous match")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("2/3") || a.channels.highlightMsgID != mMember.ID {
				tst.Fatalf("expected 2/3 focused on member #%d, got highlight=#%d texts=%v", mMember.ID, a.channels.highlightMsgID, tt.Texts())
			}
			selectCurrentChannelSearchResult(tst, tt, a)
			img = tt.Image()
			assertHighlightMark(tst, img, memberRect, "current member (first orange, rest yellow)", true, true)
			assertHighlightMark(tst, img, toolRect, "previous tool output now ordinary", true, false)
			assertHighlightMark(tst, img, userRect, "ordinary user message", true, false)

			// Previous 2/3 -> 1/3: user message becomes current; member goes all yellow.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if err := tt.Click(t("上一处", "Previous match")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("1/3") || a.channels.highlightMsgID != mUser.ID {
				tst.Fatalf("expected 1/3 focused on user #%d, got highlight=#%d texts=%v", mUser.ID, a.channels.highlightMsgID, tt.Texts())
			}
			selectCurrentChannelSearchResult(tst, tt, a)
			img = tt.Image()
			assertHighlightMark(tst, img, userRect, "current user (first orange, rest yellow)", true, true)
			assertHighlightMark(tst, img, memberRect, "previous member now ordinary", true, false)
			assertHighlightMark(tst, img, toolRect, "ordinary tool output", true, false)

			// Next cycles back to 2/3 and moves the orange mark with it.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if err := tt.Click(t("下一处", "Next match")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("2/3") || a.channels.highlightMsgID != mMember.ID {
				tst.Fatalf("expected wrap navigation to 2/3 on member #%d, got #%d", mMember.ID, a.channels.highlightMsgID)
			}
			selectCurrentChannelSearchResult(tst, tt, a)
			img = tt.Image()
			assertHighlightMark(tst, img, memberRect, "wrapped current member", true, true)
			assertHighlightMark(tst, img, userRect, "user ordinary after wrap", true, false)

			// Clearing the query removes all marks; close the modal to inspect paint.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Click(t("搜索当前话题内容", "Search in this topic"))
			tt.Frame()
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Key(0, ui.KeyBackspace)
			tt.Frame()
			tt.Frame()
			if _, ok := tt.Find("2/3"); ok {
				tst.Fatalf("expected counter cleared after empty query; texts = %v", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			tt.Advance(250 * time.Millisecond)
			img = tt.Image()
			assertHighlightMark(tst, img, userRect, "cleared user", false, false)
			assertHighlightMark(tst, img, memberRect, "cleared member", false, false)
			assertHighlightMark(tst, img, toolRect, "cleared tool", false, false)

			// Type an uppercase query to confirm case-insensitive marking again.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Type("ALPHATOKEN")
			tt.Frame()
			tt.Frame()
			if !tt.HasText("3/3") {
				tst.Fatalf("expected uppercase query to match 3 messages; texts = %v", tt.Texts())
			}
			selectCurrentChannelSearchResult(tst, tt, a)
			img = tt.Image()
			assertHighlightMark(tst, img, memberRect, "ordinary member uppercase query", true, false)
			assertHighlightMark(tst, img, userRect, "ordinary user uppercase query", true, false)

			// A Chinese query marks the matching message without touching the
			// other message that has no Chinese hit.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Click(t("搜索当前话题内容", "Search in this topic"))
			tt.Frame()
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("告警")
			tt.Frame()
			tt.Frame()
			if !tt.HasText("1/1") {
				tst.Fatalf("expected one Chinese match, texts = %v", tt.Texts())
			}
			selectCurrentChannelSearchResult(tst, tt, a)
			if hs := a.channels.channelFindHighlightState(); hs.Query != "告警" || hs.CurrentID != mUser.ID || !hs.Active {
				tst.Fatalf("Chinese search highlight state is stale: %+v", hs)
			}
			img = tt.Image()
			assertHighlightMark(tst, img, findRect(userText), "current Chinese user query", false, true)
			assertHighlightMark(tst, img, findRect(memberText), "member without Chinese hit", false, false)

			// Switching to another topic drops the old marks and does not carry
			// the query's orange/yellow state into the new topic.
			other, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "另一个话题"})
			if err != nil {
				tst.Fatal(err)
			}
			otherText := "另一个话题里也有 AlphaToken"
			if _, err := h.store.AppendMessage(channels.Message{
				ChannelID: ch.ID, TopicID: other.ID, SenderType: channels.SenderUser,
				Text: otherText, Status: channels.MessageDone, CreatedAt: now.Add(3 * time.Minute),
			}); err != nil {
				tst.Fatal(err)
			}
			h.selectTopic(ch.ID, other.ID)
			tt.Frame()
			tt.Frame()
			if a.channels.findOpen {
				tst.Fatalf("expected switching topics to close find")
			}
			otherRect := findRect(otherText)
			assertHighlightMark(tst, tt.Image(), otherRect, "new topic after switch", false, false)

			// Return to the original topic: no query, no residual marks.
			h.selectTopic(ch.ID, top.ID)
			tt.Frame()
			tt.Frame()
			assertHighlightMark(tst, tt.Image(), findRect(userText), "returned topic user", false, false)
			assertHighlightMark(tst, tt.Image(), findRect(memberText), "returned topic member", false, false)

			// Reopen, search, then close with Escape: marks disappear.
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Frame()
			tt.Type("alphatoken")
			tt.Frame()
			tt.Frame()
			if !tt.HasText("3/3") {
				tst.Fatal("expected match count before Escape")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if a.channels.findOpen {
				tst.Fatalf("expected Escape to close find")
			}
			assertHighlightMark(tst, tt.Image(), findRect(memberText), "after Escape", false, false)
			assertHighlightMark(tst, tt.Image(), findRect(userText), "after Escape user", false, false)
		})
	}
}

func TestChannelFindHighlightsSenderIDAndError(tst *testing.T) {
	settingsTestHome(tst)
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	now := time.Now().Add(-5 * time.Minute)
	nova, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "nova", DisplayName: "NovaAgent", AgentKind: "claudeCode",
		WorkDir: tst.TempDir(), Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	bodyText := "AlphaToken 处理中断"
	errorText := "AlphaToken timeout while calling API"
	msg, err := h.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: nova.ID, SenderName: nova.Label(),
		Text: bodyText, Error: errorText, Status: channels.MessageError, CreatedAt: now,
	})
	if err != nil {
		tst.Fatal(err)
	}

	h.selectTopic(ch.ID, top.ID)
	a.dockCollapsed = false
	h.refreshChannelsCache(ch.ID, top.ID)

	// Mount only the timeline so member labels are not ambiguous with the
	// channel sidebar's roster.
	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 1040, 820)
	tt.Frame()
	tt.Frame()
	findRect := func(text string) ui.Rect {
		tst.Helper()
		r, ok := tt.Find(text)
		if !ok {
			tst.Fatalf("text %q not rendered; texts = %v", text, tt.Texts())
		}
		return r
	}

	a.openChannelFind()
	a.onChannelFindQueryChanged(top.ID, "NovaAgent")
	tt.Frame()
	tt.Frame()
	tt.Frame()
	tt.Frame()
	selectCurrentChannelSearchResult(tst, tt, a)
	senderRect := findRect("NovaAgent")
	assertHighlightMark(tst, tt.Image(), senderRect, "sender label current", false, true)

	metaText := fmt.Sprintf("#%d · %s", msg.ID, msg.CreatedAt.Format("15:04"))
	a.onChannelFindQueryChanged(top.ID, fmt.Sprintf("#%d", msg.ID))
	tt.Frame()
	tt.Frame()
	tt.Frame()
	tt.Frame()
	assertHighlightMark(tst, tt.Image(), findRect(metaText), "message id current", false, true)

	// Body appears before the error block, so the current (first) match marks
	// the body orange and the later error match yellow.
	a.onChannelFindQueryChanged(top.ID, "AlphaToken")
	tt.Frame()
	tt.Frame()
	tt.Frame()
	tt.Frame()
	img := tt.Image()
	assertHighlightMark(tst, img, findRect(bodyText), "error message body current", false, true)
	assertHighlightMark(tst, img, findRect(errorText), "error detail later match ordinary", true, false)

	// Closing clears both marks.
	a.closeChannelFind()
	tt.Frame()
	tt.Frame()
	img = tt.Image()
	assertHighlightMark(tst, img, findRect(bodyText), "closed body", false, false)
	assertHighlightMark(tst, img, findRect(errorText), "closed error", false, false)
}

func TestChannelFindHighlightsChineseQueryAndDirectMessage(tst *testing.T) {
	settingsTestHome(tst)
	a, _, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	dm, err := h.store.CreateDMChannel(channels.Member{
		Handle: "helper", DisplayName: "Helper", AgentKind: "claudeCode",
		WorkDir: tst.TempDir(), Enabled: true,
	}, "")
	if err != nil {
		tst.Fatal(err)
	}
	if !dm.IsDM() || len(dm.Members) != 1 || len(dm.Topics) == 0 {
		tst.Fatalf("expected a direct-message channel with a member and topic, got %+v", dm)
	}
	top := dm.Topics[0]
	helper := dm.Members[0]
	now := time.Now().Add(-3 * time.Minute)
	userText := "请排查告警：夜间告警重复触发"
	memberText := "已确认告警来自测试环境，后续告警已静音"
	if _, err := h.store.AppendMessage(channels.Message{
		ChannelID: dm.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: userText, Status: channels.MessageDone, CreatedAt: now,
	}); err != nil {
		tst.Fatal(err)
	}
	if _, err := h.store.AppendMessage(channels.Message{
		ChannelID: dm.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: helper.ID, SenderName: helper.Label(),
		Text: memberText, Status: channels.MessageDone, CreatedAt: now.Add(time.Minute),
	}); err != nil {
		tst.Fatal(err)
	}

	h.selectTopic(dm.ID, top.ID)
	a.dockCollapsed = false
	h.refreshChannelsCache(dm.ID, top.ID)
	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 1000, 760)
	tt.Frame()
	tt.Frame()
	findRect := func(text string) ui.Rect {
		tst.Helper()
		r, ok := tt.Find(text)
		if !ok {
			tst.Fatalf("text %q not rendered; texts = %v", text, tt.Texts())
		}
		return r
	}

	// Leading/trailing spaces are trimmed, and the newest matching DM message
	// is current.
	a.openChannelFind()
	a.onChannelFindQueryChanged(top.ID, "  告警  ")
	tt.Frame()
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if a.channels.findLastQuery != "告警" || len(a.channels.findMatches) != 2 {
		tst.Fatalf("expected two Chinese DM matches, query=%q matches=%v", a.channels.findLastQuery, a.channels.findMatches)
	}
	selectCurrentChannelSearchResult(tst, tt, a)
	img := tt.Image()
	assertHighlightMark(tst, img, findRect(memberText), "DM current member Chinese match", true, true)
	assertHighlightMark(tst, img, findRect(userText), "DM ordinary user Chinese match", true, false)

	// Replacing the query drops the old marks and highlights only the new word.
	a.onChannelFindQueryChanged(top.ID, "测试环境")
	tt.Frame()
	tt.Frame()
	tt.Frame()
	tt.Frame()
	img = tt.Image()
	assertHighlightMark(tst, img, findRect(memberText), "DM replaced query current", false, true)
	assertHighlightMark(tst, img, findRect(userText), "DM replaced query no hit", false, false)

	a.closeChannelFind()
	tt.Frame()
	tt.Frame()
	assertHighlightMark(tst, tt.Image(), findRect(memberText), "DM closed query", false, false)
}

func TestChannelFindHighlightsStreamingBody(tst *testing.T) {
	h := newChannelsDaemon(tst)
	a := h.app

	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: "demo-project", Name: "stream-find"})
	if err != nil {
		tst.Fatal(err)
	}
	m, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", DisplayName: "Streamer", AgentKind: "codex",
		WorkDir: tst.TempDir(), Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	topID := ch.Topics[0].ID
	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 1000, 760)
	tt.Frame()
	h.selectTopic(ch.ID, topID)
	tt.Frame()
	if _, err := h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, topID, "start", []string{m.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	var msgID int64
	waitForCondition(tst, tt, func() bool {
		for _, mm := range a.channels.messages[topID] {
			if mm.SenderType == channels.SenderMember {
				msgID = mm.ID
				return true
			}
		}
		return false
	}, "streaming member message")
	if msgID == 0 {
		tst.Fatal("expected a streaming member message")
	}
	tt.Frame()

	a.openChannelFind()
	a.channels.findQuery = "Needle"
	a.onChannelFindQueryChanged(topID, "Needle")
	tt.Frame()
	if !tt.HasText(t("无匹配", "No matches")) {
		tst.Fatalf("expected no matches before stream text; texts = %v", tt.Texts())
	}

	h.hub.OnStreamText(ch.ID, topID, m.ID, "streaming Needle appears ", false)
	waitForCondition(tst, tt, func() bool { return tt.HasText("1/1") }, "stream match count")
	tt.Advance(2 * time.Second)
	tt.Frame()
	bodyRect := func() ui.Rect {
		// The streaming markdown paragraph combines chunk text into one node.
		for _, candidate := range []string{"streaming Needle appears", "streaming Needle appears and needle again"} {
			if r, ok := tt.Find(candidate); ok {
				return r
			}
		}
		tst.Fatalf("streaming body not found; texts = %v", tt.Texts())
		return ui.Rect{}
	}
	selectCurrentChannelSearchResult(tst, tt, a)
	assertHighlightMark(tst, tt.Image(), bodyRect(), "streaming current match", false, true)

	h.hub.OnStreamText(ch.ID, topID, m.ID, "and needle again", false)
	tt.Advance(2 * time.Second)
	waitForCondition(tst, tt, func() bool {
		return len(a.channels.findMatches) == 1 && tt.HasText("streaming Needle appears and needle again")
	}, "second stream chunk")
	tt.Frame()
	img := tt.Image()
	assertHighlightMark(tst, img, bodyRect(), "streaming current plus ordinary match", true, true)

	// A tool detail that mounts while the body is already highlighted takes
	// over the single orange current mark; the body matches fall back to yellow.
	if a.channels.expandedTools == nil {
		a.channels.expandedTools = map[int64]bool{}
	}
	if a.channels.expandedToolItems == nil {
		a.channels.expandedToolItems = map[string]bool{}
	}
	a.channels.expandedTools[msgID] = true
	a.channels.expandedToolItems[fmt.Sprintf("%d:0", msgID)] = true
	h.hub.OnToolUpdate(ch.ID, topID, m.ID, channels.ToolSummary{
		CallID: "call-1", Name: "bash", Command: "echo data", Output: "Needle tool detail",
		Status: "completed", StartedMs: 10, EndedMs: 20,
	})
	waitForCondition(tst, tt, func() bool { return tt.HasText("Needle tool detail") }, "streaming tool detail")
	tt.Advance(2 * time.Second)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	detailRect, ok := tt.Find("Needle tool detail")
	if !ok {
		tst.Fatalf("tool detail not rendered; texts = %v", tt.Texts())
	}
	img = tt.Image()
	assertHighlightMark(tst, img, detailRect, "tool detail current", false, true)
	assertHighlightMark(tst, img, bodyRect(), "body after tool mount ordinary", true, false)

	h.hub.OnTurnDone(context.Background(), ch.ID, topID, m.ID, "streaming Needle appears and needle again")
	waitForCondition(tst, tt, func() bool {
		latest, ok := a.channels.latestMessage(topID, msgID)
		return ok && latest.Status == channels.MessageDone && tt.HasText("streaming Needle appears and needle again")
	}, "completed streaming turn")
	tt.Advance(2 * time.Second)
	tt.Frame()
	assertHighlightMark(tst, tt.Image(), bodyRect(), "completed markdown after stream ordinary", true, false)
}

// The Intel renderer can produce a thin yellow antialias fringe on a current
// orange mark; a separate genuine yellow match must still count.
func TestFindHighlightRasterDistinguishesOrangeFringeFromOrdinaryMatch(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 80, 40))
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	fill(0, 0, 80, 40, color.RGBA{R: 25, G: 25, B: 25, A: 255})
	orange := color.RGBA{R: 190, G: 120, B: 60, A: 255}
	yellow := color.RGBA{R: 170, G: 155, B: 70, A: 255}
	fill(10, 10, 30, 24, orange)
	fill(10, 9, 30, 10, yellow)
	r := ui.Rect{X: 0, Y: 0, W: 80, H: 40}
	assertHighlightMark(t, img, r, "current only with native edge fringe", false, true)
	fill(40, 10, 60, 24, yellow)
	assertHighlightMark(t, img, r, "distinct ordinary result next to current", true, true)
}
