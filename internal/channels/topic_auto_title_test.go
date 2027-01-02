package channels

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestTopicAutoTitlePathFallback(t *testing.T) {
	cases := []struct{ input, want string }{
		{"@Dev sample-admin/-/tree/master/connector/workbench 你看看适配Workbench连接器的内容，我们现在需要\n新增一个接口", "适配Workbench连接器"},
		{"https://git.example.test/team/app/-/tree/main/api\n请帮我新增订单搜索接口", "新增订单搜索接口"},
		{"src/search.ts 请排查搜索超时", "排查搜索超时"},
		{"https://jira.example.test/browse/BUG-12345\n排查这个工单", "BUG-12345"},
		{"https://git.example.test/team/app/-/tree/main/api", "app"},
		{"A/B 方案对比", "A/B 方案对比"},
	}
	for _, tc := range cases {
		got, _ := InferTopicMeta(tc.input, []Member{{Handle: "dev", DisplayName: "Dev"}})
		if !strings.Contains(got, tc.want) || titlePathOnly(got) {
			t.Errorf("%q -> %q, want %q", tc.input, got, tc.want)
		}
	}
	for _, bad := range []string{"[[topic:general|app/-/tree/main/src]]\n正文", "[[topic:feature|https://example.test/team/repo 很长的描述]]\n正文", "[[topic:general|新话题]]\n正文"} {
		_, _, _, ok := ExtractTopicMetaTag(bad)
		if ok {
			t.Fatalf("invalid meta accepted: %s", bad)
		}
	}
	clean, title, _, ok := ExtractTopicMetaTag("先说明情况。\n" + strings.Repeat("上下文", 30) + "\n[[topic:feature|连接器接口开发]]\n正文")
	if !ok || title != "连接器接口开发" || strings.Contains(clean, "[[topic:") {
		t.Fatal("bounded late header not extracted")
	}
}

func TestTopicAutoTitleDurableRetryAndManualName(t *testing.T) {
	db := filepath.Join(t.TempDir(), "topics.sqlite")
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := st.CreateChannel(Channel{Name: "示例群", ProjectKey: "my-app"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "搜索接口", Kind: TopicGeneral}, true)
	if err != nil {
		t.Fatal(err)
	}
	one := st.claimTopicAutoTitle(top.ID)
	if one == "" {
		t.Fatal("first claim missing")
	}
	// Agent omitted the metadata. Restart the daemon before the next turn.
	st.Close()
	st, err = Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	two := st.claimTopicAutoTitle(top.ID)
	if two != one {
		t.Fatalf("pending auto title lost after restart: %q %q", one, two)
	}
	if changed, err := st.adoptTopicAutoTitle(top.ID, two, "新增搜索接口", TopicFeature); err != nil || !changed {
		t.Fatal(changed, err)
	}
	got, _ := st.GetTopic(top.ID)
	if got.Title != "新增搜索接口" || got.Kind != TopicFeature || st.claimTopicAutoTitle(top.ID) != "" {
		t.Fatal(got)
	}
	// User re-arms, then manually edits the title to the identical string
	// with another kind; the late old generation must not undo the edit.
	got.Title = "重新排查接口"
	got, err = st.UpdateTopic(got, true)
	if err != nil {
		t.Fatal(err)
	}
	gen := st.claimTopicAutoTitle(got.ID)
	if gen == "" || gen == one {
		t.Fatal("fresh generation absent")
	}
	got.Kind = TopicInvestigate
	got, err = st.UpdateTopic(got, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := st.adoptTopicAutoTitle(got.ID, gen, "错误旧标题", TopicGeneral); err != nil || changed {
		t.Fatal(changed, err)
	}
	got, _ = st.GetTopic(got.ID)
	if got.Title != "重新排查接口" || got.Kind != TopicInvestigate {
		t.Fatal(got)
	}
	// Budget exhaustion never starts a model call or asks indefinitely.
	if _, err = st.UpdateTopic(got, true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < topicAutoTitleAttempts; i++ {
		if st.claimTopicAutoTitle(got.ID) == "" {
			t.Fatalf("claim %d missing", i)
		}
	}
	if st.claimTopicAutoTitle(got.ID) != "" {
		t.Fatal("retry budget unbounded")
	}
}

func TestTopicAutoTitleLegacyRepairOnlyExactPathFallback(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{Name: "示例群", ProjectKey: "my-app"})
	if err != nil {
		t.Fatal(err)
	}
	first := "sample-admin/-/tree/master/connector/workbench 你看看适配Workbench连接器的内容，我们现在需要\n新增接口"
	legacy := legacyDeriveTopicTitle(first)
	if !titlePathOnly(legacy) {
		t.Fatal(legacy)
	}
	for _, title := range []string{legacy, "人工命名", "sample-admin/-/tree/custom…"} {
		top, e := st.CreateTopic(Topic{ChannelID: ch.ID, Title: title, Kind: TopicInvestigate})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = st.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: first, Status: MessageDone}); e != nil {
			t.Fatal(e)
		}
	}
	n, err := st.RepairLegacyPathTopicTitles()
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	topics, err := st.ListTopics(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, top := range topics {
		found[top.Title] = true
		if top.Title == "适配Workbench连接器" && top.Kind != TopicInvestigate {
			t.Fatal("repair changed kind")
		}
	}
	for _, title := range []string{"适配Workbench连接器", "人工命名", "sample-admin/-/tree/custom…"} {
		if !found[title] {
			t.Fatal("missing title", title, topics)
		}
	}
	n, err = st.RepairLegacyPathTopicTitles()
	if n != 0 || err != nil {
		t.Fatal("not idempotent", n, err)
	}
}

func TestTopicAutoTitleMeshRepairOnlyExecutionOwner(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	b, bb := openMeshTest(t, ":memory:", 2)
	ch, err := a.CreateChannel(Channel{Name: "team", ProjectKey: "my-app"})
	if err != nil {
		t.Fatal(err)
	}
	text := "sample-admin/-/tree/master/connector/workbench 你看看连接器适配的内容，新增接口"
	legacy := legacyDeriveTopicTitle(text)
	top, err := a.CreateTopic(Topic{ChannelID: ch.ID, Title: legacy})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: text, Status: MessageDone}); err != nil {
		t.Fatal(err)
	}
	meshSync(t, aa, bb)
	if n, err := b.RepairLegacyPathTopicTitles(); err != nil || n != 0 {
		t.Fatal("follower repaired", n, err)
	}
	if n, err := a.RepairLegacyPathTopicTitles(); err != nil || n != 1 {
		t.Fatal("owner failed repair", n, err)
	}
	meshSync(t, aa, bb)
	got, err := b.GetTopic(top.ID)
	if err != nil || got.Title == legacy {
		t.Fatal("title did not replicate", got, err)
	}
	// Explicit manual naming to the old string must not be corrected again.
	got, err = a.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	got.Title = legacy
	if _, err = a.UpdateTopic(got, false); err != nil {
		t.Fatal(err)
	}
	if n, err := a.RepairLegacyPathTopicTitles(); err != nil || n != 0 {
		t.Fatal("manual title was overwritten", n, err)
	}
}

func TestTopicAutoTitleUnicodeTagOffsets(t *testing.T) {
	clean, title, kind, ok := ExtractTopicMetaTag("İstanbul\n[[TOPIC:feature|İstanbul 搜索接口]]\n正文")
	if !ok || title != "İstanbul 搜索接口" || kind != TopicFeature || clean != "İstanbul\n正文" {
		t.Fatalf("unicode title marker corrupted: %q %q %q %v", clean, title, kind, ok)
	}
}
