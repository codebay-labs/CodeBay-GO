package channels

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "channels.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestStoreChannelTopicsAndMemberCRUD(t *testing.T) {
	st := openTestStore(t)

	ch, err := st.CreateChannel(Channel{
		ProjectKey:  "CodeBay-GO",
		Name:        "主开发群",
		Description: "远端写代码 + 本地编译验证",
		MaxAutoHops: 4,
	})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	if ch.ID == "" || ch.MaxAutoHops != 4 || len(ch.Topics) != 1 {
		t.Fatalf("unexpected channel: %+v", ch)
	}
	defaultTopic := ch.Topics[0]

	remoteM, err := st.AddMember(Member{
		ChannelID:   ch.ID,
		Handle:      "@远端Claude",
		DisplayName: "Dev",
		AgentKind:   "claudeCode",
		Remote:      "vm121",
		WorkDir:     "/home/wu/CodeBay-GO",
		Role:        "编写代码",
		Persona:     "写完后 @本机验证",
		Skills:      []string{"Go", "ACP", "go"},
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("AddMember remote: %v", err)
	}
	if remoteM.Handle != "远端Claude" || remoteM.Label() != "Dev" {
		t.Fatalf("Handle/Label = %q/%q, want 远端Claude/Dev", remoteM.Handle, remoteM.Label())
	}
	if len(remoteM.Skills) != 2 {
		t.Fatalf("Skills dedup failed: %v", remoteM.Skills)
	}

	// Duplicate handle (case-insensitive) must be rejected.
	if _, err := st.AddMember(Member{
		ChannelID: ch.ID,
		Handle:    "远端claude",
		AgentKind: "antigravity",
		WorkDir:   "/tmp",
		Enabled:   true,
	}); err == nil {
		t.Fatal("expected duplicate handle error")
	}

	// Persist per-topic session ID, then edit persona only: session ID stays, config version bumps.
	if err := st.UpdateTopicMemberSession(defaultTopic.ID, remoteM.ID, "sess-123"); err != nil {
		t.Fatalf("UpdateTopicMemberSession: %v", err)
	}
	remoteM.Persona = "更新后的人设"
	updated, epChanged, err := st.UpdateMember(remoteM)
	if err != nil {
		t.Fatalf("UpdateMember persona: %v", err)
	}
	if epChanged {
		t.Fatal("persona edit should not mark endpointChanged")
	}
	sid, _, err := st.GetTopicMemberState(defaultTopic.ID, remoteM.ID)
	if err != nil || sid != "sess-123" || updated.ConfigVersion != 2 {
		t.Fatalf("unexpected state after persona edit: sid=%q ver=%d err=%v", sid, updated.ConfigVersion, err)
	}

	// Edit WorkDir: endpointChanged is true and per-topic session ID is cleared.
	updated.WorkDir = "/home/wu/CodeBay-GO-v2"
	_, epChanged, err = st.UpdateMember(updated)
	if err != nil {
		t.Fatalf("UpdateMember workdir: %v", err)
	}
	sid2, _, _ := st.GetTopicMemberState(defaultTopic.ID, remoteM.ID)
	if !epChanged || sid2 != "" {
		t.Fatalf("expected endpointChanged=true and cleared topic session_id, got %v %q", epChanged, sid2)
	}

	// Create a Bug topic and mark it resolved.
	bugTopic, err := st.CreateTopic(Topic{
		ChannelID:   ch.ID,
		Title:       "登录超时修复",
		Kind:        TopicBug,
		Description: "排查并修复登录接口超时",
	})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	bugTopic.Status = TopicResolved
	if _, err := st.UpdateTopic(bugTopic); err != nil {
		t.Fatalf("UpdateTopic: %v", err)
	}

	// Reserved external binding round-trip.
	if _, err := st.UpsertExternalBinding(ExternalBinding{
		ChannelID:  ch.ID,
		Provider:   "feishu",
		ExternalID: "oc_12345",
		Name:       "研发联调群",
		Enabled:    false,
	}); err != nil {
		t.Fatalf("UpsertExternalBinding: %v", err)
	}

	loaded, err := st.GetChannel(ch.ID)
	if err != nil {
		t.Fatalf("GetChannel: %v", err)
	}
	if len(loaded.Members) != 1 || len(loaded.Topics) != 2 || len(loaded.ExternalBindings) != 1 {
		t.Fatalf("unexpected loaded channel: members=%d topics=%d bindings=%d",
			len(loaded.Members), len(loaded.Topics), len(loaded.ExternalBindings))
	}
	// Open topics sort ahead of resolved topics.
	if loaded.Topics[0].Status != TopicOpen || loaded.Topics[1].Status != TopicResolved {
		t.Fatalf("unexpected topic order: %+v", loaded.Topics)
	}
}

func TestLegacyDBMigrationToTopics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	rawDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Seed a pre-topic schema (no channel_topics table, no topic_id column on channel_messages).
	legacySQL := []string{
		`CREATE TABLE channels (
			id TEXT PRIMARY KEY, project_key TEXT NOT NULL, name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '', lead_member_id TEXT NOT NULL DEFAULT '',
			max_auto_hops INTEGER NOT NULL DEFAULT 6, roster_version INTEGER NOT NULL DEFAULT 1,
			created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE channel_members (
			id TEXT PRIMARY KEY, channel_id TEXT NOT NULL, handle TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '', agent_kind TEXT NOT NULL,
			remote TEXT NOT NULL DEFAULT '', work_dir TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT '', persona TEXT NOT NULL DEFAULT '',
			skills_json TEXT NOT NULL DEFAULT '[]', auto_approve INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 1, session_id TEXT NOT NULL DEFAULT '',
			config_version INTEGER NOT NULL DEFAULT 1, last_seen_msg_id INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE channel_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT, channel_id TEXT NOT NULL,
			sender_type TEXT NOT NULL, sender_id TEXT NOT NULL DEFAULT '',
			sender_name TEXT NOT NULL DEFAULT '', sender_handle TEXT NOT NULL DEFAULT '',
			sender_kind TEXT NOT NULL DEFAULT '', sender_remote TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'codebay_ui', text TEXT NOT NULL DEFAULT '',
			mentions_json TEXT NOT NULL DEFAULT '[]', tools_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'done', error TEXT NOT NULL DEFAULT '',
			hop INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
		);`,
		`INSERT INTO channels VALUES('ch-1','客伴','客伴开发','','',6,1,1000,2000);`,
		`INSERT INTO channel_members VALUES('mem-1','ch-1','dev','Dev','claudeCode','vm121','/app','','','[]',0,1,'old-sess',1,1,1000,2000);`,
		`INSERT INTO channel_messages(channel_id,sender_type,sender_name,text,created_at) VALUES('ch-1','user','你','老消息',1500);`,
	}
	for _, s := range legacySQL {
		if _, err := rawDB.Exec(s); err != nil {
			t.Fatalf("seed legacy: %v", err)
		}
	}
	_ = rawDB.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open migrated db: %v", err)
	}
	defer st.Close()

	ch, err := st.GetChannel("ch-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Topics) != 1 {
		t.Fatalf("expected 1 migrated default topic, got %d", len(ch.Topics))
	}
	msgs, err := st.ListTopicMessages(ch.Topics[0].ID, 20)
	if err != nil || len(msgs) != 1 || msgs[0].Text != "老消息" {
		t.Fatalf("migrated messages = %+v (err=%v)", msgs, err)
	}
	sid, lastSeen, err := st.GetTopicMemberState(ch.Topics[0].ID, "mem-1")
	if err != nil || sid != "old-sess" || lastSeen != 1 {
		t.Fatalf("migrated member state = (%q, %d, %v), want (old-sess, 1, nil)", sid, lastSeen, err)
	}
}

