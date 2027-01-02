package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// a 1x1 transparent PNG, enough to exercise decode/compress/attach paths.
const testPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestChannelComposerImageSend(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	h := mountChannelsDaemon(t, state, &stubChannelDriver{})
	drv := h.driver
	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "图片群"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := h.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev-lead", DisplayName: "开发主力", AgentKind: "claudeCode", WorkDir: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = m.ID
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "看图", Kind: channels.TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)

	seed := func() {
		state.channels.draftImages[top.ID] = []agentAttachment{
			{Name: "shot.png", IsImage: true, MimeType: "image/png", Data: testPNGBase64},
		}
	}
	seed()
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("shot.png"); !ok {
		t.Fatalf("draft picture chip not rendered; texts = %v", tt.Texts())
	}
	if err := tt.Click("移除图片"); err != nil {
		t.Fatalf("chip remove not clickable: %v", err)
	}
	tt.Frame()
	if len(state.channels.draftImages[top.ID]) != 0 {
		t.Fatalf("remove badge left %d draft images", len(state.channels.draftImages[top.ID]))
	}

	seed()
	state.refreshModel()
	tt.Frame()
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("send with only a picture not clickable: %v", err)
	}
	waitUntil(t, tt, func() bool { return len(drv.Turns()) == 1 && state.channels.sendPending[top.ID] == nil }, "channel image send confirmed")
	if turns := drv.Turns(); len(turns[0].Images) != 1 || turns[0].Images[0].Data != testPNGBase64 {
		t.Fatalf("turn images = %+v, want the drafted picture", turns)
	}
	if len(state.channels.draftImages[top.ID]) != 0 {
		t.Fatal("send must drain the draft pictures")
	}
	msgs, err := h.store.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var userMsg channels.Message
	for _, msg := range msgs {
		if msg.SenderType == channels.SenderUser {
			userMsg = msg
		}
	}
	if len(userMsg.Images) != 1 || userMsg.Images[0].Data != testPNGBase64 {
		t.Fatalf("stored user message images = %+v, want the sent picture", userMsg.Images)
	}
}

func TestChannelAddImageBytes(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	mountChannelsDaemon(t, state, &stubChannelDriver{})

	raw, err := base64.StdEncoding.DecodeString(testPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	state.channelAddImageBytes("top-x", raw)
	waitFor(t, func() bool {
		state.stateMu.Lock()
		defer state.stateMu.Unlock()
		return len(state.channels.draftImages["top-x"]) == 1
	}, "pasted picture never attached")
	state.stateMu.Lock()
	att := state.channels.draftImages["top-x"][0]
	count := len(state.channels.draftImages["top-x"])
	state.stateMu.Unlock()
	if !att.IsImage || att.MimeType == "" || att.Data == "" {
		t.Fatalf("attachment = %+v, want an encoded image", att)
	}
	state.channelAddImageBytes("top-x", make([]byte, (8<<20)+1))
	state.stateMu.Lock()
	count = len(state.channels.draftImages["top-x"])
	state.stateMu.Unlock()
	if count != 1 {
		t.Fatal("an over-8MB paste must be rejected")
	}
}

func TestChannelMessageImagesAboveTextAndUniformSize(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	h := mountChannelsDaemon(tst, state, &stubChannelDriver{})

	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "图片排版群"})
	if err != nil {
		tst.Fatal(err)
	}
	top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "多图排版", Kind: channels.TopicFeature})
	if err != nil {
		tst.Fatal(err)
	}
	widePNG := makeTestPNGBase64(tst, 40, 10, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	tallPNG := makeTestPNGBase64(tst, 10, 40, color.RGBA{R: 0, G: 120, B: 255, A: 255})
	const caption = "这是一段比两张缩略图更宽的说明文本，用来确认上方图片严格靠右对齐而不是靠左对齐"
	msg, err := h.store.AppendMessage(channels.Message{
		ChannelID:  ch.ID,
		TopicID:    top.ID,
		SenderType: channels.SenderUser,
		Text:       caption,
		Images: []acp.Image{
			{Data: widePNG, MimeType: "image/png"},
			{Data: tallPNG, MimeType: "image/png"},
		},
		Status: channels.MessageDone,
	})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	img1, ok := tt.Find(t("图片", "Image") + " 1")
	if !ok {
		tst.Fatalf("first image tile missing; texts = %v", tt.Texts())
	}
	img2, ok := tt.Find(t("图片", "Image") + " 2")
	if !ok {
		tst.Fatalf("second image tile missing; texts = %v", tt.Texts())
	}
	textRect, ok := tt.Find(caption)
	if !ok {
		tst.Fatalf("message text missing; texts = %v", tt.Texts())
	}
	if img1.W != 112 || img1.H != 80 || img2.W != 112 || img2.H != 80 {
		tst.Fatalf("multi-image tiles should share uniform 112x80 frame; got img1=%v img2=%v", img1, img2)
	}
	if img1.Y != img2.Y {
		tst.Fatalf("multi-image tiles should align on same row; got img1.Y=%v img2.Y=%v", img1.Y, img2.Y)
	}
	if img1.Y+img1.H > textRect.Y {
		tst.Fatalf("images should render above text; got img1 bottom=%v textRect.Y=%v", img1.Y+img1.H, textRect.Y)
	}
	if diff := img1.X - textRect.X; diff < -2 || diff > 2 {
		tst.Fatalf("images should left-align with text inside bubble; got img1.X=%v textRect.X=%v", img1.X, textRect.X)
	}
	if err := tt.Hover(caption); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	quote, qOK := tt.Find(t("引用", "Quote"))
	moreLabel := fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), msg.ID)
	more, mOK := tt.Find(moreLabel)
	if !qOK || !mOK || quote.X != more.X || quote.Y <= more.Y {
		tst.Fatalf("expected quiet vertical message actions, quote=%v more=%v", quote, more)
	}
	if err := tt.Click(moreLabel); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("复制", "Copy")) {
		tst.Fatal("copy action missing from message menu")
	}
}

