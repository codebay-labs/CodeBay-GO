package chatbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestIPCBackendMapsWhitelistedCalls(t *testing.T) {
	fake := newFakeIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsList:
			return []map[string]any{
				{
					"id":       "g1",
					"kind":     "group",
					"name":     "Team",
					"persona":  "secret persona",
					"policies": []string{"secret policy"},
					"remote":   map[string]any{"host": "secret-host"},
					"work_dir": "/secret/project",
					"members": []map[string]any{
						{"handle": "dev", "display_name": "Dev", "work_dir": "/secret/dev", "session_id": "sess-secret", "model": "secret-model"},
						{"handle": "qa"},
					},
					"topics": []map[string]any{
						{"id": "t1", "channel_id": "g1", "title": "Topic", "verify": "secret verify", "work_dir_overrides": map[string]string{"dev": "/secret"}},
					},
				},
				{"id": "d1", "kind": "dm", "name": "DM", "members": []map[string]any{{"handle": "u1", "display_name": "User"}}},
			}, nil
		case protocol.MethodChannelsGet:
			return map[string]any{
				"id":       "g1",
				"kind":     "group",
				"name":     "Team",
				"work_dir": "/secret/project",
				"members":  []map[string]any{{"handle": "dev", "display_name": "Dev", "work_dir": "/secret/dev"}},
				"topics":   []map[string]any{{"id": "t1", "channel_id": "g1", "title": "Topic", "verify": "secret verify"}},
				"secret":   "secret-channel-field",
				"remote":   map[string]any{"addr": "secret-remote"},
				"lead_id":  "secret-lead",
				"persona":  "secret-persona",
				"policies": []string{"secret-policy"},
			}, nil
		case protocol.MethodChannelsTopicCreate:
			return map[string]any{
				"id":                 "t9",
				"channel_id":         "g1",
				"title":              "New topic",
				"verify":             "secret-verify",
				"work_dir_overrides": map[string]string{"dev": "/secret/path"},
			}, nil
		case protocol.MethodChannelsMessagesPage:
			return map[string]any{
				"messages": []map[string]any{
					{
						"id":            10,
						"sender_type":   "user",
						"sender_name":   "你",
						"sender_handle": "u1",
						"text":          "hello",
						"status":        "done",
						"context":       "secret-context",
						"tools":         []string{"secret-tool"},
						"images":        []string{"secret-image"},
						"error":         "secret-error",
						"sender_remote": "secret-sender-remote",
					},
					{
						"id":            11,
						"sender_type":   "member",
						"sender_name":   "Dev",
						"sender_handle": "dev",
						"text":          "working",
						"status":        "streaming",
					},
					{
						"id":            12,
						"sender_type":   "external",
						"sender_handle": "ext",
						"text":          "external",
						"status":        "error",
					},
					{
						"id":          13,
						"sender_type": "system",
						"sender_name": "System",
						"text":        "stopped",
						"status":      "cancelled",
					},
				},
				"older": true,
				"newer": false,
			}, nil
		case protocol.MethodChannelsSend:
			return map[string]any{"id": 99, "text": "secret-echo"}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unknown method %s", method)
		}
	})
	backend := NewIPCBackend(fake.socket, 2*time.Second)
	ctx := context.Background()

	channels, err := backend.ListChannels(ctx)
	if err != nil {
		t.Fatalf("ListChannels: %v", err)
	}
	if len(channels) != 2 {
		t.Fatalf("channels = %d, want 2", len(channels))
	}
	g := channels[0]
	if g.ID != "g1" || g.Kind != "group" || g.Name != "Team" {
		t.Fatalf("unexpected group: %+v", g)
	}
	if len(g.Members) != 2 || g.Members[0].Handle != "dev" || g.Members[0].Name != "Dev" || g.Members[1] != (MemberInfo{Handle: "qa", Name: "qa"}) {
		t.Fatalf("members = %+v", g.Members)
	}
	if len(g.Topics) != 1 || g.Topics[0] != (TopicInfo{ID: "t1", Title: "Topic"}) {
		t.Fatalf("topics = %+v", g.Topics)
	}
	if channels[1].Kind != "dm" {
		t.Fatalf("dm channel kind = %q", channels[1].Kind)
	}

	ch, err := backend.GetChannel(ctx, "g1")
	if err != nil {
		t.Fatalf("GetChannel: %v", err)
	}
	if ch.ID != "g1" || ch.Topics[0].Title != "Topic" || len(ch.Members) != 1 {
		t.Fatalf("channel = %+v", ch)
	}
	calls := fake.Calls()
	if calls[1].Method != protocol.MethodChannelsGet {
		t.Fatalf("second call = %s", calls[1].Method)
	}
	var gotID string
	decodeParam(t, calls[1], "id", &gotID)
	if gotID != "g1" {
		t.Fatalf("channels.get id = %q", gotID)
	}

	topic, err := backend.CreateTopic(ctx, "g1", "New topic")
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	if topic != (TopicInfo{ID: "t9", Title: "New topic"}) {
		t.Fatalf("topic = %+v", topic)
	}
	createCall := fake.Calls()[2]
	if createCall.Method != protocol.MethodChannelsTopicCreate {
		t.Fatalf("third call = %s", createCall.Method)
	}
	keys := paramKeys(createCall)
	if len(keys) != 2 || !keys["channel_id"] || !keys["title"] {
		t.Fatalf("topic.create params = %#v", keys)
	}

	page, err := backend.PageMessages(ctx, "t1", 123, PageLimit)
	if err != nil {
		t.Fatalf("PageMessages: %v", err)
	}
	if !page.HasMore || len(page.Messages) != 4 {
		t.Fatalf("page = %+v", page)
	}
	m0 := page.Messages[0]
	if m0.ID != 10 || m0.Sender != "你" || m0.Kind != "user" || m0.Text != "hello" || m0.Status != "done" {
		t.Fatalf("message 0 = %+v", m0)
	}
	if page.Messages[1].Kind != "member" || page.Messages[1].Status != "running" {
		t.Fatalf("message 1 = %+v", page.Messages[1])
	}
	if page.Messages[2].Sender != "ext" || page.Messages[2].Kind != "system" || page.Messages[2].Status != "failed" {
		t.Fatalf("message 2 = %+v", page.Messages[2])
	}
	if page.Messages[3].Kind != "system" || page.Messages[3].Status != "canceled" {
		t.Fatalf("message 3 = %+v", page.Messages[3])
	}
	pageCall := fake.Calls()[3]
	var gotTopic string
	var gotAnchor int64
	var gotLimit int
	var gotForward bool
	decodeParam(t, pageCall, "topic_id", &gotTopic)
	decodeParam(t, pageCall, "anchor", &gotAnchor)
	decodeParam(t, pageCall, "limit", &gotLimit)
	decodeParam(t, pageCall, "forward", &gotForward)
	if gotTopic != "t1" || gotAnchor != 122 || gotLimit != PageLimit || gotForward {
		t.Fatalf("page params = topic %q anchor %d limit %d forward %v", gotTopic, gotAnchor, gotLimit, gotForward)
	}
	var mobile bool
	decodeParam(t, pageCall, "mobile", &mobile)
	if !mobile || len(paramKeys(pageCall)) != 5 {
		t.Fatalf("page params keys = %#v", paramKeys(pageCall))
	}

	if _, err := backend.PageMessages(ctx, "t1", 0, PageLimit); err != nil {
		t.Fatalf("PageMessages without before: %v", err)
	}
	decodeParam(t, fake.Calls()[4], "anchor", &gotAnchor)
	if gotAnchor != math.MaxInt64 {
		t.Fatalf("default anchor = %d, want MaxInt64", gotAnchor)
	}
	if _, err := backend.PageMessages(ctx, "t1", 1, PageLimit); err != nil {
		t.Fatalf("PageMessages before 1: %v", err)
	}
	decodeParam(t, fake.Calls()[5], "anchor", &gotAnchor)
	if gotAnchor != 0 {
		t.Fatalf("before=1 anchor = %d, want 0", gotAnchor)
	}

	if err := backend.SendMessage(ctx, "g1", "t1", "@dev hello", nil, 0); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	sendCall := fake.Calls()[6]
	if sendCall.Method != protocol.MethodChannelsSend {
		t.Fatalf("send call = %s", sendCall.Method)
	}
	sendKeys := paramKeys(sendCall)
	if len(sendKeys) != 3 || !sendKeys["channel_id"] || !sendKeys["topic_id"] || !sendKeys["text"] {
		t.Fatalf("send params keys = %#v", sendKeys)
	}
	var gotText string
	decodeParam(t, sendCall, "text", &gotText)
	if gotText != "@dev hello" {
		t.Fatalf("send text = %q", gotText)
	}
	img := Image{MimeType: "image/png", Data: "aGk="}
	if err := backend.SendMessage(ctx, "g1", "t1", "", []Image{img}, 42); err != nil {
		t.Fatalf("SendMessage with image: %v", err)
	}
	extended := fake.Calls()[7]
	extKeys := paramKeys(extended)
	if len(extKeys) != 5 || !extKeys["images"] || !extKeys["reply_to"] {
		t.Fatalf("extended send params keys = %#v", extKeys)
	}
	var gotImages []struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	}
	decodeParam(t, extended, "images", &gotImages)
	var gotReply int64
	decodeParam(t, extended, "reply_to", &gotReply)
	if gotReply != 42 || len(gotImages) != 1 || gotImages[0].MimeType != "image/png" || gotImages[0].Data != "aGk=" {
		t.Fatalf("extended send = %+v reply=%d", gotImages, gotReply)
	}
}

