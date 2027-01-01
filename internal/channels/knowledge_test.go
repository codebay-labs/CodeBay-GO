package channels

import (
	"context"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
)

func TestChannelKnowledgeCRUDCrossTopicSearchAndBudget(t *testing.T) {
	h, d, ch, top1, a, _ := team(t)
	ctx := context.Background()
	top2, err := h.store.CreateTopic(Topic{ChannelID: ch.ID, Title: "后续话题", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}

	// Save an ordinary message and preserve its source.
	msg, err := h.store.AppendMessage(Message{ChannelID: ch.ID, TopicID: top1.ID, Text: "鉴权统一走 JWT RS256", SenderType: SenderUser, Status: MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SaveMessageToKnowledge(ch.ID, top2.ID, msg.ID); err == nil {
		t.Fatal("accepted unrelated message")
	}
	kn, err := h.store.SaveMessageToKnowledge(ch.ID, top1.ID, msg.ID)
	if err != nil || kn.SourceMsgID != msg.ID || kn.Kind != KnowledgeFact {
		t.Fatalf("promote failed: %+v %v", kn, err)
	}
	kn.Pinned = true
	if _, err := h.store.UpdateKnowledge(kn); err != nil {
		t.Fatal(err)
	}

	again, err := h.store.SaveMessageToKnowledge(ch.ID, top1.ID, msg.ID)
	if err != nil || again.ID != kn.ID || !again.Pinned {
		t.Fatalf("repeat promotion: %+v %v", again, err)
	}

	// Add enough extra entries to exceed the 8-item / 1200-rune prompt budget.
	for i := 0; i < 10; i++ {
		if _, err := h.store.AddKnowledge(KnowledgeItem{
			ChannelID: ch.ID,
			Kind:      KnowledgeConvention,
			Title:     "规范",
			Content:   strings.Repeat("约束条款", 60),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// First turn in top2 injects [Channel Knowledge] capped at <=8 items and <=1200 runes.
	h.SendUserMessageWithMentions(ctx, ch.ID, top2.ID, "继续设计", []string{a.ID}, nil)
	first, ok := d.pop()
	if !ok || !strings.Contains(first.Prompt, "[Channel Knowledge") || !strings.Contains(first.Prompt, "JWT RS256") {
		t.Fatalf("expected pinned knowledge on first turn, got ok=%v prompt=%s", ok, first.Prompt)
	}
	items, _ := h.store.ListChannelKnowledge(ch.ID, true)
	formatted := FormatKnowledgePrompt(items, 8, 1200)
	lines := strings.Split(strings.TrimSpace(formatted), "\n")
	if len(lines)-1 > 8 {
		t.Fatalf("expected <=8 items, got %d", len(lines)-1)
	}
	if len([]rune(formatted)) > 1300 {
		t.Fatalf("formatted knowledge exceeded budget: %d runes", len([]rune(formatted)))
	}

	// channel_search(scope="channel") retrieves only explicitly saved channel knowledge.
	ticket := channelmcp.Ticket{ID: SessionKey(ch.ID, top2.ID, a.ID), Turn: h.MemberStatus(ch.ID, top2.ID, a.ID).ActiveMsgID}
	res := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_search", Args: channelmcp.Args{Text: "RS256", Scope: "channel"}})
	if res.Error != "" || !strings.Contains(res.Text, "JWT RS256") {
		t.Fatalf("channel_search(scope=channel) missed knowledge: %+v", res)
	}

	// Warm turn in top2 omits knowledge block (includeRoster == false).
	h.OnTurnDone(ctx, ch.ID, top2.ID, a.ID, "收到")
	h.SendUserMessageWithMentions(ctx, ch.ID, top2.ID, "补充一句", []string{a.ID}, nil)
	second, ok := d.pop()
	if !ok || strings.Contains(second.Prompt, "[Channel Knowledge") {
		t.Fatalf("warm turn should not re-inject knowledge block: %s", second.Prompt)
	}

	// Superseded entries are excluded from active lists.
	kn.Status = KnowledgeSuperseded
	if _, err := h.store.UpdateKnowledge(kn); err != nil {
		t.Fatal(err)
	}
	active, _ := h.store.ListChannelKnowledge(ch.ID, true)
	for _, it := range active {
		if it.ID == kn.ID {
			t.Fatal("superseded item appeared in active list")
		}
	}
	if err := h.store.DeleteKnowledge(kn.ID); err != nil {
		t.Fatal(err)
	}
}