func TestChannelCopySentMessage(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	const body = `@Mac 继续核对
  保留缩进和 **Markdown**`
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: body, Status: channels.MessageDone})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 860)
	tt.Frame()
	if err := tt.Hover(body); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), msg.ID)); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("复制", "Copy")); err != nil {
		tst.Fatal(err)
	}
	if got := tt.Clipboard(); got != body {
		tst.Fatalf("clipboard = %q, want %q", got, body)
	}
	tt.Frame()
	if !tt.HasText(t("消息已复制", "Message copied")) {
		tst.Fatalf("missing copy toast: %v", tt.Texts())
	}
	if err := tt.Hover(body); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("引用", "Quote")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if q := a.channels.quotes[top.ID]; q.id != msg.ID || q.autoMention != "" || !tt.HasText(t("取消引用", "Remove quote")) {
		tst.Fatalf("wrong outgoing quote: %+v", q)
	}
	if err := tt.Click(t("取消引用", "Remove quote")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.channels.quotes[top.ID].id != 0 {
		tst.Fatal("quote not removed")
	}
}

func TestChannelPreviewCopyAndPaste(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	first := makeTestPNGBase64(tst, 30, 40, color.RGBA{R: 255, A: 255})
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, noisePicture(320, 180), nil); err != nil {
		tst.Fatal(err)
	}
	_, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Status: channels.MessageDone, Images: []acp.Image{
		{MimeType: "image/png", Data: first},
		{MimeType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(jpegData.Bytes())},
	}})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 860)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err, tt.Texts())
		}
		tt.Advance(250 * time.Millisecond)
	}
	click(t("图片", "Image") + " 1")
	label := t("复制图片", "Copy image")
	click(label)
	checkPNG := func() {
		tst.Helper()
		data, err := tt.ClipboardData().Read(transfer.PNG)
		if err != nil || base64.StdEncoding.EncodeToString(data) != first {
			tst.Fatalf("wrong picture on clipboard: %v", err)
		}
		tt.SetClipboard("")
	}
	checkPNG()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	checkPNG()
	if err := tt.RightClick(t("预览图片", "Preview image")); err != nil {
		tst.Fatal(err)
	}
	if err := tt.ChooseMenuItem(label); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	checkPNG()
	tt.Key(0, ui.KeyEscape)
	tt.Advance(350 * time.Millisecond)
	click(t("图片", "Image") + " 2")
	click(label)
	waitUntil(tst, tt, func() bool { b, _ := tt.ClipboardData().Read(transfer.PNG); return len(b) > 0 }, "JPEG to PNG clipboard")
	b, _ := tt.ClipboardData().Read(transfer.PNG)
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width != 320 || cfg.Height != 180 {
		tst.Fatalf("unexpected clipboard image: %+v %v", cfg, err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(350 * time.Millisecond)
	if a.imagePreviewRaw != nil {
		tst.Fatal("closed preview retained image")
	}
	a.channels.draftEditor.Focus()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyV)
	waitUntil(tst, tt, func() bool { return len(a.channels.draftImages[top.ID]) == 1 }, "paste copied image into channel")
	want, mime := compressImage(b, "image/png")
	if got := a.channels.draftImages[top.ID][0]; got.Data != base64.StdEncoding.EncodeToString(want) || got.MimeType != mime {
		tst.Fatal("wrong pasted image")
	}
}