func TestIPCBackendErrorMappingAndNoRetry(t *testing.T) {
	var mode atomic.Value
	mode.Store("")
	fake := newFakeIPC(t, func(method string, _ json.RawMessage) (any, error) {
		switch mode.Load().(string) {
		case "not_found":
			return nil, protocol.Errorf(protocol.CodeNotFound, "missing /secret/path")
		case "invalid":
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "bad params")
		case "busy":
			return nil, protocol.Errorf(protocol.CodeBusy, "busy")
		case "timeout":
			return nil, protocol.Errorf(protocol.CodeTimeout, "timed out")
		case "internal":
			return nil, protocol.Errorf(protocol.CodeInternal, "token=secret-value /secret/path")
		case "internal_not_found":
			return nil, protocol.Errorf(protocol.CodeInternal, "channels: not found")
		case "malformed":
			return "not-an-object", nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unknown")
		}
	})
	backend := NewIPCBackend(fake.socket, 2*time.Second)
	ctx := context.Background()
	cases := []struct {
		mode string
		want error
	}{
		{"not_found", ErrNotFound},
		{"invalid", ErrInvalid},
		{"busy", ErrUnavailable},
		{"timeout", ErrTimeout},
		{"internal", ErrUpstream},
		{"internal_not_found", ErrNotFound},
	}
	for _, tc := range cases {
		mode.Store(tc.mode)
		_, err := backend.GetChannel(ctx, "g1")
		if !errors.Is(err, tc.want) {
			t.Fatalf("mode %s: err = %v, want %v", tc.mode, err, tc.want)
		}
	}
	mode.Store("internal")
	if err := backend.SendMessage(ctx, "g1", "t1", "hello", nil, 0); !errors.Is(err, ErrUpstream) {
		t.Fatalf("send internal err = %v", err)
	}
	if n := fake.Count(protocol.MethodChannelsSend); n != 1 {
		t.Fatalf("send calls = %d, want 1 (no retry)", n)
	}
	mode.Store("malformed")
	if _, err := backend.GetChannel(ctx, "g1"); !errors.Is(err, ErrUpstream) {
		t.Fatalf("malformed err = %v", err)
	}
}

