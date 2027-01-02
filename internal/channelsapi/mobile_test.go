package channelsapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestMobilePageProjection(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team", Avatar: "group:9"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", Enabled: true, WorkDir: t.TempDir(), Avatar: "portrait:12"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := svc.list(context.Background(), json.RawMessage(`{"mobile":true}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(data)
	for _, key := range []string{"portrait:12", "group:9"} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("missing avatar %s", key)
		}
	}
	topic := ch.Topics[0].ID
	msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: "member", SenderID: m.ID, Text: "reply", Tools: []channels.ToolSummary{{Name: "read", Output: strings.Repeat("x", 5<<20)}}})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"topic_id": topic, "mobile": true, "anchor": msg.ID, "limit": 50})
	page, err := svc.messagesPage(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(page)
	if err != nil || len(raw) > 16<<10 || !strings.Contains(string(raw), "reply") || !strings.Contains(string(raw), "read") || !strings.Contains(string(raw), m.ID) {
		t.Fatalf("invalid mobile response, size=%d err=%v", len(raw), err)
	}
}

func TestMobileRichProjection(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team", Avatar: "group:9"})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0].ID
	updatedTopic := ch.Topics[0]
	updatedTopic.Kind = channels.TopicFeature
	updatedTopic.Status = channels.TopicOpen
	if _, err := store.UpdateTopic(updatedTopic); err != nil {
		t.Fatal(err)
	}
	raw, err := svc.list(context.Background(), json.RawMessage(`{"mobile":true}`))
	if err != nil {
		t.Fatal(err)
	}
	list, ok := raw.([]map[string]any)
	if !ok {
		t.Fatalf("list type = %T", raw)
	}
	if len(list) != 1 {
		t.Fatalf("mobileChannels = %d", len(list))
	}
	topics := list[0]["topics"].([]map[string]any)
	if topics[0]["kind"] != "feature" || topics[0]["status"] != "open" {
		t.Fatalf("topic projection = %#v", topics[0])
	}

	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 30, G: 120, B: 220, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	msg, err := store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: topic, SenderType: channels.SenderMember, SenderID: "m", SenderName: "Dev",
		Text: "done", Status: channels.MessageDone, DurationMs: 8700, Mentions: []string{"dev"},
		Images: []acp.Image{{MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(pngBuf.Bytes())}},
		Tools: []channels.ToolSummary{{
			Name: "bash", Kind: "execute", Status: "completed", Command: "ls -la", Output: "a\nb",
			StartedMs: 100, EndedMs: 250, PhaseIdx: 1, Phase: "check",
		}},
		Context:   &acp.TurnContext{Used: 1200, Size: 8000, Managed: true},
		CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err := mobilePage([]channels.Message{msg}, false)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(page["messages"])
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, want := range []string{`"duration_ms":8700`, `"mentions":["dev"]`, `"command":"ls -la"`, `"output":"a\nb"`, `"mime_type":"image/png"`, `"size":8000`, `"used":1200`} {
		if !strings.Contains(text, want) {
			t.Fatalf("mobile page missing %s: %s", want, text)
		}
	}
}

func TestMobileProjectionCarriesVisibilityAndTimestamps(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "follow-up", Kind: channels.TopicGeneral, Status: channels.TopicOpen})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetChannelHiddenInAll(ch.ID, true); err != nil {
		t.Fatal(err)
	}
	raw, err := svc.list(context.Background(), json.RawMessage(`{"mobile":true}`))
	if err != nil {
		t.Fatal(err)
	}
	list, ok := raw.([]map[string]any)
	if !ok || len(list) != 1 {
		t.Fatalf("mobile list = %#v", raw)
	}
	row := list[0]
	if row["hidden_in_all"] != true {
		t.Fatalf("hidden_in_all = %#v", row["hidden_in_all"])
	}
	for _, key := range []string{"created_at", "updated_at"} {
		if v, ok := row[key].(int64); !ok || v <= 0 {
			t.Fatalf("%s = %#v, want positive unix millis", key, row[key])
		}
	}
	topics := row["topics"].([]map[string]any)
	if len(topics) != 2 {
		t.Fatalf("topics = %#v", topics)
	}
	var found bool
	for _, tp := range topics {
		if tp["id"] == topic.ID {
			found = true
			for _, key := range []string{"created_at", "updated_at"} {
				if v, ok := tp[key].(int64); !ok || v <= 0 {
					t.Fatalf("topic %s = %#v, want positive unix millis", key, tp[key])
				}
			}
		}
	}
	if !found {
		t.Fatalf("new topic missing from mobile projection: %#v", topics)
	}
}

func TestMobilePageByteBudget(t *testing.T) {
	msgs := []channels.Message{{ID: 1}, {ID: 2}, {ID: 3}}
	for i := range msgs {
		msgs[i].Text = strings.Repeat("x", 400<<10)
	}
	page, err := mobilePage(msgs, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil || len(raw) > 1<<20 {
		t.Fatalf("page size %d err %v", len(raw), err)
	}
	var result struct {
		Messages []channels.Message `json:"messages"`
		Older    bool               `json:"older"`
	}
	if json.Unmarshal(raw, &result) != nil || !result.Older || len(result.Messages) != 2 || result.Messages[0].ID != 2 || result.Messages[1].ID != 3 {
		t.Fatal("expected newest contiguous page with older cursor")
	}
}

func TestMobileLargeMessageParts(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0].ID
	text := strings.Repeat("消息😀<>&", 100000)
	msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: "member", Text: text})
	if err != nil {
		t.Fatal(err)
	}
	page, err := mobilePage([]channels.Message{msg}, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil || len(raw) > 1<<20 {
		t.Fatalf("invalid page size %d", len(raw))
	}
	var start struct {
		Messages []channels.Message `json:"messages"`
		Next     string             `json:"next_part"`
	}
	if json.Unmarshal(raw, &start) != nil || len(start.Messages) != 1 || start.Next == "" {
		t.Fatal("missing continuation")
	}
	var result strings.Builder
	result.WriteString(start.Messages[0].Text)
	for cursor := start.Next; cursor != ""; {
		args, _ := json.Marshal(map[string]any{"mobile": true, "topic_id": topic, "part": cursor})
		data, err := svc.messagesPage(context.Background(), args)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(data)
		if err != nil || len(raw) > 1<<20 {
			t.Fatal("part too large")
		}
		var part struct {
			Text string `json:"text"`
			Next string `json:"next_part"`
		}
		if json.Unmarshal(raw, &part) != nil || part.Next == cursor || part.Text == "" {
			t.Fatal("invalid part")
		}
		result.WriteString(part.Text)
		cursor = part.Next
	}
	if result.String() != text {
		t.Fatal("reassembled text differs")
	}
	if _, err := mobileTextPart(msg, 3, "obsolete"); err == nil {
		t.Fatal("accepted stale revision")
	}
}

func TestMobileToolsCountAndWindow(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0].ID
	appendWithTools := func(count int, extra ...channels.ToolSummary) channels.Message {
		tools := make([]channels.ToolSummary, 0, count+len(extra))
		for i := 0; i < 5; i++ {
			tools = append(tools, extra...)
		}
		for i := 0; i < count; i++ {
			tool := channels.ToolSummary{Name: fmt.Sprintf("t%d", i), Status: "completed", Output: strings.Repeat("x", 16<<10)}
			tools = append(tools, tool)
		}
		msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: "member", SenderID: "m", Status: channels.MessageStreaming, Tools: tools})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	pageJSON := func(msg channels.Message) (string, int) {
		args, _ := json.Marshal(map[string]any{"topic_id": topic, "mobile": true, "anchor": msg.ID, "limit": 1})
		page, err := svc.messagesPage(context.Background(), args)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct {
			Messages []struct {
				Tools     []map[string]any `json:"tools"`
				ToolCount int              `json:"tool_count"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded.Messages) != 1 {
			t.Fatalf("decode page: %v %s", err, raw)
		}
		names := make([]string, 0, len(decoded.Messages[0].Tools))
		for _, row := range decoded.Messages[0].Tools {
			names = append(names, row["name"].(string))
		}
		return strings.Join(names, ",") + fmt.Sprintf("|%d", decoded.Messages[0].ToolCount), len(raw)
	}
	nameWindow := func(prefix string, start, count int) string {
		names := make([]string, 0, count)
		for i := start; i < start+count; i++ {
			names = append(names, fmt.Sprintf("%s%d", prefix, i))
		}
		return strings.Join(names, ",")
	}
	invalid := []channels.ToolSummary{{Name: "  "}, {Name: ""}}
	for _, tc := range []struct {
		count int
		total int
		first int
		extra []channels.ToolSummary
	}{
		{20, 20, 0, nil},
		{21, 21, 1, invalid},
		{300, 300, 280, invalid},
	} {
		msg := appendWithTools(tc.count, tc.extra...)
		got, size := pageJSON(msg)
		want := nameWindow("t", tc.first, 20) + fmt.Sprintf("|%d", tc.total)
		if got != want {
			t.Fatalf("count %d: got %s want %s", tc.count, got, want)
		}
		if size > 320<<10 {
			t.Fatalf("count %d: response too large: %d", tc.count, size)
		}
	}

	msg := appendWithTools(300, invalid...)
	call := func(params map[string]any) (map[string]any, error) {
		args, _ := json.Marshal(params)
		out, err := svc.messagesTools(context.Background(), args)
		if err != nil {
			return nil, err
		}
		return out.(map[string]any), nil
	}
	latest, err := call(map[string]any{"topic_id": topic, "message_id": msg.ID, "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	if latest["total"] != 300 || latest["start"] != 280 || latest["older"] != true {
		t.Fatalf("latest page meta = %#v", latest)
	}
	rows := latest["tools"].([]map[string]any)
	if len(rows) != 20 || rows[0]["name"] != "t280" || rows[19]["name"] != "t299" {
		t.Fatalf("latest rows = %d %v", len(rows), rows[0])
	}
	older, err := call(map[string]any{"topic_id": topic, "message_id": msg.ID, "before": 280, "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	if older["total"] != 300 || older["start"] != 260 || older["older"] != true {
		t.Fatalf("older page meta = %#v", older)
	}
	olderRows := older["tools"].([]map[string]any)
	if len(olderRows) != 20 || olderRows[0]["name"] != "t260" || olderRows[19]["name"] != "t279" {
		t.Fatalf("older rows first = %v", olderRows[0])
	}
	first, err := call(map[string]any{"topic_id": topic, "message_id": msg.ID, "before": 20})
	if err != nil {
		t.Fatal(err)
	}
	if first["total"] != 300 || first["start"] != 0 || first["older"] != false {
		t.Fatalf("first page meta = %#v", first)
	}
	short, err := call(map[string]any{"topic_id": topic, "message_id": msg.ID, "before": 7, "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	if short["start"] != 0 || len(short["tools"].([]map[string]any)) != 7 {
		t.Fatalf("short page = %d start=%v", len(short["tools"].([]map[string]any)), short["start"])
	}
	for _, bad := range []map[string]any{
		{"topic_id": topic, "message_id": msg.ID, "limit": 21},
		{"topic_id": topic, "message_id": msg.ID, "before": -1},
		{"topic_id": topic, "message_id": 0},
		{"topic_id": "", "message_id": msg.ID},
	} {
		if _, err := call(bad); err == nil {
			t.Fatalf("accepted invalid params %#v", bad)
		}
	}
	if _, err := call(map[string]any{"topic_id": topic, "message_id": msg.ID + 999}); err == nil {
		t.Fatal("accepted missing message")
	}
}

func TestMobilePageProjectionIncludesSource(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0].ID
	msg, err := store.AppendMessage(channels.Message{
		ChannelID:  ch.ID,
		TopicID:    topic,
		SenderType: channels.SenderUser,
		Source:     channels.SourceCodeBayUI,
		Status:     channels.MessageDone,
		Text:       "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"topic_id": topic, "mobile": true, "anchor": msg.ID, "limit": 50})
	page, err := svc.messagesPage(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"source":"codebay_ui"`) {
		t.Fatalf("mobile page missing source field: %s", raw)
	}
}

func TestCompactPageBudget(t *testing.T) {
	p, err := projectPage([]channels.Message{{ID: 1, Text: strings.Repeat("界", 40000)}}, false, false, false, true, 32768)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	if len(raw) > 32768 || p["next_part"] == "" {
		t.Fatalf("budget or continuation: %d", len(raw))
	}
}

// Completed turns are numerous in old topics. Fetch just a small recent tool
// window on the timeline; the existing tools RPC must retain the entire audit.
func TestMobileCompletedTurnKeepsSmallTimelineAndFullToolHistory(t *testing.T) {
	tools := make([]channels.ToolSummary, 50)
	for i := range tools {
		tools[i] = channels.ToolSummary{Name: fmt.Sprintf("tool-%d", i), Status: "completed", Output: strings.Repeat("x", 8<<10)}
	}
	m := channels.Message{ID: 1, Status: channels.MessageDone, Text: "complete", Tools: tools}
	page, err := mobilePage([]channels.Message{m}, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Messages []struct {
			Tools []map[string]any `json:"tools"`
			Count int              `json:"tool_count"`
		} `json:"messages"`
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	row := result.Messages[0]
	if row.Count != 50 || len(row.Tools) != 3 || row.Tools[0]["name"] != "tool-47" || len(raw) > 30<<10 {
		t.Fatalf("completed timeline window: count=%d rows=%d bytes=%d", row.Count, len(row.Tools), len(raw))
	}
	older, total, start := mobileToolPage(tools, 47, 20)
	if total != 50 || start != 27 || len(older) != 20 || older[0]["name"] != "tool-27" || older[19]["name"] != "tool-46" {
		t.Fatal("older tool history was lost")
	}
}

func TestMobileProgressFromFullHistoryOutsideRecentToolWindow(t *testing.T) {
	tools := []channels.ToolSummary{{Name: "first", PhaseIdx: 1, Phase: "旧阶段"}, {Name: "latest", PhaseIdx: 2, Phase: "最新执行说明"}}
	for i := 0; i < mobileMaxTools+4; i++ {
		tools = append(tools, channels.ToolSummary{Name: "silent", PhaseIdx: 3, Output: "private log"})
	}
	msg := channels.Message{ID: 1, SenderType: channels.SenderMember, Status: channels.MessageStreaming, Tools: tools}
	fields := mobileMessageFields(msg)
	if fields["progress_text"] != "最新执行说明" || fields["tool_count"] != len(tools) {
		t.Fatal(fields)
	}
	if len(fields["tools"].([]map[string]any)) != mobileMaxTools {
		t.Fatal("tool window changed")
	}
	msg.Text = "新输出"
	if _, ok := mobileMessageFields(msg)["progress_text"]; ok {
		t.Fatal("duplicated visible output")
	}
	msg.Text = "最终结果"
	msg.Status = channels.MessageDone
	if _, ok := mobileMessageFields(msg)["progress_text"]; ok {
		t.Fatal("progress leaked into final")
	}
}

func TestMobileCriticalReceiptsAndIssueCountOutsideWindow(t *testing.T) {
	tools := []channels.ToolSummary{
		{CallID: "channel-input:p1", Name: "权限请求", Kind: "channel_permission", Status: "allowed", Output: "已允许"},
		{CallID: "channel-input:q1", Name: "选择方案", Kind: "channel_question", Status: "answered", Output: "已选择 B"},
		{CallID: "fake", Name: "伪造审批", Kind: "channel_permission", Status: "allowed"},
		{Name: "failed historical tool", Status: "failed"},
	}
	for i := 0; i < mobileMaxTools+4; i++ {
		tools = append(tools, channels.ToolSummary{Name: "ordinary tool", Status: "completed"})
	}
	fields := mobileMessageFields(channels.Message{ID: 1, SenderType: channels.SenderMember, Status: channels.MessageDone, Tools: tools, Text: "结果"})
	if fields["input_receipt_count"] != 2 || fields["tool_issue_count"] != 1 {
		t.Fatal(fields)
	}
	receipts := fields["input_receipts"].([]map[string]any)
	if len(receipts) != 2 || receipts[0]["output"] != "已允许" || receipts[1]["output"] != "已选择 B" {
		t.Fatal(receipts)
	}
	if len(fields["tools"].([]map[string]any)) != mobileFinishedTools {
		t.Fatal("normal tool window expanded")
	}
}
