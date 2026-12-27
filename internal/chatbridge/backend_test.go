package chatbridge

import (
	"context"
	"encoding/json"
	"errors"
	"math"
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

	if err := backend.SendMessage(ctx, "g1", "t1", "@dev hello"); err != nil {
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
	if err := backend.SendMessage(ctx, "g1", "t1", "hello"); !errors.Is(err, ErrUpstream) {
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