func TestIPCBackendOfflineAndTimeout(t *testing.T) {
	offline := NewIPCBackend("/tmp/cbt-does-not-exist/daemon.sock", 100*time.Millisecond)
	if _, err := offline.ListChannels(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("offline err = %v, want ErrUnavailable", err)
	}

	release := make(chan struct{})
	fake := newFakeIPC(t, func(method string, _ json.RawMessage) (any, error) {
		if method == protocol.MethodChannelsSend {
			<-release
			return map[string]any{"id": 1}, nil
		}
		<-release
		return []any{}, nil
	})
	backend := NewIPCBackend(fake.socket, 40*time.Millisecond)
	start := time.Now()
	_, err := backend.ListChannels(context.Background())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("timeout err = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
	close(release)
}

func TestIPCBackendRejectsMissingSocket(t *testing.T) {
	backend := NewIPCBackend("", time.Second)
	if _, err := backend.ListChannels(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing socket err = %v", err)
	}
}

func TestIPCBackendSanitizesRichMessageMetadata(t *testing.T) {
	fake := newFakeIPC(t, func(method string, _ json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsList:
			return []map[string]any{{
				"id": "g1", "kind": "group", "name": "Team",
				"members": []map[string]any{{"handle": "mac1", "display_name": "Mac1", "model": "\"[\\\"deepseek-official\\\",\\\"deepseek-v4.1-flash\\\"]\""}},
				"topics":  []map[string]any{{"id": "t1", "title": "Feature", "kind": "feature", "status": "open"}},
			}}, nil
		case protocol.MethodChannelsMessagesPage:
			out := strings.Repeat("z", 9<<10)
			return map[string]any{
				"messages": []map[string]any{
					{
						"id": 1, "sender_type": "member", "sender_name": "Mac1", "sender_handle": "mac1",
						"text": "done", "status": "done", "duration_ms": 8700, "trigger_id": 9,
						"mentions": []string{"dev"}, "hop": 2, "work_action": "member_assign",
						"dispatch_mode": "assign_review",
						"context":       map[string]any{"used": 1200, "size": 8000, "managed": true, "proxy_input": 1300, "proxy_output": 50, "compact": "compacted", "after_used": 300, "after_size": 8000, "builtin_health": "observe", "builtin_reason": "unsupported_request", "proxy_usage": "measured", "folded_items": 2, "saved_tokens": 42, "storage_bytes": 1024, "secret": "drop-me"},
						"tools": []any{
							map[string]any{"name": "bash", "kind": "execute", "status": "completed", "detail": "run", "command": "cd /tmp && ls -la", "output": out, "phase_idx": 1, "phase": "check", "started_ms": 10, "ended_ms": 20, "saved_tokens": 12, "call_id": "drop-me"},
							"malformed-tool",
						},
						"images": []any{
							map[string]any{"mime_type": "image/png", "data": "aGk="},
							map[string]any{"mime_type": "text/plain", "data": "aGk="},
							"malformed-image",
						},
					},
					{"id": 2, "sender_type": "member", "text": "bad", "status": "done", "context": "not-object", "tools": []any{"nope"}},
				},
				"older": false,
			}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
	})
	backend := NewIPCBackend(fake.socket, time.Second)
	ctx := context.Background()
	chs, err := backend.ListChannels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m := chs[0].Members[0]
	if m.Model != "deepseek-official / deepseek-v4.1-flash" || strings.ContainsAny(m.Model, "\"[]\\") {
		t.Fatalf("model = %q", m.Model)
	}
	if chs[0].Topics[0].Kind != "feature" || chs[0].Topics[0].Status != "open" {
		t.Fatalf("topic = %+v", chs[0].Topics[0])
	}
	page, err := backend.PageMessages(ctx, "t1", 0, PageLimit)
	if err != nil {
		t.Fatal(err)
	}
	msg := page.Messages[0]
	if msg.DurationMs != 8700 || msg.TriggerID != 9 || msg.Hop != 2 || msg.WorkAction != "member_assign" || msg.DispatchMode != "assign_review" {
		t.Fatalf("metadata = %+v", msg)
	}
	if len(msg.Mentions) != 1 || msg.Mentions[0] != "dev" || len(msg.Images) != 1 || msg.Images[0].MimeType != "image/png" {
		t.Fatalf("mentions/images = %+v %+v", msg.Mentions, msg.Images)
	}
	if len(msg.Tools) != 1 || msg.Tools[0].Name != "bash" || msg.Tools[0].Command != "cd /tmp && ls -la" || !strings.HasSuffix(msg.Tools[0].Output, "z") || len(msg.Tools[0].Output) > (8<<10)+8 {
		t.Fatalf("tools = %+v", msg.Tools)
	}
	if len(msg.ToolNames) != 1 || msg.ToolNames[0] != "bash" {
		t.Fatalf("tool names = %+v", msg.ToolNames)
	}
	if msg.Context == nil || msg.Context.Size != 8000 || msg.Context.Used != 1200 || msg.Context.Compact != "compacted" || msg.Context.ProxyInput != 1300 || msg.Context.BuiltinHealth != "observe" || msg.Context.BuiltinReason != "unsupported_request" || msg.Context.ProxyUsage != "measured" || msg.Context.FoldedItems != 2 || msg.Context.SavedTokens != 42 || msg.Context.StorageBytes != 1024 {
		t.Fatalf("context = %+v", msg.Context)
	}
	if len(page.Messages[1].Tools) != 0 || page.Messages[1].Context != nil {
		t.Fatalf("malformed metadata was not dropped: %+v", page.Messages[1])
	}
}

func TestSanitizeToolsKeepsNewestWindowAndTotal(t *testing.T) {
	rawTools := func(start, count int) []json.RawMessage {
		out := make([]json.RawMessage, 0, count)
		for i := start; i < start+count; i++ {
			row, _ := json.Marshal(map[string]any{"name": fmt.Sprintf("t%d", i), "status": "completed"})
			out = append(out, row)
		}
		return out
	}
	tools, names, total := sanitizeTools(rawTools(0, 20), 0)
	if len(tools) != 20 || total != 20 || names[0] != "t0" || names[19] != "t19" {
		t.Fatalf("legacy 20: len=%d total=%d names=%v", len(tools), total, names)
	}
	tools, names, total = sanitizeTools(rawTools(1, 20), 21)
	if len(tools) != 20 || total != 21 || names[0] != "t1" || names[19] != "t20" {
		t.Fatalf("21: len=%d total=%d names=%v", len(tools), total, names)
	}
	tools, names, total = sanitizeTools(rawTools(280, 20), 300)
	if len(tools) != 20 || total != 300 || names[0] != "t280" || names[19] != "t299" {
		t.Fatalf("300: len=%d total=%d names=%v", len(tools), total, names)
	}
	oversized := append([]json.RawMessage{json.RawMessage(`{"name":"   "}`), json.RawMessage(`"bad"`)}, rawTools(0, 25)...)
	tools, _, total = sanitizeTools(oversized, 0)
	if total != 25 || len(tools) != 20 || tools[0].Name != "t5" || tools[19].Name != "t24" {
		t.Fatalf("invalid names: len=%d total=%d first=%+v", len(tools), total, tools[0])
	}
	if tools, _, total := sanitizeTools(nil, 0); len(tools) != 0 || total != 0 {
		t.Fatalf("empty: %v %d", tools, total)
	}
}

func TestIPCBackendPageMessageTools(t *testing.T) {
	var params map[string]any
	fake := newFakeIPC(t, func(method string, raw json.RawMessage) (any, error) {
		if method != protocol.MethodChannelsMessageTools {
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
		if err := json.Unmarshal(raw, &params); err != nil {
			t.Fatal(err)
		}
		rows := make([]map[string]any, 0, 20)
		for i := 260; i < 280; i++ {
			rows = append(rows, map[string]any{"name": fmt.Sprintf("t%d", i), "status": "completed", "call_id": "drop-me"})
		}
		rows = append(rows, map[string]any{"name": "  "})
		return map[string]any{"tools": rows, "total": 300, "start": 260, "older": true}, nil
	})
	backend := NewIPCBackend(fake.socket, time.Second)
	page, err := backend.PageMessageTools(context.Background(), "t1", 42, 280)
	if err != nil {
		t.Fatal(err)
	}
	if params["topic_id"] != "t1" || params["message_id"] != float64(42) || params["before"] != float64(280) || params["limit"] != float64(20) {
		t.Fatalf("params = %#v", params)
	}
	if page.Total != 300 || page.Start != 260 || !page.HasMore || len(page.Tools) != 20 || page.Tools[0].Name != "t260" || page.Tools[19].Name != "t279" {
		t.Fatalf("page = total %d start %d more %v tools %d", page.Total, page.Start, page.HasMore, len(page.Tools))
	}
	if _, err := backend.PageMessageTools(context.Background(), "t1", 42, 0); err != nil {
		t.Fatal(err)
	}
	calls := fake.Calls()
	last := calls[len(calls)-1]
	if keys := paramKeys(last); keys["before"] || len(keys) != 3 {
		t.Fatalf("before should be omitted at start: %#v", last.Params)
	}
}

func TestMobileProgressProjectionOnlyForActiveMember(t *testing.T) {
	for _, tc := range []struct{ status, kind, body, progress, want string }{
		{"streaming", "member", "", "下一步执行说明", "下一步执行说明"},
		{"streaming", "member", "更新输出", "旧说明", ""},
		{"done", "member", "结果", "旧说明", ""},
		{"streaming", "user", "", "伪造说明", ""},
	} {
		got := sanitizeMessage(wireMessage{Status: tc.status, SenderType: tc.kind, Text: tc.body, ProgressText: tc.progress})
		if got.ProgressText != tc.want || got.Text != tc.body {
			t.Fatalf("%+v", got)
		}
	}
}

func TestMobileReceiptsProjectionFiltersAndBoundsCriticalRows(t *testing.T) {
	raw := []json.RawMessage{json.RawMessage(`{"name":"approval","kind":"channel_permission","status":"allowed","output":"已允许"}`), json.RawMessage(`{"name":"not a receipt","kind":"execute","output":"raw log"}`)}
	got := sanitizeMessage(wireMessage{SenderType: "member", Status: "done", Text: "final", InputReceipts: raw, InputReceiptCount: 3, ToolIssueCount: 2})
	if len(got.InputReceipts) != 1 || got.InputReceipts[0].Output != "已允许" || got.InputReceiptCount != 3 || got.ToolIssueCount != 2 || got.Text != "final" {
		t.Fatalf("%+v", got)
	}
}
