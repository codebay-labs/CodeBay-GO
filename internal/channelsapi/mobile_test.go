package channelsapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