func TestExtractMentions(t *testing.T) {
	members := []Member{
		{ID: "m1", Handle: "远端Claude", DisplayName: "Dev", Enabled: true},
		{ID: "m2", Handle: "远端", Enabled: true},
		{ID: "m3", Handle: "本机验证", DisplayName: "Mac机器", Enabled: true},
		{ID: "m4", Handle: "local-db", Enabled: true},
		{ID: "m5", Handle: "disabled", Enabled: false},
	}

	text := strings.Join([]string{
		"已经改完代码，请 @Mac机器 跑一下 make test，顺便联系 @local-db 查一下表。",
		"邮箱 test@local-db.com 不该匹配，行内 `@远端` 和代码块也不该匹配：",
		"```go",
		"// @远端 @disabled",
		"```",
		"再次提到 @本机验证 应该去重，且忽略自己 @远端Claude 和 @Dev。",
	}, "\n")

	got := ExtractMentions(text, members, "远端Claude")
	if len(got) != 2 {
		t.Fatalf("got %d mentions (%+v), want 2", len(got), got)
	}
	if got[0].ID != "m3" || got[1].ID != "m4" {
		t.Fatalf("got IDs [%s, %s], want [m3, m4]", got[0].ID, got[1].ID)
	}
}

// Chinese has no word spaces, so an @ glued to 汉字 must still wake the member;
// ASCII adjacency stays an email or a longer handle, not a mention.
func TestExtractMentionsChineseAdjacency(t *testing.T) {
	members := []Member{
		{ID: "m1", Handle: "local-01", DisplayName: "Mac", Enabled: true},
		{ID: "m2", Handle: "cc-01", DisplayName: "开发主力", Enabled: true},
	}
	cases := []struct {
		text string
		want string
	}{
		{"可以@Mac机器，让他拉取代码", "m1"},
		{"改完代码交给@Mac进行编译或单测", "m1"},
		{"验证完成后@开发主力，将结果告诉他", "m2"},
		{"请@Mac编译", "m1"},
		{"请 @Mac 编译", "m1"},
		{"邮箱 foo@Mac.com 不该匹配", ""},
		{"@Macbook 不是 Mac", ""},
	}
	for _, tc := range cases {
		var ids []string
		for _, m := range ExtractMentions(tc.text, members, "") {
			ids = append(ids, m.ID)
		}
		if got := strings.Join(ids, ","); got != tc.want {
			t.Errorf("%q -> %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestExtractMentionsDisplayNameWithSpaces(t *testing.T) {
	members := []Member{
		{ID: "m1", Handle: "cc", DisplayName: "Claude Code", Enabled: true},
		{ID: "m2", Handle: "local-02", DisplayName: "DeepSeek", Enabled: true},
		{ID: "m3", Handle: "claude", DisplayName: "Claude", Enabled: true},
	}
	cases := []struct {
		text string
		want string
	}{
		{"请 @Claude Code 检查一下", "m1"},
		{"请@Claude Code，检查一下", "m1"},
		{"请 @claude code 检查一下", "m1"},
		{"请 @Claude 检查一下", "m3"},
		{"@ClaudeCode 不应匹配", ""},
		{"@DeepSeek 和 @local-02", "m2"},
	}
	for _, tc := range cases {
		var ids []string
		for _, m := range ExtractMentions(tc.text, members, "") {
			ids = append(ids, m.ID)
		}
		if got := strings.Join(ids, ","); got != tc.want {
			t.Errorf("%q -> %q, want %q", tc.text, got, tc.want)
		}
	}
}

// Private instructions are for the member alone. The roster shares availability.
func TestRosterCarriesStateAndPersona(t *testing.T) {
	ch := Channel{Members: []Member{
		{ID: "lead", Handle: "mac", DisplayName: "Mac", Enabled: true},
		{ID: "dev", Handle: "cc-01", DisplayName: "开发主力", Enabled: true,
			Persona: "改完代码必须 @Mac ，让他编译。写 @ 时前后都要留空格。"},
		{ID: "ops", Handle: "orb", DisplayName: "BUG排查", Enabled: true},
	}}
	states := map[string]MemberState{"dev": MemberRunning}
	out := BuildPrompt(ch, Topic{}, ch.Members[0], nil, states, true, false)
	if strings.Contains(out, "改完代码必须") {
		t.Fatal("private instructions leaked to the lead")
	}
	own := BuildPrompt(ch, Topic{}, ch.Members[1], nil, states, true, false)
	if !strings.Contains(own, ch.Members[1].Persona) {
		t.Fatal("lost the member's own instructions")
	}
	for _, want := range []string{
		"Status: running", "Status: idle",
		"Channel Rules",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("roster missing %q:\n%s", want, out)
		}
	}
}

// A warm session skips the roster, so the lead's dispatch duty needs repeating
// or it fades over a long topic and the lead starts doing the work itself.
func TestLeadWarmSessionKeepsDispatchDuty(t *testing.T) {
	ch := Channel{LeadMemberID: "lead", Members: []Member{
		{ID: "lead", Handle: "mac", Enabled: true},
		{ID: "dev", Handle: "cc-01", Enabled: true},
	}}
	lead, dev := ch.Members[0], ch.Members[1]
	if out := BuildPrompt(ch, Topic{}, lead, nil, nil, false, false); !strings.Contains(out, promptLeadWarmHint) {
		t.Fatalf("warm lead prompt lost the dispatch duty:\n%s", out)
	}
	if out := BuildPrompt(ch, Topic{}, dev, nil, nil, false, false); strings.Contains(out, promptLeadWarmHint) {
		t.Fatalf("non-lead got the lead hint:\n%s", out)
	}
	out := BuildPrompt(ch, Topic{}, lead, nil, nil, false, true)
	if !strings.Contains(out, promptLeadWarmHint) || !strings.Contains(out, promptTopicMetaHintPrefix) {
		t.Fatalf("warm lead and topic-meta hints must coexist:\n%s", out)
	}
}

func TestInferAndParseTopicMeta(t *testing.T) {
	members := []Member{
		{ID: "m1", Handle: "远端-keban", DisplayName: "Dev", Enabled: true},
		{ID: "m2", Handle: "本机-keban", DisplayName: "Mac", Enabled: true},
	}

	cases := []struct {
		text     string
		wantKind TopicKind
		wantSub  string
	}{
		{"@Dev 请帮我新增订单导出 CSV 功能，完成后让 Mac 编译", TopicFeature, "新增订单导出"},
		{"@Dev 登录接口报 504 超时 bug，修复一下", TopicBug, "登录接口报 504"},
		{"@Mac 帮我排查一下测试库订单表里为什么缺数据", TopicInvestigate, "排查一下测试库"},
		{"@Mac https://jira.xiaoduoai.com/browse/BUGONLINE-13195 排查一下这个工单", TopicBug, "BUGONLINE-13195"},
		{"@Mac 你好，测试一下频道是否联通", TopicGeneral, "你好"},
	}
	for _, tc := range cases {
		title, kind := InferTopicMeta(tc.text, members)
		if kind != tc.wantKind {
			t.Errorf("InferTopicMeta(%q) kind = %q, want %q (title=%q)", tc.text, kind, tc.wantKind, title)
		}
		if !strings.Contains(title, tc.wantSub) {
			t.Errorf("InferTopicMeta(%q) title = %q, want substring %q", tc.text, title, tc.wantSub)
		}
	}

	// Metadata markup embedded in user text must not pollute inferred topics.
	title, kind := InferTopicMeta("@Dev 登录接口报 504 超时 bug，修复一下 [[topic:feature|错误标签]]", members)
	if kind != TopicBug || strings.Contains(title, "topic:") || strings.Contains(title, "错误标签") {
		t.Fatalf("InferTopicMeta kept metadata markup: title=%q kind=%q", title, kind)
	}

	cleaned, title, kind, ok := ExtractTopicMetaTag("[[topic:feature|订单导出接口开发]]\n好的，我来帮你实现订单导出功能。")
	if !ok || title != "订单导出接口开发" || kind != TopicFeature || cleaned != "好的，我来帮你实现订单导出功能。" {
		t.Fatalf("ExtractTopicMetaTag = (%q, %q, %q, %v)", cleaned, title, kind, ok)
	}
	// Partial streaming tag should be withheld until ']]' arrives.
	if c2, _, _, ok2 := ExtractTopicMetaTag("[[topic:bug|排查登录"); ok2 || c2 != "" {
		t.Fatalf("partial tag leaked during streaming: (%q, %v)", c2, ok2)
	}
	// Tag after a short preamble is still honored and removed from the reply.
	cleaned3, title3, kind3, ok3 := ExtractTopicMetaTag("好的，我先查一下日志。\n[[topic:bug|排查登录超时]]\n已定位到原因。")
	if !ok3 || title3 != "排查登录超时" || kind3 != TopicBug || cleaned3 != "好的，我先查一下日志。\n已定位到原因。" {
		t.Fatalf("ExtractTopicMetaTag with preamble = (%q, %q, %q, %v)", cleaned3, title3, kind3, ok3)
	}
}

type fakeDriver struct {
	mu       sync.Mutex
	requests []TurnRequest
	closed   []string
	canceled []string
}

func (f *fakeDriver) SendTurn(_ context.Context, req TurnRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	return nil
}

func (f *fakeDriver) CancelMember(chID, topicID, memID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = append(f.canceled, SessionKey(chID, topicID, memID))
}

func (f *fakeDriver) CloseMember(chID, topicID, memID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, SessionKey(chID, topicID, memID))
}

func (f *fakeDriver) pop() (TurnRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return TurnRequest{}, false
	}
	r := f.requests[0]
	f.requests = f.requests[1:]
	return r, true
}

