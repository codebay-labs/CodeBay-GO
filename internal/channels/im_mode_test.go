package channels

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreDMChannelCreateDedupeAndPersist(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "channels.sqlite")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := st.CreateMemberProfile(MemberProfile{
		Name:      "Mac",
		AgentKind: "claude",
		WorkDir:   t.TempDir(),
		Role:      "开发主力",
	})
	if err != nil {
		t.Fatal(err)
	}
	dm1, err := st.FindOrCreateDMByProfile(prof)
	if err != nil {
		t.Fatal(err)
	}
	if !dm1.IsDM() || dm1.DMProfileID != prof.ID || dm1.Collaboration.Mode != "direct" {
		t.Fatalf("unexpected DM channel: kind=%q profile=%q mode=%q", dm1.Kind, dm1.DMProfileID, dm1.Collaboration.Mode)
	}
	if len(dm1.Members) != 1 || !dm1.Members[0].Enabled {
		t.Fatalf("expected 1 enabled member in DM, got %+v", dm1.Members)
	}
	if main, ok := dm1.MainTopic(); !ok || !main.IsMain {
		t.Fatalf("expected explicit main topic in DM, got %+v ok=%v", main, ok)
	}

	// Second lookup reuses the same DM channel.
	dm2, err := st.FindOrCreateDMByProfile(prof)
	if err != nil {
		t.Fatal(err)
	}
	if dm2.ID != dm1.ID {
		t.Fatalf("expected deduplicated DM %s, got %s", dm1.ID, dm2.ID)
	}
	_ = st.Close()

	// Reopen DB and confirm persistence.
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	got, err := st2.GetChannel(dm1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsDM() || got.DMProfileID != prof.ID {
		t.Fatalf("DM fields not persisted across reopen: %+v", got)
	}
	if err := st2.SetChannelPinned(dm1.ID, true); err != nil {
		t.Fatal(err)
	}
	pinned, err := st2.GetChannel(dm1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !pinned.Pinned {
		t.Fatalf("expected Pinned=true after SetChannelPinned")
	}
	if err := st2.SetChannelPinned(dm1.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := st2.SetChannelAvatar(dm1.ID, "group:3"); err != nil {
		t.Fatal(err)
	}
	withAvatar, err := st2.GetChannel(dm1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if withAvatar.Avatar != "group:3" {
		t.Fatalf("expected Avatar=group:3, got %q", withAvatar.Avatar)
	}
	chAv, err := st2.CreateChannel(Channel{ProjectKey: "demo", Name: "研发群", Avatar: "text:solid:0"})
	if err != nil {
		t.Fatal(err)
	}
	if chAv.Avatar != "text:solid:0" {
		t.Fatalf("expected created channel Avatar=text:solid:0, got %q", chAv.Avatar)
	}
}

func TestStoreMainTopicAndMessageThreadSummaries(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "channels.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ch, err := st.CreateChannel(Channel{
		ProjectKey: "keban",
		Name:       "客伴开发",
	})
	if err != nil {
		t.Fatal(err)
	}
	main, err := st.EnsureMainTopic(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !main.IsMain {
		t.Fatalf("expected main topic, got %+v", main)
	}

	parent, err := st.AppendMessage(Message{
		ChannelID:  ch.ID,
		TopicID:    main.ID,
		SenderType: SenderUser,
		SenderName: "你",
		Text:       "请排查线上标签导出超时的问题",
		Status:     MessageDone,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	th1, err := st.FindOrCreateMessageThread(ch.ID, parent)
	if err != nil {
		t.Fatal(err)
	}
	if th1.ParentMsgID != parent.ID {
		t.Fatalf("expected ParentMsgID=%d, got %d", parent.ID, th1.ParentMsgID)
	}
	th2, err := st.FindOrCreateMessageThread(ch.ID, parent)
	if err != nil {
		t.Fatal(err)
	}
	if th2.ID != th1.ID {
		t.Fatalf("expected reused thread %s, got %s", th1.ID, th2.ID)
	}

	// Add replies to the thread.
	for _, r := range []Message{
		{ChannelID: ch.ID, TopicID: th1.ID, SenderType: SenderUser, SenderName: "你", Text: "看下慢 SQL", Status: MessageDone, CreatedAt: time.Now()},
		{ChannelID: ch.ID, TopicID: th1.ID, SenderType: SenderMember, SenderName: "Mac", Text: "已定位索引缺失", Status: MessageDone, CreatedAt: time.Now()},
		{ChannelID: ch.ID, TopicID: th1.ID, SenderType: SenderSystem, SenderName: "System", Text: "system note ignored", Status: MessageDone, CreatedAt: time.Now()},
	} {
		if _, err := st.AppendMessage(r); err != nil {
			t.Fatal(err)
		}
	}

	sums, err := st.ListThreadSummaries(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	sum, ok := sums[parent.ID]
	if !ok {
		t.Fatalf("missing thread summary for parent %d: %+v", parent.ID, sums)
	}
	if sum.ReplyCount != 2 {
		t.Fatalf("expected 2 non-system replies, got %d", sum.ReplyCount)
	}
	if len(sum.Participants) != 2 || sum.Participants[0] != "你" || sum.Participants[1] != "Mac" {
		t.Fatalf("unexpected participants: %+v", sum.Participants)
	}

	previews, err := st.ListChannelPreviews()
	if err != nil {
		t.Fatal(err)
	}
	if pv, ok := previews[ch.ID]; !ok || pv.Text != "请排查线上标签导出超时的问题" {
		t.Fatalf("unexpected channel preview: ok=%v pv=%+v", ok, pv)
	}
}

func TestHubDMAutoRouteWithoutMentionAndThreadParentPrompt(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "channels.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)

	waitReq := func() TurnRequest {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if req, ok := drv.pop(); ok {
				return req
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for TurnRequest")
		return TurnRequest{}
	}

	// 1. DM auto-routes without @mention and does not relay.
	prof, err := st.CreateMemberProfile(MemberProfile{
		Name:      "MacBot",
		AgentKind: "claude",
		WorkDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	dm, err := st.FindOrCreateDMByProfile(prof)
	if err != nil {
		t.Fatal(err)
	}
	main, _ := dm.MainTopic()
	if _, err := hub.SendUserMessage(context.Background(), dm.ID, main.ID, "直接帮我看看日志"); err != nil {
		t.Fatal(err)
	}
	dmReq := waitReq()
	if dmReq.Member.ID != dm.Members[0].ID {
		t.Fatalf("expected DM routed to %s, got %s", dm.Members[0].ID, dmReq.Member.ID)
	}
	if !strings.Contains(dmReq.Prompt, "1v1 direct message") {
		t.Fatalf("expected DM header in prompt, got:\n%s", dmReq.Prompt)
	}

	// 2. Thread branched from a group message injects [Topic source] on first turn.
	group, err := st.CreateChannel(Channel{
		ProjectKey: "keban",
		Name:       "客伴群",
	})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := st.AddMember(Member{
		ChannelID: group.ID,
		Handle:    "dev",
		AgentKind: "claude",
		WorkDir:   t.TempDir(),
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	groupMain, _ := group.MainTopic()
	srcMsg, err := st.AppendMessage(Message{
		ChannelID:  group.ID,
		TopicID:    groupMain.ID,
		SenderType: SenderUser,
		SenderName: "你",
		Text:       "keban-pro 导入超时 504",
		Status:     MessageDone,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := st.FindOrCreateMessageThread(group.ID, srcMsg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessageWithMentions(context.Background(), group.ID, thread.ID, "继续查这个问题", []string{dev.ID}, nil); err != nil {
		t.Fatal(err)
	}
	threadReq := waitReq()
	if !strings.Contains(threadReq.Prompt, "[Topic source]") || !strings.Contains(threadReq.Prompt, "keban-pro 导入超时 504") {
		t.Fatalf("expected source message reference in thread prompt, got:\n%s", threadReq.Prompt)
	}
}
