package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestMemberAvatarPicker(tst *testing.T) {
	a, ch, _, m := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	a.biliHosts = map[string]*biliHostState{
		"": {loaded: true, status: bilicontext.Status{Ready: false}},
	}
	st := a.channels
	edit := func(m channels.Member) {
		a.openEditMemberModal(m)
		st.memModalAgentsHost = memberAgentEnvKey("")
		st.memModalAgentInstalls = map[string]string{m.AgentKind: "/test/agent"}
	}
	edit(m)
	tt := ui.NewTester(a.channelsModals, 820, 700)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Advance(200 * time.Millisecond)
	}
	click("更换头像")
	click("头像 16")
	if st.memModalAvatar != "portrait:16" || tt.HasText("成员头像") {
		tst.Fatalf("unexpected draft %q %v", st.memModalAvatar, tt.Texts())
	}
	click("取消")
	saved, err := h.store.GetMember(m.ID)
	if err != nil || saved.Avatar != "" {
		tst.Fatal("cancel changed avatar", err)
	}
	edit(saved)
	tt.Frame()
	click("更换头像")
	click("头像 3")
	click("保存更新")
	fresh, err := h.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	saved, ok := fresh.MemberByID(m.ID)
	if !ok || saved.Avatar != "portrait:3" {
		tst.Fatalf("avatar not saved %q", saved.Avatar)
	}
	edit(saved)
	tt.Frame()
	click("更换头像")
	// A delayed channel snapshot must not remount the avatar popover.
	st.revision++
	a.notifyChannelsUI()
	tt.Frame()
	click("使用默认")
	click("保存更新")
	saved, err = h.store.GetMember(m.ID)
	if err != nil || saved.Avatar != "" {
		tst.Fatal("reset failed", err)
	}
	a.openMemberReuseModal(ch.ID, channels.Member{Handle: "peer", Avatar: "portrait:8", AgentKind: m.AgentKind, WorkDir: m.WorkDir})
	if st.memModalAvatar != "portrait:8" {
		tst.Fatal("reuse lost portrait")
	}
	a.openAddMemberModal(ch.ID)
	if st.memModalAvatar != "" {
		tst.Fatal("avatar leaked to new member")
	}
}

func TestMemberAvatarSource(t *testing.T) {
	st := &channelsState{}
	for i, src := range memberPortraits() {
		if src == nil {
			t.Fatalf("missing preset %d", i)
		}
	}
	for _, bad := range []string{"", "portrait:0", "portrait:17", "photo:???", "photo:YWJj"} {
		if st.avatarSource(bad) != nil {
			t.Fatal(bad)
		}
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "portrait.png"))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 480, 160))
	for y := range 160 {
		for x := 160; x < 320; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	f.Close()
	key, err := (&App{}).readMemberPhoto(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.Name()); err != nil {
		t.Fatal(err)
	}
	if src := st.avatarSource(key); src == nil || src != st.avatarSource(key) {
		t.Fatal("local copy not cached")
	}
	raw, err := json.Marshal(channels.Member{Avatar: key})
	if err != nil || bytes.Contains(raw, []byte("photo:")) {
		t.Fatal("local avatar in member JSON")
	}
}

func TestPersonalChannelAvatar(tst *testing.T) {
	settingsTestHome(tst)
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	// Avatar changes persist through the daemon's settings.patch RPC, which the
	// channels-only fixture does not mount; bind the full in-process daemon too.
	wireTestRPC(tst, a)
	a.settingsLoadOnce()
	a.switchMode(workspace.Channels)
	id := ch.Topics[0].ID
	for _, sender := range []channels.SenderType{channels.SenderUser, channels.SenderExternal} {
		if _, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: id, SenderType: sender, Text: "进度怎么样了？", Status: channels.MessageDone, CreatedAt: time.Now()}); err != nil {
			tst.Fatal(err)
		}
	}
	h.selectTopic(ch.ID, id)
	tt := ui.NewTester(a.View, 1400, 860)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(label, err, tt.Texts())
		}
		tt.Advance(time.Millisecond * 250)
	}
	if !tt.HasText("IM") || a.myChannelAvatar() != defaultChannelAvatar {
		tst.Fatal(tt.Texts())
	}
	click("更换我的头像")
	click("头像 6")
	values := loadTestSettings(tst)
	if settingsString(values, "ui", "channelAvatar") != "portrait:6" || a.myChannelAvatar() != "portrait:6" || !tt.HasText("IM") {
		tst.Fatal("avatar persistence or external sender failed")
	}
	a.OpenSettingsPageForRender(settingsPageIndex("general"))
	tt = ui.NewTester(a.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	click("更换我的头像")
	click("使用默认")
	if a.myChannelAvatar() != defaultChannelAvatar {
		tst.Fatal("failed to restore default")
	}
}