type fakeAdapter struct {
	mu       sync.Mutex
	inbound  func(InboundMessage)
	outbound []OutboundEvent
}

func (a *fakeAdapter) Name() string { return "fake-im" }

func (a *fakeAdapter) Start(_ context.Context, onInbound func(InboundMessage)) error {
	a.mu.Lock()
	a.inbound = onInbound
	a.mu.Unlock()
	return nil
}

func (a *fakeAdapter) Push(_ context.Context, ev OutboundEvent) error {
	a.mu.Lock()
	a.outbound = append(a.outbound, ev)
	a.mu.Unlock()
	return nil
}

func TestHubRelayLeadHopCapAndTopicIsolation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)

	ch, err := st.CreateChannel(Channel{
		ProjectKey:  "CodeBay-GO",
		Name:        "联调频道",
		Description: "打通远端写代码和本机验证",
		MaxAutoHops: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	featTopic, err := st.CreateTopic(Topic{
		ChannelID: ch.ID,
		Title:     "新增导出报表",
		Kind:      TopicFeature,
	})
	if err != nil {
		t.Fatal(err)
	}
	bugTopic, err := st.CreateTopic(Topic{
		ChannelID: ch.ID,
		Title:     "修复登录超时",
		Kind:      TopicBug,
	})
	if err != nil {
		t.Fatal(err)
	}

	remoteM, err := st.AddMember(Member{
		ChannelID:   ch.ID,
		Handle:      "远端Claude",
		DisplayName: "Dev",
		AgentKind:   "claudeCode",
		Remote:      "vm121",
		WorkDir:     "/home/wu/codebay",
		Role:        "开发代码",
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	localM, err := st.AddMember(Member{
		ChannelID:   ch.ID,
		Handle:      "本机验证",
		DisplayName: "Mac",
		AgentKind:   "claudeCode",
		Remote:      "",
		WorkDir:     "/Users/wu/codebay",
		Role:        "本地编译与查数",
		Skills:      []string{"make test", "redash-dev"},
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = remoteM.ID
	ch.IsolationMode = IsolationShared
	ch.Collaboration.EnableLegacyMentionRelay = true
	if _, err := st.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}

	adapter := &fakeAdapter{}
	if err := hub.RegisterAdapter(ctx, adapter); err != nil {
		t.Fatal(err)
	}

	// 1. User sends a message in featTopic -> routed to lead (remoteM) with featTopic context.
	if _, err := hub.SendUserMessage(ctx, ch.ID, featTopic.ID, "实现导出报表并验证"); err != nil {
		t.Fatal(err)
	}
	req1, ok := drv.pop()
	if !ok || req1.Member.ID != remoteM.ID || req1.Topic.ID != featTopic.ID {
		t.Fatalf("expected lead turn on featTopic, got ok=%v req=%+v", ok, req1)
	}
	if !strings.Contains(req1.Prompt, "[feature] 新增导出报表") || !strings.Contains(req1.Prompt, "redash-dev") {
		t.Fatalf("first prompt missing topic/roster context: %s", req1.Prompt)
	}

	// 2. Simultaneously, user opens bugTopic -> SAME remoteM runs under a distinct SessionKey!
	if _, err := hub.SendUserMessage(ctx, ch.ID, bugTopic.ID, "排查登录超时"); err != nil {
		t.Fatal(err)
	}
	reqBug, ok := drv.pop()
	if !ok || reqBug.Topic.ID != bugTopic.ID {
		t.Fatalf("expected isolated bugTopic turn, got ok=%v req=%+v", ok, reqBug)
	}
	if reqBug.SessionKey == req1.SessionKey {
		t.Fatalf("topics must use isolated ACP SessionKeys, both got %q", reqBug.SessionKey)
	}
	if !strings.Contains(reqBug.Prompt, "[bug] 修复登录超时") || strings.Contains(reqBug.Prompt, "导出报表") {
		t.Fatalf("bugTopic prompt leaked featTopic content or missed bug title: %s", reqBug.Prompt)
	}

	// 3. Remote finishes featTopic and mentions @Mac -> hop 1 triggers localM in featTopic.
	hub.OnStreamText(ch.ID, featTopic.ID, remoteM.ID, "代码写好了，请 @Mac 跑 make test。", false)
	hub.OnTurnDone(ctx, ch.ID, featTopic.ID, remoteM.ID, "")

	req2, ok := drv.pop()
	if !ok || req2.Member.ID != localM.ID || req2.Topic.ID != featTopic.ID {
		t.Fatalf("expected hop 1 localM turn in featTopic, got ok=%v req=%+v", ok, req2)
	}
	if len(adapter.outbound) != 1 || adapter.outbound[0].TopicID != featTopic.ID {
		t.Fatalf("expected 1 outbound event for featTopic, got %+v", adapter.outbound)
	}

	// 4. Local finishes and mentions @Dev -> hop 2 triggers remoteM.
	hub.OnTurnDone(ctx, ch.ID, featTopic.ID, localM.ID, "测试报错：nil pointer，请 @Dev 修复。")
	req3, ok := drv.pop()
	if !ok || req3.Member.ID != remoteM.ID {
		t.Fatalf("expected hop 2 remoteM turn, got ok=%v req=%+v", ok, req3)
	}
	if strings.Contains(req3.Prompt, PromptContextHeader) {
		t.Fatalf("expected incremental prompt without roster header on unchanged config: %s", req3.Prompt)
	}

	// 5. Remote finishes at hop 2 (= MaxAutoHops) and mentions @Mac -> must halt with system notice.
	hub.OnTurnDone(ctx, ch.ID, featTopic.ID, remoteM.ID, "修完了，请 @Mac 再跑一次。")
	if req4, ok := drv.pop(); ok {
		t.Fatalf("expected hop cap to stop auto relay, but triggered %+v", req4.Member.Handle)
	}
	msgs, err := st.ListTopicMessages(featTopic.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	last := msgs[len(msgs)-1]
	if last.SenderType != SenderSystem || !strings.Contains(last.Text, "最大自动接力轮次") {
		t.Fatalf("expected hop-cap system notice, got %+v", last)
	}

	// 6. Updating shared member persona causes next turn in featTopic to re-inject updated persona.
	remoteM.Persona = "新的严格审查人设"
	if _, _, err := st.UpdateMember(remoteM); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessage(ctx, ch.ID, featTopic.ID, "@Dev 按新人设复查"); err != nil {
		t.Fatal(err)
	}
	req5, ok := drv.pop()
	if !ok || !strings.Contains(req5.Prompt, "新的严格审查人设") {
		t.Fatalf("expected updated persona to be re-injected, got: %s", req5.Prompt)
	}
}

func TestLeadRoutesUnmentionedFollowUpToOwningMember(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)

	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "分派频道"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "导出报表", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "主理人", AgentKind: "claudeCode", WorkDir: "/tmp/a", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "开发", AgentKind: "claudeCode", WorkDir: "/tmp/a", RoleKind: RoleDev, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = lead.ID
	ch.Collaboration.EnableLegacyMentionRelay = true
	if _, err := st.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}

	// 1. @开发 派活：主理人不参与，也不该拿到分派指令。
	if _, err := hub.SendUserMessage(ctx, ch.ID, top.ID, "@开发 实现导出报表"); err != nil {
		t.Fatal(err)
	}
	req, ok := drv.pop()
	if !ok || req.Member.ID != dev.ID {
		t.Fatalf("expected dev turn, got ok=%v req=%+v", ok, req)
	}
	if strings.Contains(req.Prompt, "[Lead Router]") {
		t.Fatalf("non-lead must not get the router block:\n%s", req.Prompt)
	}

	// 2. 开发完成，回复里没有 @，不触发接力。
	hub.OnTurnDone(ctx, ch.ID, top.ID, dev.ID, "导出报表已实现")
	if extra, ok := drv.pop(); ok {
		t.Fatalf("unexpected relay to %s", extra.Member.Handle)
	}

	// 3. 用户忘了 @：消息落到主理人，且必须带上前面那轮的上下文。
	if _, err := hub.SendUserMessage(ctx, ch.ID, top.ID, "报表还要加一列时间"); err != nil {
		t.Fatal(err)
	}
	req2, ok := drv.pop()
	if !ok || req2.Member.ID != lead.ID {
		t.Fatalf("expected lead turn, got ok=%v req=%+v", ok, req2)
	}
	for _, want := range []string{
		"[Lead Router]", "Role: dev",
		"@开发 实现导出报表", "导出报表已实现", "报表还要加一列时间",
	} {
		if !strings.Contains(req2.Prompt, want) {
			t.Fatalf("lead prompt missing %q:\n%s", want, req2.Prompt)
		}
	}

	// 4. 主理人转派 -> 开发被唤醒，拿到用户补充。
	hub.OnTurnDone(ctx, ch.ID, top.ID, lead.ID, "@开发 用户补充：报表还要加一列时间")
	req3, ok := drv.pop()
	if !ok || req3.Member.ID != dev.ID {
		t.Fatalf("expected dev to be woken by the lead, got ok=%v req=%+v", ok, req3)
	}
	if !strings.Contains(req3.Prompt, "报表还要加一列时间") {
		t.Fatalf("dev prompt missing the forwarded requirement:\n%s", req3.Prompt)
	}
}

func TestIsChannelSessionTitle(t *testing.T) {
	cases := []struct {
		title string
		want  bool
	}{
		{PromptContextHeader, true},
		{PromptRecentHeader, true},
		{groupInstructions, true},
		{"[CodeBay 频道协作上下文 / Channel Collaboration Context]", true},
		{"  [CodeBay 频道协作上下文 / Channel Collaboration Context]  ", true},
		{"[CodeBay 频道协作上下文", true},
		{"[最新频道消息 / Recent Channel Messages]", true},
		{"[系统提示] 这是本话题的首条消息，请在回复最开头单独输出一行", true},
		{"fix login flow", false},
		{"帮我改一下 [CodeBay 频道协作上下文] 的文案", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsChannelSessionTitle(tc.title); got != tc.want {
			t.Errorf("IsChannelSessionTitle(%q) = %v, want %v", tc.title, got, tc.want)
		}
	}
}

func TestKnownSessionIDsSurviveResetClearAndDelete(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "channels.sqlite")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	ch, err := store.CreateChannel(Channel{ProjectKey: "app", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(Member{
		ChannelID: ch.ID,
		Handle:    "dev",
		AgentKind: "claudeCode",
		WorkDir:   "/tmp/app",
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	top1 := ch.Topics[0]
	top2, err := store.CreateTopic(Topic{ChannelID: ch.ID, Title: "Bug B", Kind: TopicBug})
	if err != nil {
		t.Fatal(err)
	}

	if err := store.UpdateTopicMemberSession(top1.ID, m.ID, "prov-sess-1"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateTopicMemberSession(top2.ID, m.ID, "prov-sess-2"); err != nil {
		t.Fatal(err)
	}

	// Clearing topic 1, resetting member, and deleting channel must not drop
	// historical provider session IDs from channel_known_sessions.
	if err := store.ClearTopicMessages(top1.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetTopicMemberSession(top2.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteChannel(ch.ID); err != nil {
		t.Fatal(err)
	}

	ids, err := store.ListKnownSessionIDs()
	if err != nil {
		t.Fatal(err)
	}
	if !ids["prov-sess-1"] || !ids["prov-sess-2"] {
		t.Fatalf("known session IDs lost after clear/reset/delete: %+v", ids)
	}
	_ = store.Close()

	// Reopening the database preserves the known session IDs.
	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	ids, err = reopened.ListKnownSessionIDs()
	if err != nil {
		t.Fatal(err)
	}
	if !ids["prov-sess-1"] || !ids["prov-sess-2"] {
		t.Fatalf("known session IDs not persisted across reopen: %+v", ids)
	}
}

// A member's own model must survive a round trip and a later edit, and changing
// it must not tear down the session the member is already talking through.
func TestMemberModelPersistsWithoutResettingTheSession(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "channels.sqlite")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := store.CreateChannel(Channel{ProjectKey: "app", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(Member{
		ChannelID: ch.ID, Handle: "dev", AgentKind: "deepSeek",
		WorkDir: "/tmp/app", PermissionMode: "ask", Model: `"[\"xiaoduo\",\"qwen4-max\"]"`, ThoughtLevel: `"medium"`, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.Model != `"[\"xiaoduo\",\"qwen4-max\"]"` {
		t.Fatalf("AddMember dropped the model: %q", m.Model)
	}
	if m.ThoughtLevel != `"medium"` {
		t.Fatalf("AddMember dropped thought_level: %q", m.ThoughtLevel)
	}
	if err := store.UpdateTopicMemberSession(ch.Topics[0].ID, m.ID, "prov-1"); err != nil {
		t.Fatal(err)
	}
	m.PermissionMode = "plan"
	m.Model = `"[\"magpie\",\"xiaoduo/qwen4-max\"]"`
	m.ThoughtLevel = `"high"`
	updated, endpointChanged, err := store.UpdateMember(m)
	if err != nil {
		t.Fatal(err)
	}
	if endpointChanged {
		t.Fatal("a model change is not an endpoint change")
	}
	if sid, _, err := store.GetTopicMemberState(ch.Topics[0].ID, m.ID); err != nil || sid != "prov-1" {
		t.Fatalf("session lost on a model change: (%q, %v)", sid, err)
	}
	_ = store.Close()

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	fresh, err := reopened.GetMember(updated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.PermissionMode != m.PermissionMode {
		t.Fatalf("permission after reopen = %q", fresh.PermissionMode)
	}
	if fresh.Model != m.Model {
		t.Fatalf("model after reopen = %q, want %q", fresh.Model, m.Model)
	}
	if fresh.ThoughtLevel != m.ThoughtLevel {
		t.Fatalf("thought_level after reopen = %q, want %q", fresh.ThoughtLevel, m.ThoughtLevel)
	}
}

// TestHubCancelMemberIsolated pins single-member stop: only that member's turn
// dies, its placeholder reads cancelled, the topic keeps auto-relay, and late
// events from the stopped member neither revive it nor relay onward.
func TestHubCancelMemberIsolated(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)

	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "单停频道"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "单停", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力", AgentKind: "claudeCode", WorkDir: "/tmp/a", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac", AgentKind: "claudeCode", WorkDir: "/tmp/b", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "两边都跑", []string{m1.ID, m2.ID}, nil); err != nil {
		t.Fatal(err)
	}
	var msg1, msg2 int64
	msgs, _ := st.ListTopicMessages(top.ID, 10)
	for _, m := range msgs {
		if m.Status == MessageStreaming {
			if m.SenderID == m1.ID {
				msg1 = m.ID
			} else {
				msg2 = m.ID
			}
		}
	}
	if msg1 == 0 || msg2 == 0 {
		t.Fatalf("both members should hold streaming placeholders, msgs = %+v", msgs)
	}

	hub.OnToolUpdate(ch.ID, top.ID, m1.ID, ToolSummary{CallID: "one", Name: "tool"})
	hub.CancelMember(ch.ID, top.ID, m1.ID)
	if w, err := st.Workspace(top.ID); err != nil || w.Turn(msg1).Tools != 1 {
		t.Fatalf("cancelled turn lost tools: %+v %v", w.Turn(msg1), err)
	}

	drv.mu.Lock()
	canceled := append([]string(nil), drv.canceled...)
	turns := len(drv.requests)
	drv.mu.Unlock()
	if len(canceled) != 1 || canceled[0] != SessionKey(ch.ID, top.ID, m1.ID) {
		t.Fatalf("canceled = %v, want only m1's key", canceled)
	}
	if hub.IsTopicPaused(top.ID) {
		t.Fatal("CancelMember must not pause the topic's auto-relay")
	}
	if rt := hub.MemberStatus(ch.ID, top.ID, m1.ID); rt.State != MemberIdle || rt.ActiveMsgID != 0 {
		t.Fatalf("m1 runtime = %+v, want idle with no active message", rt)
	}
	if rt := hub.MemberStatus(ch.ID, top.ID, m2.ID); rt.State != MemberRunning {
		t.Fatalf("m2 runtime = %+v, want still running", rt)
	}
	msgs, _ = st.ListTopicMessages(top.ID, 10)
	for _, m := range msgs {
		if m.ID == msg1 && m.Status != MessageCancelled {
			t.Fatalf("m1 placeholder status = %q, want cancelled", m.Status)
		}
		if m.ID == msg2 && m.Status != MessageStreaming {
			t.Fatalf("m2 placeholder status = %q, want still streaming", m.Status)
		}
	}

	// Late stream/done events from the stopped member must not revive or relay.
	hub.OnStreamText(ch.ID, top.ID, m1.ID, "迟到流块", false)
	hub.OnTurnDone(ctx, ch.ID, top.ID, m1.ID, "@Mac 接力")
	drv.mu.Lock()
	after := len(drv.requests)
	drv.mu.Unlock()
	if after != turns {
		t.Fatalf("late events from the cancelled member triggered %d new turns", after-turns)
	}
	msgs, _ = st.ListTopicMessages(top.ID, 10)
	for _, m := range msgs {
		if m.ID == msg1 && m.Status != MessageCancelled {
			t.Fatalf("late events revived m1 placeholder to %q", m.Status)
		}
	}
}

func TestDesktopRecoveryMarksStaleStreamingMessagesCancelled(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "channels.sqlite")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "重启恢复"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	stale, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, SenderID: "m1",
		Text: "half", Status: MessageStreaming,
	})
	if err != nil {
		t.Fatal(err)
	}
	done, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser,
		Text: "hi", Status: MessageDone,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.startWork(WorkTurn{ID: stale.ID, Tokens: 42}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.updateStream(stale.ID, "half", []ToolSummary{{Name: "cmd", EndedMs: stale.CreatedAt.UnixMilli() + 250}}); err != nil {
		t.Fatal(err)
	}
	cutoff := stale.CreatedAt.Add(time.Second)
	active, err := reopened.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, SenderID: "m2", Status: MessageStreaming, CreatedAt: cutoff})
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.RecoverInterrupted(cutoff); err != nil {
		t.Fatal(err)
	}
	w, err := reopened.Workspace(top.ID)
	if r := w.Turn(stale.ID); err != nil || r.Tools != 1 || r.Millis != 250 || r.Tokens != 42 {
		t.Fatalf("recovered turn: %+v %v", r, err)
	}
	msgs, err := reopened.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.ID == active.ID && m.Status != MessageStreaming {
			t.Fatal("current turn was cancelled")
		}
		if m.ID == stale.ID && (m.Status != MessageCancelled || m.Text != "half") {
			t.Fatalf("stale streaming message status = %q, want cancelled", m.Status)
		}
		if m.ID == done.ID && m.Status != MessageDone {
			t.Fatalf("done message status = %q, want done", m.Status)
		}
	}
}

func TestHubResendCancelledMessagePreservesPromptAndImages(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "重发"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "重发", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "mac", AgentKind: "claudeCode", WorkDir: "/tmp/a", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "claudeCode", WorkDir: "/tmp/b", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	img := acp.Image{MimeType: "image/png", Data: "aW1n"}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "看下这张截图", []string{m1.ID}, []acp.Image{img}); err != nil {
		t.Fatal(err)
	}
	msgs, err := st.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var msgID int64
	for _, m := range msgs {
		if m.SenderType == SenderMember && m.SenderID == m1.ID && m.Status == MessageStreaming {
			msgID = m.ID
		}
	}
	if msgID == 0 {
		t.Fatalf("streaming placeholder missing: %+v", msgs)
	}
	hub.CancelMember(ch.ID, top.ID, m1.ID)
	if err := hub.ResendMessage(ctx, ch.ID, top.ID, msgID); err != nil {
		t.Fatalf("ResendMessage: %v", err)
	}
	drv.mu.Lock()
	reqs := append([]TurnRequest(nil), drv.requests...)
	drv.mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("turns = %d, want 2", len(reqs))
	}
	got := reqs[1]
	if got.Member.ID != m1.ID {
		t.Fatalf("resent turn member = %q, want %q", got.Member.ID, m1.ID)
	}
	if len(got.Images) != 1 || got.Images[0].MimeType != img.MimeType || got.Images[0].Data != img.Data {
		t.Fatalf("resent images = %+v, want %+v", got.Images, img)
	}
	if !strings.Contains(got.Prompt, "看下这张截图") {
		t.Fatalf("resent prompt missing original text: %q", got.Prompt)
	}
	msgs, err = st.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("resend appended a card: messages = %d, want 2 (user + reused member card)", len(msgs))
	}
	userMsgs := 0
	for _, m := range msgs {
		if m.SenderType == SenderUser {
			userMsgs++
		}
		if m.ID == msgID && m.Status != MessageStreaming {
			t.Fatalf("reused card status = %q, want streaming", m.Status)
		}
	}
	if userMsgs != 1 {
		t.Fatalf("resend appended %d user messages, want 1 total", userMsgs)
	}
}

func TestHubResendErrorMessageReusesCardAndDelete(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "重发错误"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "重发错误", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "mac", AgentKind: "claudeCode", WorkDir: "/tmp/a", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "修一下这个 bug", []string{m1.ID}, nil); err != nil {
		t.Fatal(err)
	}
	msgs, err := st.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var msgID int64
	for _, m := range msgs {
		if m.SenderType == SenderMember && m.SenderID == m1.ID {
			msgID = m.ID
		}
	}
	if msgID == 0 {
		t.Fatalf("streaming placeholder missing: %+v", msgs)
	}
	hub.OnTurnError(ch.ID, top.ID, m1.ID, "连接远端主机 vm121 失败：等待输入 SSH 密码")
	if err := hub.ResendMessage(ctx, ch.ID, top.ID, msgID); err != nil {
		t.Fatalf("ResendMessage: %v", err)
	}
	drv.mu.Lock()
	reqs := append([]TurnRequest(nil), drv.requests...)
	drv.mu.Unlock()
	if len(reqs) != 2 || reqs[1].Member.ID != m1.ID || !strings.Contains(reqs[1].Prompt, "修一下这个 bug") {
		t.Fatalf("resend request = %+v, want second turn for %s with original prompt", reqs, m1.ID)
	}
	if reqs[1].MessageID != msgID {
		t.Fatalf("resend message ID = %d, want reused %d", reqs[1].MessageID, msgID)
	}
	msgs, err = st.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("resend appended a card: messages = %d, want 2", len(msgs))
	}
	var reused *Message
	for i := range msgs {
		if msgs[i].ID == msgID {
			reused = &msgs[i]
		}
	}
	if reused == nil || reused.Status != MessageStreaming || reused.Error != "" || reused.Text != "" {
		t.Fatalf("reused card = %+v, want clean streaming row", reused)
	}
	hub.OnTurnError(ch.ID, top.ID, m1.ID, "连接远端主机 vm121 失败：等待输入 SSH 密码")
	if err := hub.DeleteMessage(ch.ID, top.ID, msgID); err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}
	msgs, err = st.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].SenderType != SenderUser {
		t.Fatalf("messages after delete = %+v, want only user message", msgs)
	}
	if err := hub.DeleteMessage(ch.ID, top.ID, msgs[0].ID); err == nil {
		t.Fatal("deleting a non-error message should fail")
	}
}

