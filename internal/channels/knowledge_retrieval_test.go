package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
)

func seedKnowledgeCorpus(tb testing.TB, s *Store, channel, topic string, n int) {
	tb.Helper()
	tx, err := s.db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO channel_knowledge(id,channel_id,topic_id,source_msg_id,kind,title,content,status,pinned,created_by,superseded_by,created_at,updated_at) VALUES(?,?,?,0,'fact',?,?,'active',0,'auto:stage','',?,?)`)
	if err != nil {
		tb.Fatal(err)
	}
	defer stmt.Close()
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("kn-auto-stage-irrelevant-%05d", i)
		if _, err := stmt.Exec(id, channel, topic, fmt.Sprintf("历史记录 %d", i), strings.Repeat("普通历史内容", 100), i+1, i+1); err != nil {
			tb.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("kn-auto-stage-demo-%d", i)
		content := "已完成阶段。\n结果：已实现订单看板并完成交互演示。\n已观察到的变更文件：" + strings.Repeat("frontend/fixture/file.go,", 100)
		if _, err := stmt.Exec(id, channel, topic, fmt.Sprintf("订单看板 Sprint Demo %d", i), content, n+i+1, n+i+1); err != nil {
			tb.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
}

func TestKnowledgePromptRelevanceAndHardByteBudget(t *testing.T) {
	h, d, ch, top1, a, _ := team(t)
	ctx := context.Background()
	top2, err := h.store.CreateTopic(Topic{ChannelID: ch.ID, Title: "新话题", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	seedKnowledgeCorpus(t, h.store, ch.ID, top1.ID, 5000)
	query := "请参考之前的订单看板 Sprint Demo"
	block := h.store.turnKnowledgePrompt(ch.ID, top2.ID, query, true, true)
	if block == "" || len(block) > knowledgePromptBytes || strings.Count(block, "knowledge_id=") > knowledgePromptItems || !strings.Contains(block, "订单看板") || strings.Contains(block, "frontend/fixture") || strings.Contains(block, "irrelevant") {
		t.Fatalf("invalid knowledge prompt: %d bytes", len(block))
	}
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top2.ID, query, []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok || !strings.Contains(req.Prompt, strings.TrimSpace(block)) {
		t.Fatal("production prompt did not include bounded relevant hint")
	}
	t.Logf("actual production prompt injection=%d UTF-8 bytes, estimated_tokens=%d, candidates=%d, corpus=5005", len(block), contextengine.EstimateTokens(block), strings.Count(block, "knowledge_id="))
	for _, q := range []string{"你好", "谢谢", "继续", "完全不存在的稀有天文代号 QXZNONE"} {
		if got := h.store.turnKnowledgePrompt(ch.ID, top2.ID, q, false, true); got != "" {
			t.Fatalf("unrelated/greeting query injected context: %q", q)
		}
	}
	if got := h.store.turnKnowledgePrompt(ch.ID, top1.ID, query, false, true); got != "" {
		t.Fatal("duplicated same-topic automatic history")
	}
	// Warm ordinary chatter does not repeat the knowledge block.
	h.OnTurnDone(ctx, ch.ID, top2.ID, a.ID, "收到")
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top2.ID, "你好", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	warm, ok := d.pop()
	if !ok || strings.Contains(warm.Prompt, "[Channel Knowledge]") {
		t.Fatal("ordinary warm turn repeated knowledge context")
	}
}

func TestKnowledgeSearchReadExactVersionAndSourceOnly(t *testing.T) {
	h, d, ch, top1, a, _ := team(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	old, newData := []byte("immutable original demo"), []byte("new demo version")
	for _, data := range [][]byte{old, newData} {
		f, err := artifactFor(a, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Name: "Sprint Demo", Path: "demo.txt"}, Data: data})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.postShared(top1.ID, a, WorkTurn{Action: "artifact_publish"}, "", &f, data); err != nil {
			t.Fatal(err)
		}
	}
	items, err := h.store.SearchChannelKnowledgeWithHistory(ch.ID, "Sprint Demo", 10, true)
	if err != nil {
		t.Fatal(err)
	}
	var oldID, newID string
	for _, it := range items {
		if it.Artifact == nil {
			continue
		}
		if it.Artifact.Version == 1 {
			oldID = it.ID
			if it.Status != KnowledgeSuperseded {
				t.Fatal("older version not superseded")
			}
		} else if it.Artifact.Version == 2 {
			newID = it.ID
		}
	}
	if oldID == "" || newID == "" || oldID == newID {
		t.Fatal("historical version identity missing")
	}
	active, err := h.store.SearchChannelKnowledgeWithHistory(ch.ID, "Sprint Demo", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range active {
		if it.ID == oldID {
			t.Fatal("historical artifact exposed by default")
		}
	}
	f, data, err := h.store.readKnowledgeArtifact(ch.ID, oldID)
	if err != nil || string(data) != string(old) || f.Version != 1 || f.Digest != channelmcp.Hash(old) {
		t.Fatal("exact old artifact not read")
	}
	other, err := h.store.CreateChannel(Channel{Name: "Other group", ProjectKey: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.store.readKnowledgeArtifact(other.ID, oldID); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-channel knowledge ID disclosed")
	}
	top2, err := h.store.CreateTopic(Topic{ChannelID: ch.ID, Title: "next", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.SendUserMessageWithMentions(ctx, ch.ID, top2.ID, "reuse Sprint Demo", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok {
		t.Fatal("no active turn")
	}
	ticket := channelmcp.Ticket{ID: req.SessionKey, Attempt: req.Attempt, Turn: req.MessageID}
	search := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_search", Args: channelmcp.Args{Scope: "channel", Text: "Sprint Demo", IncludeHistory: true, Limit: 1}})
	var page knowledgeSearchResult
	if search.Error != "" || json.Unmarshal([]byte(search.Text), &page) != nil || len(page.Items) != 1 || page.NextOffset != 1 {
		t.Fatalf("invalid pagination: %s", search.Error)
	}
	next := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_search", Args: channelmcp.Args{Scope: "channel", Text: "Sprint Demo", IncludeHistory: true, Limit: 1, Offset: 1}})
	var second knowledgeSearchResult
	if next.Error != "" || json.Unmarshal([]byte(next.Text), &second) != nil || len(second.Items) != 1 || second.Items[0].KnowledgeID == page.Items[0].KnowledgeID {
		t.Fatal("pagination repeated or lost knowledge")
	}
	result := h.ChannelTool("", ticket, channelmcp.Call{Name: "artifact_read", Args: channelmcp.Args{Action: "download", KnowledgeID: oldID, Path: "old-demo.txt"}})
	if result.Error != "" || string(result.Data) != string(old) || result.Digest != channelmcp.Hash(old) {
		t.Fatalf("knowledge MCP exact artifact failed: %s", result.Error)
	}
	stale := ticket
	stale.Attempt = "stale-attempt"
	if h.ChannelTool("", stale, channelmcp.Call{Name: "artifact_read", Args: channelmcp.Args{Action: "download", KnowledgeID: oldID, Path: "old-demo.txt"}}).Error == "" {
		t.Fatal("stale attempt read knowledge artifact")
	}
	// Test the replica's source-only branch without a network/source fetch.
	if _, err := h.store.db.Exec("UPDATE channel_artifacts SET source_only=1,source_node=2,body_size=?,body=X'' WHERE message=?", len(old), f.Message); err != nil {
		t.Fatal(err)
	}
	_, _, err = h.store.readKnowledgeArtifact(ch.ID, oldID)
	if err == nil || !strings.Contains(err.Error(), "source node 2") {
		t.Fatal("source-only artifact did not report explicit source availability")
	}
	ch.Collaboration.DisableSharedFiles = true
	if _, err = h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	blocked := h.ChannelTool("", ticket, channelmcp.Call{Name: "channel_search", Args: channelmcp.Args{Scope: "channel", Text: "Sprint Demo"}})
	var noFiles knowledgeSearchResult
	if blocked.Error != "" || json.Unmarshal([]byte(blocked.Text), &noFiles) != nil || len(noFiles.Items) != 0 {
		t.Fatal("artifact metadata exposed while shared files disabled")
	}
}

func BenchmarkKnowledgePrompt5000(b *testing.B) {
	s, err := Open(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	ch, err := s.CreateChannel(Channel{Name: "fixture group", ProjectKey: "fixture"})
	if err != nil {
		b.Fatal(err)
	}
	old, err := s.CreateTopic(Topic{ChannelID: ch.ID, Title: "previous stage"})
	if err != nil {
		b.Fatal(err)
	}
	current, err := s.CreateTopic(Topic{ChannelID: ch.ID, Title: "new stage"})
	if err != nil {
		b.Fatal(err)
	}
	seedKnowledgeCorpus(b, s, ch.ID, old.ID, 5000)
	for _, tc := range []struct{ name, q string }{{"related", "请参考订单看板 Sprint Demo"}, {"zero_match", "完全不存在的天文代号 QXZNONE"}, {"greeting", "你好"}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				out := s.turnKnowledgePrompt(ch.ID, current.ID, tc.q, false, true)
				if tc.name == "related" && out == "" || tc.name != "related" && out != "" {
					b.Fatal("unexpected retrieval")
				}
			}
		})
	}
}
