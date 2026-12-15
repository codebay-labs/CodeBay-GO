package channels

import (
	"context"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestBuildPromptImageOnlyMessage(t *testing.T) {
	ch := Channel{Members: []Member{{ID: "m1", Handle: "dev", DisplayName: "开发主力"}}}
	self := ch.Members[0]
	top := Topic{Title: "看图"}
	delta := []Message{
		{SenderType: SenderUser, SenderName: "你", Images: []acp.Image{{MimeType: "image/png", Data: "aGk="}}},
		{SenderType: SenderMember, SenderName: "空成员"},
	}
	out := BuildPrompt(ch, top, self, delta, nil, false, false)
	if !strings.Contains(out, "[图片 x1]") {
		t.Fatalf("prompt missing image placeholder:\n%s", out)
	}
	if strings.Contains(out, "空成员") {
		t.Fatalf("prompt should skip a message with neither text nor images:\n%s", out)
	}
}

func imagesTestHub(t *testing.T) (*Hub, *fakeDriver, Channel, Topic, Member) {
	t.Helper()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "图片频道"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "看图", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力", AgentKind: "claudeCode", WorkDir: "/tmp/a", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = m.ID
	if _, err := st.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	return hub, drv, ch, top, m
}

func TestSendUserMessageImagesOnly(t *testing.T) {
	ctx := context.Background()
	hub, drv, ch, top, m := imagesTestHub(t)
	imgs := []acp.Image{{MimeType: "image/png", Data: "aGk="}}
	msg, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "", []string{m.ID}, imgs)
	if err != nil {
		t.Fatal(err)
	}
	if msg.ID == 0 || len(msg.Images) != 1 {
		t.Fatalf("image-only message not recorded: %+v", msg)
	}
	req, ok := drv.pop()
	if !ok || len(req.Images) != 1 || req.Images[0].Data != "aGk=" {
		t.Fatalf("turn request images = %+v (ok=%v), want the sent picture", req.Images, ok)
	}
	if !strings.Contains(req.Prompt, "[图片 x1]") {
		t.Fatalf("prompt missing image placeholder:\n%s", req.Prompt)
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := drv.pop(); ok {
		t.Fatal("a message with neither text nor images must not trigger a turn")
	}
}

func TestQueuedTurnCarriesImages(t *testing.T) {
	ctx := context.Background()
	hub, drv, ch, top, m := imagesTestHub(t)
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "先跑", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := drv.pop(); !ok {
		t.Fatal("first turn missing")
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "", []string{m.ID}, []acp.Image{{MimeType: "image/png", Data: "aGk="}}); err != nil {
		t.Fatal(err)
	}
	if rt := hub.MemberStatus(ch.ID, top.ID, m.ID); rt.Queued != 1 {
		t.Fatalf("queued = %d, want 1 while the member runs", rt.Queued)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成")
	req, ok := drv.pop()
	if !ok || len(req.Images) != 1 || req.Images[0].Data != "aGk=" {
		t.Fatalf("drained queued turn images = %+v (ok=%v), want the queued picture", req.Images, ok)
	}
}
