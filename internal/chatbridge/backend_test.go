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
						{
							"id": "t1", "channel_id": "g1", "title": "Topic", "status": "resolved", "is_main": true, "parent_msg_id": 0,
							"done_means": "done when tests pass", "verify_command": "go test ./...",
							"verify":             map[string]any{"state": "pass", "command": "go test ./...", "at": "2026-01-02T03:04:05Z", "output": "secret verify output", "remote": "/secret", "exit_code": 1, "workdir": "/secret/work"},
							"work_dir_overrides": map[string]string{"dev": "/secret"},
						},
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
				"topics": []map[string]any{{
					"id": "t1", "channel_id": "g1", "title": "Topic",
					"verify": map[string]any{"state": "fail", "command": "make check", "output": "secret verify output"},
				}},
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
				"done_means":         "done when shipped",
				"verify_command":     "go vet ./...",
				"verify":             map[string]any{"state": "running", "output": "secret-verify", "remote": "/secret"},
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
						"created_at":    "2026-01-02T03:04:05Z",
						"duration_ms":   1200,
						"context":       "secret-context",
						"tools": []map[string]any{
							{"name": "run_tests", "kind": "shell", "status": "done", "started_ms": 100, "ended_ms": 900,
								"detail": "secret-detail", "command": "secret-command", "output": "secret-tool", "call_id": "secret-call", "phase": "secret-phase", "saved_tokens": 99},
						},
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
	if len(g.Members) != 2 || g.Members[0] != (MemberInfo{Handle: "dev", Name: "Dev"}) || g.Members[1] != (MemberInfo{Handle: "qa", Name: "qa"}) {
		t.Fatalf("members = %+v", g.Members)
	}
	if len(g.Topics) != 1 {
		t.Fatalf("topics = %+v", g.Topics)
	}
	tp := g.Topics[0]
	if tp.ID != "t1" || tp.Title != "Topic" || tp.Status != "resolved" || !tp.IsMain || tp.DoneMeans != "done when tests pass" {
		t.Fatalf("topic = %+v", tp)
	}
	if tp.Verify == nil || tp.Verify.State != "pass" || tp.Verify.Command != "go test ./..." || tp.Verify.At != "2026-01-02T03:04:05Z" {
		t.Fatalf("topic verify = %+v", tp.Verify)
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
	if topic.ID != "t9" || topic.Title != "New topic" || topic.DoneMeans != "done when shipped" {
		t.Fatalf("topic = %+v", topic)
	}
	if topic.Verify == nil || topic.Verify.State != "running" || topic.Verify.Command != "go vet ./..." {
		t.Fatalf("topic verify = %+v", topic.Verify)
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
	if m0.ID != 10 || m0.Sender != "你" || m0.SenderHandle != "u1" || m0.Kind != "user" || m0.Text != "hello" || m0.Status != "done" ||
		m0.CreatedAt != "2026-01-02T03:04:05Z" || m0.DurationMs != 1200 {
		t.Fatalf("message 0 = %+v", m0)
	}
	if len(m0.Tools) != 1 || m0.Tools[0] != (Tool{Name: "run_tests", Kind: "shell", Status: "done", DurationMs: 800}) {
		t.Fatalf("message 0 tools = %+v", m0.Tools)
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
	if len(paramKeys(pageCall)) != 4 {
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

func TestIPCBackendProfilesAndCreateDM(t *testing.T) {
	fake := newFakeIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsList:
			return []map[string]any{
				{"id": "g1", "kind": "group", "name": "Team", "topics": []map[string]any{{"id": "t1", "title": "T"}}},
				{"id": "d1", "kind": "dm", "dm_profile_id": "p1", "name": "User", "members": []map[string]any{{"handle": "u1", "display_name": "User"}}, "topics": []map[string]any{{"id": "td1", "title": "DM"}}},
			}, nil
		case protocol.MethodChannelsProfilesList:
			return []map[string]any{
				{"id": "p1", "handle": "u1", "name": "User", "work_dir": "/secret/u1", "persona": "secret persona", "auto_approve": true},
				{"id": "p2", "handle": "@Dev", "name": "Dev", "agent_kind": "codex", "model": "m1", "work_dir": "/secret/dev", "skills": []string{"s1"}, "billion_context": true},
				{"id": "p3", "handle": "dev", "name": "Duplicate"},
				{"id": "p4", "name": "NoHandle"},
			}, nil
		case protocol.MethodChannelsCreate:
			var p struct {
				Kind          string            `json:"kind"`
				DMProfileID   string            `json:"dm_profile_id"`
				Name          string            `json:"name"`
				Collaboration map[string]string `json:"collaboration"`
				Members       []map[string]any  `json:"members"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			return map[string]any{
				"id": "d2", "kind": p.Kind, "dm_profile_id": p.DMProfileID, "name": p.Name,
				"secret":  "secret-upstream-field",
				"members": p.Members,
				"topics":  []map[string]any{{"id": "td2", "title": "DM"}},
			}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "method %s", method)
		}
	})
	backend := NewIPCBackend(fake.socket, 2*time.Second)
	ctx := context.Background()

	profiles, err := backend.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	if len(profiles) != 3 {
		t.Fatalf("profiles = %+v", profiles)
	}
	want := []MemberInfo{{Handle: "u1", Name: "User"}, {Handle: "Dev", Name: "Dev"}, {Handle: "NoHandle", Name: "NoHandle"}}
	for i, w := range want {
		if profiles[i] != w {
			t.Fatalf("profiles[%d] = %+v, want %+v", i, profiles[i], w)
		}
	}
	raw, _ := json.Marshal(profiles)
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("profiles leaked secrets: %s", raw)
	}
	if fake.Count(protocol.MethodChannelsProfilesList) != 1 {
		t.Fatalf("profiles.list calls = %d", fake.Count(protocol.MethodChannelsProfilesList))
	}

	reused, err := backend.CreateDM(ctx, "@u1")
	if err != nil {
		t.Fatalf("CreateDM existing: %v", err)
	}
	if reused.ID != "d1" || reused.Kind != "dm" || len(reused.Members) != 1 || reused.Members[0].Handle != "u1" {
		t.Fatalf("reused = %+v", reused)
	}
	if fake.Count(protocol.MethodChannelsCreate) != 0 {
		t.Fatalf("existing DM must not call channels.create")
	}

	created, err := backend.CreateDM(ctx, "dev")
	if err != nil {
		t.Fatalf("CreateDM new: %v", err)
	}
	if created.ID != "d2" || created.Kind != "dm" || created.Name != "Dev" || len(created.Members) != 1 || created.Members[0].Handle != "Dev" {
		t.Fatalf("created = %+v", created)
	}
	raw, _ = json.Marshal(created)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "/secret") {
		t.Fatalf("created DM leaked secrets: %s", raw)
	}
	var createCall recordedIPCCall
	for _, c := range fake.Calls() {
		if c.Method == protocol.MethodChannelsCreate {
			createCall = c
		}
	}
	if fake.Count(protocol.MethodChannelsCreate) != 1 {
		t.Fatalf("channels.create calls = %d", fake.Count(protocol.MethodChannelsCreate))
	}
	var params struct {
		Kind          string            `json:"kind"`
		DMProfileID   string            `json:"dm_profile_id"`
		Name          string            `json:"name"`
		Collaboration map[string]string `json:"collaboration"`
		Members       []map[string]any  `json:"members"`
	}
	rawParams, _ := json.Marshal(createCall.Params)
	if err := json.Unmarshal(rawParams, &params); err != nil {
		t.Fatal(err)
	}
	if params.Kind != "dm" || params.DMProfileID != "p2" || params.Name != "Dev" || params.Collaboration["mode"] != "direct" {
		t.Fatalf("create params = %+v", params)
	}
	if len(params.Members) != 1 {
		t.Fatalf("create members = %+v", params.Members)
	}
	m := params.Members[0]
	if m["handle"] != "Dev" || m["display_name"] != "Dev" || m["agent_kind"] != "codex" || m["work_dir"] != "/secret/dev" || m["profile_id"] != "p2" || m["enabled"] != true {
		t.Fatalf("create member = %+v", m)
	}
	if _, ok := m["name"]; ok {
		t.Fatalf("member must send display_name, not name: %+v", m)
	}

	before := fake.Count(protocol.MethodChannelsCreate)
	if _, err := backend.CreateDM(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing profile err = %v", err)
	}
	if _, err := backend.CreateDM(ctx, "  "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty handle err = %v", err)
	}
	if fake.Count(protocol.MethodChannelsCreate) != before {
		t.Fatalf("failed CreateDM reached channels.create")
	}
}

func TestSanitizeTopicAndMessageWhitelist(t *testing.T) {
	raw := `{
		"id":"t1","title":" Topic \n title ","status":"weird","done_means":"  line1\nline2  ",
		"verify_command":"  go test ./...  ",
		"verify":{"state":"PASS","output":"secret-output","remote":"secret-remote","exit_code":7,"workdir":"/secret"},
		"work_dir_overrides":{"dev":"/secret"}
	}`
	var wt wireTopic
	if err := json.Unmarshal([]byte(raw), &wt); err != nil {
		t.Fatal(err)
	}
	tp := sanitizeTopic(wt)
	if tp.Title != "Topic title" || tp.Status != "" || tp.DoneMeans != "line1\nline2" {
		t.Fatalf("topic = %+v", tp)
	}
	if tp.Verify == nil || tp.Verify.State != "pass" || tp.Verify.Command != "go test ./..." || tp.Verify.At != "" {
		t.Fatalf("verify = %+v", tp.Verify)
	}

	wt.Verify = wireVerify{State: "bogus", At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))}
	tp = sanitizeTopic(wt)
	if tp.Verify == nil || tp.Verify.State != "" || tp.Verify.Command != "go test ./..." || tp.Verify.At != "2026-01-02T02:04:05Z" {
		t.Fatalf("fallback verify = %+v", tp.Verify)
	}
	wt.Verify = wireVerify{}
	wt.VerifyCommand = ""
	if tp = sanitizeTopic(wt); tp.Verify != nil {
		t.Fatalf("empty verify should be nil: %+v", tp.Verify)
	}

	tools := make([]wireTool, 0, 25)
	for i := 0; i < 23; i++ {
		tools = append(tools, wireTool{Name: fmt.Sprintf("tool_%d", i), Kind: "shell", Status: "done", StartedMs: 100, EndedMs: 350})
	}
	tools = append(tools, wireTool{Name: "  \n  "}, wireTool{Name: "bad_time", StartedMs: 500, EndedMs: 100})
	mraw, err := json.Marshal(map[string]any{
		"id": 7, "sender_type": "member", "sender_name": "Dev", "sender_handle": "  dev\nhandle  ",
		"text": "hi", "status": "done", "created_at": "2026-01-02T03:04:05+01:00", "duration_ms": -5,
		"tools":  tools,
		"secret": "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	// wireTool decodes only whitelisted keys; inject sensitive fields too.
	var wm wireMessage
	if err := json.Unmarshal(mraw, &wm); err != nil {
		t.Fatal(err)
	}
	msg := sanitizeMessage(wm)
	if msg.SenderHandle != "dev handle" || msg.CreatedAt != "2026-01-02T02:04:05Z" || msg.DurationMs != 0 {
		t.Fatalf("message = %+v", msg)
	}
	if len(msg.Tools) != maxPublicTools {
		t.Fatalf("tools = %d, want %d", len(msg.Tools), maxPublicTools)
	}
	if msg.Tools[0] != (Tool{Name: "tool_0", Kind: "shell", Status: "done", DurationMs: 250}) {
		t.Fatalf("tool 0 = %+v", msg.Tools[0])
	}

	pub, err := json.Marshal(publicTopic(TopicInfo{ID: "t1", Title: "T"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pub), "verify") || strings.Contains(string(pub), "tools") {
		t.Fatalf("optional fields should be omitted: %s", pub)
	}
	pubMsg, err := json.Marshal(publicMessage(MessageInfo{ID: 1, Sender: "Dev", Kind: "member", Text: "hi", Status: "done"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pubMsg), "tools") || strings.Contains(string(pubMsg), "created_at") {
		t.Fatalf("optional message fields should be omitted: %s", pubMsg)
	}
}