func TestSecondStoreDoesNotInterruptLiveReply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "channels.sqlite")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "running"})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0].ID
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: topic, SenderType: SenderMember, SenderID: "m", Status: MessageStreaming, Text: "partial"}); err != nil {
		t.Fatal(err)
	}
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	other.Close()
	rows, err := st.ListTopicMessages(topic, 1)
	if err != nil || len(rows) != 1 || rows[0].Status != MessageStreaming {
		t.Fatalf("opening another store changed the live reply: %v %v", rows, err)
	}
}

func TestDisabledMemberCancelAllTopicsAndRoutingFailover(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)

	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "双开发频道"})
	if err != nil {
		t.Fatal(err)
	}
	top1 := ch.Topics[0]
	top2, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "第二话题", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := st.AddMember(Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "claudeCode", WorkDir: "/tmp/mac", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	devA, err := st.AddMember(Member{
		ChannelID: ch.ID, Handle: "dev-a", DisplayName: "开发A",
		AgentKind: "claudeCode", WorkDir: "/tmp/a", RoleKind: RoleDev, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	devB, err := st.AddMember(Member{
		ChannelID: ch.ID, Handle: "dev-b", DisplayName: "开发B",
		AgentKind: "claudeCode", WorkDir: "/tmp/b", RoleKind: RoleDev, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = lead.ID
	ch.Collaboration.Developer = devA.ID
	ch.IsolationMode = IsolationShared
	if _, err := st.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}

	// Start devA in both topics and queue a follow-up in top1.
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top1.ID, "任务1", []string{devA.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top1.ID, "排队任务", []string{devA.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top2.ID, "任务2", []string{devA.ID}, nil); err != nil {
		t.Fatal(err)
	}
	// Drain initial requests.
	for _, ok := drv.pop(); ok; _, ok = drv.pop() {
	}

	// Disable devA and cancel across all topics.
	devA.Enabled = false
	if _, _, err := st.UpdateMember(devA); err != nil {
		t.Fatal(err)
	}
	hub.CancelMemberAllTopics(ch.ID, devA.ID)

	if rt := hub.MemberStatus(ch.ID, top1.ID, devA.ID); rt.State != MemberIdle || rt.Queued != 0 {
		t.Fatalf("devA top1 after disable = %+v, want idle and empty queue", rt)
	}
	if rt := hub.MemberStatus(ch.ID, top2.ID, devA.ID); rt.State != MemberIdle || rt.Queued != 0 {
		t.Fatalf("devA top2 after disable = %+v, want idle and empty queue", rt)
	}
	drv.mu.Lock()
	canceledCount := len(drv.canceled)
	drv.mu.Unlock()
	if canceledCount != 2 {
		t.Fatalf("canceledCount = %d, want 2 across top1 and top2", canceledCount)
	}

	// Explicitly addressing a disabled member must never reroute the request.
	for _, text := range []string{"@dev-a 请继续", "请@开发A 继续"} {
		if _, err := hub.SendUserMessage(ctx, ch.ID, top1.ID, text); err == nil || !strings.Contains(err.Error(), "停用") {
			t.Fatalf("missing disabled notice: %v", err)
		}
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top1.ID, "请继续", []string{devA.ID}, nil); err == nil {
		t.Fatal("disabled explicit target accepted")
	}
	if req, ok := drv.pop(); ok {
		t.Fatalf("misrouted to %s", req.Member.Handle)
	}
	if _, err := hub.SendUserMessage(ctx, ch.ID, top1.ID, "请继续"); err != nil {
		t.Fatal(err)
	}
	reqLead, ok := drv.pop()
	if !ok || reqLead.Member.ID != lead.ID {
		t.Fatalf("expected fallback to lead, got ok=%v req=%+v", ok, reqLead)
	}
	rosterSection, _, _ := strings.Cut(reqLead.Prompt, PromptRecentHeader)
	if strings.Contains(rosterSection, "@开发A") || strings.Contains(rosterSection, "@dev-a") {
		t.Fatalf("disabled devA should not appear as @mentionable in roster:\n%s", rosterSection)
	}
	if !strings.Contains(rosterSection, "Disabled members") || !strings.Contains(rosterSection, "开发A") {
		t.Fatalf("roster should note disabled devA:\n%s", rosterSection)
	}
	if !strings.Contains(rosterSection, "@开发B") {
		t.Fatalf("roster should include active devB:\n%s", rosterSection)
	}

	// Lead requests role:dev -> must automatically fail over to devB even though Developer was pinned to devA.
	hub.OnTurnDone(ctx, ch.ID, top1.ID, lead.ID, "[[请求:role:dev 实现订单导出]]")
	reqDevB, ok := drv.pop()
	if !ok || reqDevB.Member.ID != devB.ID {
		t.Fatalf("expected role:dev failover to devB, got ok=%v req=%+v", ok, reqDevB)
	}

	// Direct [[请求:@dev-a ...]] must not trigger disabled devA.
	hub.OnTurnDone(ctx, ch.ID, top1.ID, devB.ID, "[[请求:@dev-a 帮忙看看]]")
	if extra, ok := drv.pop(); ok {
		t.Fatalf("disabled devA must not be triggered by relay, got %+v", extra.Member.Handle)
	}
}

func TestDeletedMemberNotTreatedAsDisabledInPrompt(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "channels.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "跟单开发", MaxAutoHops: 6})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "orb-01", DisplayName: "BUG排查", AgentKind: "deepSeek", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	removed, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "mid-dev", DisplayName: "中台开发", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteMember(removed.ID); err != nil {
		t.Fatal(err)
	}
	ch, err = st.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "常规", Kind: TopicGeneral})
	if err != nil {
		t.Fatal(err)
	}
	prompt := BuildPrompt(ch, top, lead, []Message{{ID: 1, SenderType: SenderUser, SenderName: "你", Text: "你好"}}, map[string]MemberState{other.ID: MemberIdle}, true, false)
	rosterSection, _, _ := strings.Cut(prompt, PromptRecentHeader)
	if !strings.Contains(rosterSection, "2 members including you") || !strings.Contains(rosterSection, "Disabled members: none.") {
		t.Fatalf("expected authoritative 2-member roster with no disabled members:\n%s", rosterSection)
	}
	if !strings.Contains(rosterSection, "Members missing from this roster were removed") {
		t.Fatalf("expected deleted-member clarification in roster:\n%s", rosterSection)
	}
	if strings.Contains(rosterSection, "中台开发") || strings.Contains(rosterSection, "mid-dev") {
		t.Fatalf("deleted member should not appear in roster:\n%s", rosterSection)
	}
}

func TestMultiDirectiveSingleLineInterpret(t *testing.T) {
	w := Workspace{}
	r := &WorkTurn{ID: 427}
	out, _ := w.interpret(Channel{}, Member{ID: "m1", Handle: "mac", Enabled: true}, r, "正文说明\n[[阻塞:环境离线]] [[待决:是否改派]]")
	if len(r.Notes) != 2 || r.Notes[0].Kind != "阻塞" || r.Notes[1].Kind != "待决" || strings.Contains(out, "[[") {
		t.Fatal(out, r.Notes)
	}
}

func TestChannelResultWithoutNoteProtocol(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	for _, attached := range []bool{true, false} {
		h.SetMemberMCPAttached(c.ID, top.ID, a.ID, attached)
		if _, err := h.SendUserMessage(context.Background(), c.ID, top.ID, "检查日志"); err != nil {
			t.Fatal(err)
		}
		req, ok := d.pop()
		if !ok {
			t.Fatal("no turn")
		}
		for _, old := range []string{"workspace_note", "[[证据:", "[[结论:", "记录新增证据", "member_skills", "channel_read"} {
			if strings.Contains(req.Prompt, old) {
				t.Fatal("stale instruction", old)
			}
		}
		h.OnTurnDone(context.Background(), c.ID, top.ID, a.ID, "发现缓存未释放")
		w, err := h.store.Workspace(top.ID)
		if err != nil || len(w.Notes) != 0 || w.Turn(req.MessageID).Summary != "发现缓存未释放" {
			t.Fatal(err, w)
		}
	}
	for _, k := range []string{"证据", "结论", "事实", "假设", "排除"} {
		w := Workspace{Notes: []Note{{Kind: k, Text: "do-not-inject"}}}
		if strings.Contains(w.context(c, WorkTurn{}, nil, true, true), "do-not-inject") {
			t.Fatal(k)
		}
		r := WorkTurn{}
		w.interpret(c, a, &r, "[["+k+":old]]")
		if len(r.Notes) != 0 {
			t.Fatal("created obsolete note", k)
		}
	}
}

func TestMemberAvatarRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "avatars.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(Channel{ProjectKey: "app", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", WorkDir: "/app", Avatar: "portrait:1"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.GetMember(m.ID)
	if err != nil || got.Avatar != m.Avatar {
		t.Fatal("missing preset", err)
	}
	if err := store.UpdateTopicMemberSession(ch.Topics[0].ID, m.ID, "live"); err != nil {
		t.Fatal(err)
	}
	got.Avatar = "portrait:12"
	if _, changed, err := store.UpdateMember(got); err != nil || changed {
		t.Fatal("avatar changed the endpoint", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	fresh, err := reopened.GetChannel(ch.ID)
	if err != nil || len(fresh.Members) != 1 || fresh.Members[0].Avatar != got.Avatar {
		t.Fatal("missing saved avatar", err)
	}
	if id, _, err := reopened.GetTopicMemberState(ch.Topics[0].ID, m.ID); err != nil || id != "live" {
		t.Fatal("lost session", err)
	}
}

func TestTopicNextHintLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	drv := &fakeDriver{}
	hub := NewHub(st, drv, nil)

	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "提示群"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	dev, err := st.AddMember(Member{
		ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力",
		AgentKind: "claudeCode", WorkDir: "/tmp/dev", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := st.AddMember(Member{
		ChannelID: ch.ID, Handle: "qa", DisplayName: "测试",
		AgentKind: "claudeCode", WorkDir: "/tmp/qa", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = dev.ID
	if _, err := st.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}

	var deltas []string
	var metaCount int
	hub.SetOnEvent(func(ev ChangeEvent) {
		if ev.Kind == ChangeStreamDelta {
			deltas = append(deltas, ev.Text)
		} else if ev.Kind == ChangeMeta && ev.TopicID == top.ID {
			metaCount++
		}
	})

	if _, err := hub.SendUserMessage(ctx, ch.ID, top.ID, "实现登录功能"); err != nil {
		t.Fatal(err)
	}
	req, ok := drv.pop()
	if !ok || !strings.Contains(req.SessionInstructions(), "[[next:") || strings.Contains(req.Prompt, "[[next:") {
		t.Fatalf("next hint instruction must be in session instructions, not repeated in dynamic prompt: %s", req.Prompt)
	}

	hub.OnStreamText(ch.ID, top.ID, dev.ID, "已经实现登录接口。\n[[next:运行登录", true)
	if len(deltas) == 0 || strings.Contains(deltas[len(deltas)-1], "[[next:") {
		t.Fatalf("streaming delta leaked partial next hint: %q", deltas)
	}

	hub.OnTurnDone(ctx, ch.ID, top.ID, dev.ID, "已经实现登录接口。\n[[next:运行登录单测并构建应用]]")
	gotTop, err := st.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTop.NextHint != "运行登录单测并构建应用" {
		t.Fatalf("topic next_hint = %q, want 运行登录单测并构建应用", gotTop.NextHint)
	}
	list, err := st.ListChannels()
	if err != nil || len(list) == 0 || list[0].Topics[0].NextHint != "运行登录单测并构建应用" {
		t.Fatalf("ListChannels next_hint missing: %+v err=%v", list, err)
	}
	msgs, err := st.ListTopicMessages(top.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	last := msgs[len(msgs)-1]
	if strings.Contains(last.Text, "[[next:") || !strings.Contains(last.Text, "已经实现登录接口") {
		t.Fatalf("stored message should hide [[next:...]] tag: %q", last.Text)
	}
	if metaCount == 0 {
		t.Fatalf("expected ChangeMeta event after updating topic next_hint")
	}

	// Next user message clears stale hint immediately.
	if _, err := hub.SendUserMessage(ctx, ch.ID, top.ID, "继续"); err != nil {
		t.Fatal(err)
	}
	if cleared, _ := st.GetTopic(top.ID); cleared.NextHint != "" {
		t.Fatalf("user message should clear stale next_hint, got %q", cleared.NextHint)
	}

	// When handing off to downstream peer, do not overwrite topic next_hint early.
	hub.OnTurnDone(ctx, ch.ID, top.ID, dev.ID, "我已改完。\n[[请求:@"+peer.Handle+" 帮忙验证]]\n[[next:不要提前写入的提示]]")
	if handed, _ := st.GetTopic(top.ID); handed.NextHint != "" {
		t.Fatalf("relay turn should not persist next_hint, got %q", handed.NextHint)
	}

	// ClearTopicMessages resets next_hint.
	if err := st.UpdateTopicNextHint(top.ID, "临时提示"); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearTopicMessages(top.ID); err != nil {
		t.Fatal(err)
	}
	if cleared, _ := st.GetTopic(top.ID); cleared.NextHint != "" {
		t.Fatalf("ClearTopicMessages should reset next_hint, got %q", cleared.NextHint)
	}
}
