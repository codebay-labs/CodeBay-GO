package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(v any) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(encode(v))))}
}

func fixture(t *testing.T) (*Service, channels.Channel) {
	t.Helper()
	dir := t.TempDir()
	store, e := channels.Open(filepath.Join(dir, "channels"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	ch, e := store.CreateChannel(channels.Channel{Name: "研发", ProjectKey: "p", Topics: []channels.Topic{{Title: "A"}, {Title: "B"}}})
	if e != nil {
		t.Fatal(e)
	}
	s, e := Open(filepath.Join(dir, "fs"), store, channels.NewHub(store, nil, nil), nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	s.mu.Lock()
	t.Cleanup(s.mu.Unlock)
	s.api = newAPI("cli_app", "test")
	s.api.bot = "bot"
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected HTTP request %s", r.URL.Path)
	})
	s.cfg.App = "cli_app"
	s.cfg.Bindings[ch.ID] = &binding{Chat: "chat", Owner: "admin", Tenant: "tenant", Editors: "dev", options: options{Enabled: true, Auto: true, Notify: true, Reply: true, Control: true}}
	s.refreshAllowed()
	return s, ch
}
func msg(t *testing.T, who, text, root string) envelope {
	t.Helper()
	data := obj{"header": obj{"app_id": "cli_app", "event_id": "id", "event_type": "im.message.receive_v1", "tenant_key": "tenant"}, "event": obj{
		"sender":  obj{"sender_type": "user", "sender_id": obj{"open_id": who}},
		"message": obj{"message_type": "text", "message_id": "msg", "chat_id": "chat", "chat_type": "topic_group", "root_id": root, "content": string(encode(obj{"text": "@_user_1 " + text})), "mentions": []obj{{"key": "@_user_1", "id": obj{"open_id": "bot"}}}},
	}}
	var v envelope
	if e := json.Unmarshal(encode(data), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestFeishuThreadIsolationAndPairing(t *testing.T) {
	s, ch := fixture(t)
	a, b := ch.Topics[0].ID, ch.Topics[1].ID
	s.cfg.Links[a] = &link{Channel: ch.ID, Root: "ra", Thread: "ta"}
	s.cfg.Links[b] = &link{Channel: ch.ID, Root: "rb", Thread: "tb"}
	v := msg(t, "dev", "hello", "rb")
	v.Event.Message.Thread = "ta"
	if e := s.handle(v); e != nil {
		t.Fatal(e)
	}
	v.Event.Message.Thread = "tb"
	if e := s.handle(v); e != nil {
		t.Fatal(e)
	}
	if e := s.handle(msg(t, "visitor", "no", "ra")); e != nil {
		t.Fatal(e)
	}
	first, _ := s.store.ListTopicMessages(a, 0)
	second, _ := s.store.ListTopicMessages(b, 0)
	if len(first) != 0 || len(second) == 0 || second[0].Text != "hello" || second[0].SenderID != "dev" || second[0].Source != "feishu" {
		t.Fatalf("first=%v second=%v", first, second)
	}
	if e := s.handle(msg(t, "dev", "/stop", "rb")); e == nil {
		t.Fatal("editor controlled task")
	}
	if e := s.handle(msg(t, "dev", "/new "+ch.ID+" test", "")); e != nil {
		t.Fatal(e)
	}
	topics, _ := s.store.ListTopics(ch.ID)
	if len(topics) != 3 {
		t.Fatal(topics)
	}
	_, e := s.execute(s.ctx, command{Op: "pair", CID: ch.ID})
	if e != nil {
		t.Fatal(e)
	}
	code := s.pending.Code
	if e = s.handle(msg(t, "owner", "/bind "+code, "")); e != nil {
		t.Fatal(e)
	}
	s.handle(msg(t, "other", "/bind "+code, ""))
	if s.pending.Owner != "owner" {
		t.Fatal("pairing replay")
	}
	if _, e = s.execute(s.ctx, command{Op: "confirm", CID: ch.ID, Chat: "chat", Owner: "other"}); e == nil {
		t.Fatal("owner mismatch")
	}
	if _, e = s.execute(s.ctx, command{Op: "confirm", CID: ch.ID, Chat: "chat", Owner: "owner"}); e == nil {
		t.Fatal("overwrote existing group")
	}
	if e = s.unbindGroup(ch.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.execute(s.ctx, command{Op: "confirm", CID: ch.ID, Chat: "chat", Owner: "owner"}); e != nil {
		t.Fatal(e)
	}
	if len(s.cfg.Links) != 0 || s.cfg.Bindings[ch.ID].Owner != "owner" {
		t.Fatal("rebind retained previous links")
	}
}
func TestFeishuOutboundRetry(t *testing.T) {
	s, ch := fixture(t)
	top := ch.Topics[0]
	binding := s.cfg.Bindings[ch.ID]
	var roots, replies, updates int
	var first string
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			return response(obj{"tenant_access_token": "access", "expire": 7200}), nil
		}
		if r.Header.Get("Authorization") != "Bearer access" {
			t.Fatal("token")
		}
		var body obj
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Fatal(e)
		}
		switch {
		case r.Method == "PATCH":
			updates++
			return response(obj{"code": 0}), nil
		case strings.HasSuffix(r.URL.Path, "/root/reply"):
			replies++
			if body["reply_in_thread"] != true {
				t.Fatal("escaped thread")
			}
			if replies == 1 {
				first = body["uuid"].(string)
				return response(obj{"code": 999}), nil
			}
			if first != body["uuid"] {
				t.Fatal("retry UUID changed")
			}
			return response(obj{"data": obj{"message_id": "reply", "thread_id": "thread"}}), nil
		default:
			roots++
			return response(obj{"data": obj{"message_id": "root"}}), nil
		}
	})
	_, e := s.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, Text: "done", Status: channels.MessageDone, CreatedAt: time.Now()})
	if e != nil {
		t.Fatal(e)
	}
	if s.syncTopic(ch, top, binding) == nil {
		t.Fatal("expected failed send")
	}
	for i := 0; i < 2; i++ {
		if e = s.syncTopic(ch, top, binding); e != nil {
			t.Fatal(e)
		}
	}
	if roots != 1 || replies != 2 || updates != 1 || s.cfg.Links[top.ID].Thread != "thread" {
		t.Fatal(roots, replies, updates)
	}
}
func TestFeishuFormAndApproval(t *testing.T) {
	raw := []byte(`{"properties":{"branch":{"type":"string"},"deploy":{"type":"boolean"},"targets":{"type":"array","items":{"enum":["dev","prod"]}}},"required":["branch","targets"]}`)
	if form("k", raw) == nil {
		t.Fatal("missing form")
	}
	out, e := answers(raw, obj{"f0": "main", "f1": "1", "f2": []any{"1", "0"}})
	if e != nil || out["deploy"] != false || out["branch"] != "main" || out["targets"].([]string)[0] != "prod" {
		t.Fatal(out, e)
	}
	if _, e = answers(raw, obj{"f0": "main", "f2": []any{"100"}}); e == nil {
		t.Fatal("invalid enum")
	}
	req := &acp.PermissionRequest{Options: []acp.PermissionOption{{Kind: "allow_always"}, {Kind: "allow_once"}, {Kind: "reject_once"}}, ToolCall: acp.ToolCall{Title: "shell", RawInput: json.RawMessage(`{"token":"sensitive"}`)}}
	card := string(encode(prompt("k", "test", acpservice.PendingInput{Permission: req})))
	if strings.Contains(card, "sensitive") || strings.Contains(card, "allow_") || !strings.Contains(card, "reject_once") {
		t.Fatal(card)
	}
}
func TestFeishuInboxDedup(t *testing.T) {
	s, ch := fixture(t)
	tid := ch.Topics[0].ID
	s.cfg.Links[tid] = &link{Channel: ch.ID, Root: "root"}
	v := msg(t, "admin", "once", "root")
	for i := 0; i < 2; i++ {
		v.Header.ID = fmt.Sprint(i)
		if e := s.enqueue(s.cfg.App, encode(v)); e != nil {
			t.Fatal(e)
		}
		s.drain()
	}
	list, e := s.store.ListTopicMessages(tid, 0)
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	for _, m := range list {
		if m.Source == "feishu" {
			count++
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	if _, e = s.execute(context.Background(), command{Op: "view"}); e != nil {
		t.Fatal(e)
	}
}

type fakeDriver struct{ started chan channels.TurnRequest }

func (d fakeDriver) SendTurn(_ context.Context, r channels.TurnRequest) error {
	d.started <- r
	return nil
}
func (d fakeDriver) CancelMember(string, string, string) {}
func (d fakeDriver) CloseMember(string, string, string)  {}

type fakeInputs struct {
	p        acpservice.PendingInput
	approved acpservice.ApproveParams
	answered acpservice.ElicitParams
}

func (f *fakeInputs) PendingInputs(id string) []acpservice.PendingInput {
	if id == f.p.ID {
		return []acpservice.PendingInput{f.p}
	}
	return nil
}
func (f *fakeInputs) Approve(_ context.Context, v json.RawMessage) (any, error) {
	return nil, json.Unmarshal(v, &f.approved)
}
func (f *fakeInputs) Elicit(_ context.Context, v json.RawMessage) (any, error) {
	return nil, json.Unmarshal(v, &f.answered)
}

func TestFeishuLiveAttemptActions(t *testing.T) {
	s, ch := fixture(t)
	drv := fakeDriver{make(chan channels.TurnRequest, 2)}
	s.hub = channels.NewHub(s.store, drv, nil)
	m, e := s.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	ch.Members = []channels.Member{m}
	top := ch.Topics[0]
	l := &link{Channel: ch.ID, Epoch: "1", Root: "root"}
	s.cfg.Links[top.ID] = l
	b := s.cfg.Bindings[ch.ID]
	b.Approve = true
	b.Ask = true
	if e = s.handle(msg(t, "admin", "@dev test", "root")); e != nil {
		t.Fatal(e)
	}
	var turn channels.TurnRequest
	select {
	case turn = <-drv.started:
	case <-time.After(2 * time.Second):
		t.Fatal("no assignment")
	}
	f := &fakeInputs{p: acpservice.PendingInput{ID: turn.SessionKey, RequestID: 10, Attempt: turn.Attempt, Expires: time.Now().Add(time.Minute), Permission: &acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "echo", RawInput: json.RawMessage(`{"cmd":"echo ok"}`)}, Options: []acp.PermissionOption{{OptionID: "x", Kind: "allow_once"}}}}}
	s.agents = f
	s.api.expires = time.Now().Add(time.Hour)
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		return response(obj{"data": obj{"message_id": "card"}}), nil
	})
	fire := func(who, op string) error {
		var v envelope
		raw := obj{"header": obj{"app_id": "cli_app", "event_type": "card.action.trigger", "tenant_key": "tenant"}, "event": obj{"operator": obj{"open_id": who}, "context": obj{"open_chat_id": "chat", "open_message_id": "card"}, "action": obj{"value": obj{"op": op, "key": s.inputKey(l, f.p)}, "form_value": obj{"f0": "main"}}}}
		if err := json.Unmarshal(encode(raw), &v); err != nil {
			t.Fatal(err)
		}
		return s.handle(v)
	}
	if e = s.syncInputs(ch, top, b, l, b.options); e != nil {
		t.Fatal(e)
	}
	if fire("dev", "allow_once") == nil || fire("admin", "allow_always") == nil {
		t.Fatal("invalid approval")
	}
	if e = fire("admin", "allow_once"); e != nil || f.approved.OptionID != "x" || f.approved.RequestID != 10 {
		t.Fatal(e, f.approved)
	}
	if fire("admin", "allow_once") == nil {
		t.Fatal("duplicate approval")
	}
	f.p.RequestID++
	f.p.Permission = nil
	f.p.Question = &acp.ElicitationRequest{Message: "branch?", RequestedSchema: json.RawMessage(`{"properties":{"branch":{"type":"string"}}}`)}
	if e = s.syncInputs(ch, top, b, l, b.options); e != nil {
		t.Fatal(e)
	}
	if e = fire("admin", "answer"); e != nil || f.answered.Content["branch"] != "main" {
		t.Fatal(e, f.answered)
	}
	f.p.RequestID++
	if e = s.syncInputs(ch, top, b, l, b.options); e != nil {
		t.Fatal(e)
	}
	if e = s.handle(msg(t, "admin", "/stop", "root")); e != nil {
		t.Fatal(e)
	}
	if fire("admin", "answer") == nil {
		t.Fatal("accepted after cancel")
	}
}

func TestFeishuRemoteMemberApproval(t *testing.T) {
	s, ch := fixture(t)
	drv := fakeDriver{make(chan channels.TurnRequest, 2)}
	s.hub = channels.NewHub(s.store, drv, nil)
	m, e := s.store.AddMember(channels.Member{
		ChannelID: ch.ID,
		Handle:    "linux",
		AgentKind: "codex",
		Remote:    "devbox",
		WorkDir:   "/srv/app",
		Enabled:   true,
	})
	if e != nil {
		t.Fatal(e)
	}
	ch.Members = []channels.Member{m}
	top := ch.Topics[0]
	l := &link{Channel: ch.ID, Epoch: "1", Root: "root"}
	s.cfg.Links[top.ID] = l
	b := s.cfg.Bindings[ch.ID]
	b.Approve = true
	if e = s.handle(msg(t, "admin", "@linux test", "root")); e != nil {
		t.Fatal(e)
	}
	var turn channels.TurnRequest
	select {
	case turn = <-drv.started:
	case <-time.After(2 * time.Second):
		t.Fatal("no remote assignment")
	}
	f := &fakeInputs{p: acpservice.PendingInput{
		ID:        turn.SessionKey,
		RequestID: 77,
		Attempt:   turn.Attempt,
		Expires:   time.Now().Add(time.Minute),
		Permission: &acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: "echo remote", RawInput: json.RawMessage(`{"cmd":"echo remote"}`)},
			Options:  []acp.PermissionOption{{OptionID: "allow_remote", Kind: "allow_once"}},
		},
	}}
	s.agents = f
	s.api.expires = time.Now().Add(time.Hour)
	sent := 0
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		sent++
		return response(obj{"data": obj{"message_id": "remote-card"}}), nil
	})
	if e = s.syncInputs(ch, top, b, l, b.options); e != nil {
		t.Fatal(e)
	}
	if sent == 0 {
		t.Fatal("expected Feishu approval card for remote member")
	}
	var v envelope
	raw := obj{
		"header": obj{"app_id": "cli_app", "event_type": "card.action.trigger", "tenant_key": "tenant"},
		"event": obj{
			"operator": obj{"open_id": "admin"},
			"context":  obj{"open_chat_id": "chat", "open_message_id": "remote-card"},
			"action":   obj{"value": obj{"op": "allow_once", "key": s.inputKey(l, f.p)}},
		},
	}
	if err := json.Unmarshal(encode(raw), &v); err != nil {
		t.Fatal(err)
	}
	if e = s.handle(v); e != nil || f.approved.OptionID != "allow_remote" || f.approved.RequestID != 77 {
		t.Fatalf("remote approval failed: err=%v approved=%+v", e, f.approved)
	}
}

func TestFeishuAttachments(t *testing.T) {
	s, ch := fixture(t)
	tid := ch.Topics[0].ID
	l := &link{Channel: ch.ID, Root: "root"}
	s.cfg.Links[tid] = l
	b := s.cfg.Bindings[ch.ID]
	b.Files = true
	b.Free = true
	s.api.expires = time.Now().Add(time.Hour)
	downloads, uploads := 0, 0
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" {
			downloads++
			body := "hello"
			if r.URL.Query().Get("type") == "image" {
				body = "\x89PNG\r\n\x1a\n"
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		if strings.HasSuffix(r.URL.Path, "/files") {
			uploads++
			part, _, e := r.FormFile("file")
			if e != nil {
				t.Fatal(e)
			}
			part.Close()
			return response(obj{"data": obj{"file_key": "upload"}}), nil
		}
		return response(obj{"data": obj{"message_id": "sent"}}), nil
	})
	v := msg(t, "dev", "", "root")
	v.Event.Message.Kind = "file"
	v.Event.Message.Content = `{"file_key":"file","file_name":"test.txt"}`
	if e := s.handle(v); e != nil {
		t.Fatal(e)
	}
	files, e := s.store.Artifacts(tid, false)
	if e != nil || len(files) != 1 || files[0].Name != "test.txt" {
		t.Fatal(files, e)
	}
	v.Event.Message.Kind = "post"
	v.Event.Message.Content = `{"content":[[{"tag":"text","text":"read"},{"tag":"img","image_key":"img"}]]}`
	if e = s.handle(v); e != nil {
		t.Fatal(e)
	}
	if e = s.hub.PublishFile(tid, "local.txt", []byte("local")); e != nil {
		t.Fatal(e)
	}
	if e = s.syncTopic(ch, ch.Topics[0], b); e != nil {
		t.Fatal(e)
	}
	if downloads != 2 || uploads != 1 {
		t.Fatal("attachment echo or missing transfer", downloads, uploads)
	}
}

func TestFeishuPrivatePairing(t *testing.T) {
	for _, kind := range []string{"text", "post"} {
		t.Run(kind, func(t *testing.T) {
			s, ch := fixture(t)
			if err := s.unbindGroup(ch.ID); err != nil {
				t.Fatal(err)
			}
			s.refreshAllowed()
			run := func(op string) {
				t.Helper()
				if _, e := s.execute(s.ctx, command{Op: op, CID: ch.ID, Chat: "chat", Owner: "me"}); e != nil {
					t.Fatal(e)
				}
			}
			run("pair")
			code := s.pending.Code
			send := func(text, root, mode string) {
				t.Helper()
				v := msg(t, "me", text, root)
				m := &v.Event.Message
				m.ID = id()
				m.Mentions = nil
				m.ChatType = mode
				m.Kind = kind
				m.Content = string(encode(obj{"text": text}))
				if kind == "post" {
					m.Content = string(encode(obj{"content": [][]obj{{{"tag": "text", "text": text, "style": []string{"code"}}}}}))
				}
				if e := s.enqueue(s.cfg.App, encode(v)); e != nil {
					t.Fatal(e)
				}
				s.drain()
			}
			send("/bind "+code, "", "group")
			if s.pending.Issue != "mention" || s.pending.Owner != "" {
				t.Fatal("group accepted without mention")
			}
			send("/bind OLD", "", "p2p")
			if s.pending.Issue != "mismatch" || s.pending.Owner != "" {
				t.Fatal("invalid code accepted")
			}
			send("/bind "+code, "", "p2p")
			if s.pending.Owner != "me" || !s.pending.Private || s.pending.Code != "" || s.pending.Issue != "" || s.cfg.Bindings[ch.ID] != nil {
				t.Fatalf("pairing failed: %+v", s.pending)
			}
			run("confirm")
			captureCards(t, s)
			if s.cfg.Personal == nil || s.cfg.Bindings[ch.ID] != nil {
				t.Fatal("private binding missing")
			}
			a, b := ch.Topics[0].ID, ch.Topics[1].ID
			s.cfg.DirectLinks[a] = &link{Channel: ch.ID, Root: "ra"}
			s.cfg.DirectLinks[b] = &link{Channel: ch.ID, Root: "rb"}
			send("hello", "", "p2p")
			send("continue", "rb", "p2p")
			first, _ := s.store.ListTopicMessages(a, 0)
			second, _ := s.store.ListTopicMessages(b, 0)
			if len(first) != 0 || len(second) == 0 || second[0].Text != "continue" {
				t.Fatal(first, second)
			}
			send("/new "+ch.ID+" private task", "", "p2p")
			list, e := s.store.ListTopics(ch.ID)
			if e != nil || len(list) != 3 {
				t.Fatal(list, e)
			}
		})
	}
}

type recordedCard struct {
	method  string
	path    string
	rawJSON string
	title   string
	color   string
	body    string
	elems   []string
}

func captureCards(t *testing.T, s *Service) *[]recordedCard {
	t.Helper()
	var calls []recordedCard
	seq := 0
	s.api.expires = time.Now().Add(time.Hour)
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		var card struct {
			Header struct {
				Template string `json:"template"`
				Title    struct {
					Content string `json:"content"`
				} `json:"title"`
			} `json:"header"`
			Body struct {
				Elements []struct {
					Tag  string `json:"tag"`
					Text struct {
						Content string `json:"content"`
					} `json:"text"`
				} `json:"elements"`
			} `json:"body"`
		}
		_ = json.Unmarshal([]byte(req.Content), &card)
		var elems []string
		for _, el := range card.Body.Elements {
			if el.Tag == "div" {
				elems = append(elems, el.Text.Content)
			}
		}
		calls = append(calls, recordedCard{
			method:  r.Method,
			path:    r.URL.Path,
			rawJSON: req.Content,
			title:   card.Header.Title.Content,
			color:   card.Header.Template,
			body:    strings.Join(elems, "\n\n"),
			elems:   elems,
		})
		if r.Method == "PATCH" {
			return response(obj{"code": 0}), nil
		}
		seq++
		msgID := fmt.Sprintf("m%d", seq)
		if seq == 1 {
			msgID = "root"
		}
		return response(obj{"data": obj{"message_id": msgID, "thread_id": "thread"}}), nil
	})
	return &calls
}

func TestFeishuFinalAnswerWithMCPNoteAndLongText(t *testing.T) {
	s, ch := fixture(t)
	top := ch.Topics[0]
	b := s.cfg.Bindings[ch.ID]
	calls := captureCards(t, s)

	// Build an exact 1,887-rune formal answer and a 372-rune trailing MCP note.
	finalAnswer := strings.Repeat("正", 1000) + "\n\n" + strings.Repeat("文", 885)
	if n := len([]rune(finalAnswer)); n != 1887 {
		t.Fatalf("finalAnswer rune count = %d, want 1887", n)
	}
	mcpNote := strings.Repeat("工", 372)

	if _, err := s.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		SenderName: "你", Source: "codebay", Text: "看看当前修改了哪些代码",
		Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	placeholder, err := s.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: "m1", SenderName: "打杂的", Source: "codebay",
		Status: channels.MessageStreaming, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	mcpMsg, err := s.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: "m1", SenderName: "打杂的", Source: "channel_mcp",
		Text: mcpNote, Status: channels.MessageDone, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.syncTopic(ch, top, b); err != nil {
		t.Fatal(err)
	}
	for _, c := range *calls {
		if strings.HasSuffix(c.path, "/reply") {
			t.Fatalf("unexpected reply while turn streaming: %+v", c)
		}
	}

	placeholder.Text = finalAnswer
	placeholder.Status = channels.MessageDone
	if err := s.store.UpdateMessage(placeholder); err != nil {
		t.Fatal(err)
	}
	if err := s.syncTopic(ch, top, b); err != nil {
		t.Fatal(err)
	}

	var replies, patches []recordedCard
	for _, c := range *calls {
		if strings.HasSuffix(c.path, "/reply") {
			replies = append(replies, c)
		} else if c.method == "PATCH" {
			patches = append(patches, c)
		}
	}
	if len(replies) != 1 {
		t.Fatalf("got %d replies, want 1: %+v", len(replies), replies)
	}
	if !strings.Contains(replies[0].title, "本轮结果") || replies[0].color != "green" {
		t.Fatalf("unexpected reply header: %+v", replies[0])
	}
	if replies[0].body != finalAnswer || strings.Contains(replies[0].body, mcpNote) {
		t.Fatalf("reply body mismatch: len=%d, containsMCP=%v", len([]rune(replies[0].body)), strings.Contains(replies[0].body, mcpNote))
	}
	if len(patches) == 0 {
		t.Fatal("missing root patch")
	}
	lastPatch := patches[len(patches)-1]
	if lastPatch.color != "green" || !strings.Contains(lastPatch.elems[0], "本轮已结束") {
		t.Fatalf("unexpected root patch status: %+v", lastPatch)
	}
	if !strings.Contains(strings.Join(lastPatch.elems[1:], "\n\n"), finalAnswer) {
		t.Fatalf("root patch missing full final answer: len=%d", len([]rune(lastPatch.body)))
	}
	foundControl := false
	for _, tk := range s.cards {
		if tk.Topic == top.ID && tk.Operation == "control" {
			foundControl = true
			if tk.Version != mcpMsg.ID {
				t.Fatalf("control ticket version = %d, want latest message ID %d", tk.Version, mcpMsg.ID)
			}
		}
	}
	if !foundControl {
		t.Fatal("missing control ticket")
	}

	before := len(*calls)
	if err := s.syncTopic(ch, top, b); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != before {
		t.Fatalf("duplicate API calls on idempotent resync: %d -> %d", before, len(*calls))
	}
}

func TestFeishuLongOutputMultiCardPagination(t *testing.T) {
	s, ch := fixture(t)
	top := ch.Topics[0]
	b := s.cfg.Bindings[ch.ID]
	calls := captureCards(t, s)

	var parts []string
	for i := 1; i <= 20; i++ {
		parts = append(parts, fmt.Sprintf("段落-%02d: %s <tag>&test", i, strings.Repeat("字", 380)))
	}
	parts[15] += " token=supersecret123 sk-abcdefghijk"
	longText := strings.Join(parts, "\n\n")

	if _, err := s.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: "m1", SenderName: "开发主力", Source: "codebay",
		Text: longText, Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.syncTopic(ch, top, b); err != nil {
		t.Fatal(err)
	}

	var replies, patches []recordedCard
	for _, c := range *calls {
		if len(c.rawJSON) >= 30*1024 {
			t.Fatalf("card JSON reached %d bytes (>= 30 KiB)", len(c.rawJSON))
		}
		if strings.HasSuffix(c.path, "/reply") {
			replies = append(replies, c)
		} else if c.method == "PATCH" {
			patches = append(patches, c)
		}
	}
	if len(replies) < 2 {
		t.Fatalf("expected multi-card split, got %d replies", len(replies))
	}
	var combined strings.Builder
	for i, rep := range replies {
		wantSuffix := fmt.Sprintf("(%d/%d)", i+1, len(replies))
		if !strings.Contains(rep.title, wantSuffix) {
			t.Fatalf("reply %d title %q missing %q", i, rep.title, wantSuffix)
		}
		combined.WriteString(rep.body)
		combined.WriteString("\n\n")
	}
	allText := combined.String()
	if strings.Contains(allText, "supersecret123") || strings.Contains(allText, "sk-abcdefghijk") {
		t.Fatal("sensitive credentials leaked in paginated cards")
	}
	if !strings.Contains(allText, "••••") {
		t.Fatal("expected redacted marker")
	}
	for i := 1; i <= 20; i++ {
		marker := fmt.Sprintf("段落-%02d:", i)
		if !strings.Contains(allText, marker) {
			t.Fatalf("missing section %s in paginated cards", marker)
		}
	}
	if len(patches) == 0 || !strings.Contains(patches[len(patches)-1].body, "完整内容见话题回复") {
		t.Fatalf("expected truncation hint on root card, got %+v", patches)
	}
}

func TestFeishuParallelAndRelayFinalSelection(t *testing.T) {
	t.Run("parallel_out_of_order", func(t *testing.T) {
		s, ch := fixture(t)
		top := ch.Topics[0]
		b := s.cfg.Bindings[ch.ID]
		calls := captureCards(t, s)

		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
			Text: "并行任务", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		m1, _ := s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
			SenderID: "m1", SenderName: "成员A", Hop: 0, Status: channels.MessageStreaming, CreatedAt: time.Now(),
		})
		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
			SenderID: "m2", SenderName: "成员B", Hop: 0, Text: "B的结果", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		if err := s.syncTopic(ch, top, b); err != nil {
			t.Fatal(err)
		}
		for _, c := range *calls {
			if strings.HasSuffix(c.path, "/reply") {
				t.Fatalf("should wait for parallel member before sending: %+v", c)
			}
		}
		m1.Text = "A的结果"
		m1.Status = channels.MessageDone
		if err := s.store.UpdateMessage(m1); err != nil {
			t.Fatal(err)
		}
		if err := s.syncTopic(ch, top, b); err != nil {
			t.Fatal(err)
		}
		var bodies []string
		var lastPatch recordedCard
		for _, c := range *calls {
			if strings.HasSuffix(c.path, "/reply") {
				bodies = append(bodies, c.body)
			} else if c.method == "PATCH" {
				lastPatch = c
			}
		}
		if len(bodies) != 2 || bodies[0] != "A的结果" || bodies[1] != "B的结果" {
			t.Fatalf("unexpected parallel replies: %+v", bodies)
		}
		if !strings.Contains(lastPatch.body, "【成员A】\nA的结果") || !strings.Contains(lastPatch.body, "【成员B】\nB的结果") {
			t.Fatalf("unexpected parallel root card: %+v", lastPatch)
		}
	})

	t.Run("relay_hops", func(t *testing.T) {
		s, ch := fixture(t)
		top := ch.Topics[0]
		b := s.cfg.Bindings[ch.ID]
		calls := captureCards(t, s)

		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
			Text: "接力任务", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
			SenderID: "m1", SenderName: "成员A", Hop: 0, Text: "中间结论", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
			SenderID: "m2", SenderName: "成员B", Hop: 1, Text: "最终结论", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		if err := s.syncTopic(ch, top, b); err != nil {
			t.Fatal(err)
		}
		var bodies []string
		var lastPatch recordedCard
		for _, c := range *calls {
			if strings.HasSuffix(c.path, "/reply") {
				bodies = append(bodies, c.body)
			} else if c.method == "PATCH" {
				lastPatch = c
			}
		}
		if len(bodies) != 1 || bodies[0] != "最终结论" {
			t.Fatalf("expected only hop 1 reply, got %+v", bodies)
		}
		if !strings.Contains(lastPatch.elems[0], "成员B") || !strings.Contains(lastPatch.body, "最终结论") {
			t.Fatalf("unexpected relay root card: %+v", lastPatch)
		}
	})

	t.Run("channel_reply_fallback", func(t *testing.T) {
		seg := []channels.Message{
			{ID: 1, SenderType: channels.SenderMember, SenderID: "m1", SenderName: "成员A", Source: "codebay", Status: channels.MessageDone, Text: ""},
			{ID: 2, SenderType: channels.SenderMember, SenderID: "m1", SenderName: "成员A", Source: "channel_mcp", WorkAction: "workspace_add_evidence", Status: channels.MessageDone, Text: "工具证据"},
			{ID: 3, SenderType: channels.SenderMember, SenderID: "m1", SenderName: "成员A", Source: "channel_mcp", WorkAction: "channel_reply", Status: channels.MessageDone, Text: "通过MCP发出的回答"},
		}
		finals := selectFinalMembers(seg)
		if len(finals) != 1 || finals[0].ID != 3 {
			t.Fatalf("expected channel_reply #3, got %+v", finals)
		}
		status, label, color, preview := roundOutcome(seg)
		if status != "本轮已结束" || color != "green" || !strings.Contains(label, "成员A") || preview != "通过MCP发出的回答" {
			t.Fatalf("unexpected outcome: %q %q %q %q", status, label, color, preview)
		}
	})

	t.Run("failed_primary_with_trailing_mcp", func(t *testing.T) {
		s, ch := fixture(t)
		top := ch.Topics[0]
		b := s.cfg.Bindings[ch.ID]
		calls := captureCards(t, s)

		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
			Text: "失败任务", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
			SenderID: "m1", SenderName: "成员A", Error: "boom", Text: "执行出错", Status: channels.MessageError, CreatedAt: time.Now(),
		})
		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
			SenderID: "m1", SenderName: "成员A", Source: "channel_mcp", Text: "工具记录不应作为结果", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		if err := s.syncTopic(ch, top, b); err != nil {
			t.Fatal(err)
		}
		var replies []recordedCard
		var lastPatch recordedCard
		for _, c := range *calls {
			if strings.HasSuffix(c.path, "/reply") {
				replies = append(replies, c)
			} else if c.method == "PATCH" {
				lastPatch = c
			}
		}
		if len(replies) != 1 || replies[0].color != "red" || strings.Contains(replies[0].body, "工具记录不应作为结果") {
			t.Fatalf("unexpected error replies: %+v", replies)
		}
		if lastPatch.color != "red" || !strings.Contains(lastPatch.elems[0], "任务异常") || strings.Contains(lastPatch.body, "工具记录不应作为结果") {
			t.Fatalf("unexpected error root card: %+v", lastPatch)
		}
	})

	t.Run("notify_disabled", func(t *testing.T) {
		s, ch := fixture(t)
		top := ch.Topics[0]
		b := s.cfg.Bindings[ch.ID]
		b.Notify = false
		calls := captureCards(t, s)

		_, _ = s.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
			SenderID: "m1", SenderName: "成员A", Text: "敏感正文内容", Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		if err := s.syncTopic(ch, top, b); err != nil {
			t.Fatal(err)
		}
		for _, c := range *calls {
			if strings.HasSuffix(c.path, "/reply") {
				t.Fatalf("unexpected reply when Notify=false: %+v", c)
			}
			if c.method == "PATCH" && strings.Contains(c.body, "敏感正文内容") {
				t.Fatalf("root card leaked body when Notify=false: %+v", c)
			}
		}
	})
}

func TestFeishuRPCCommandDispatch(t *testing.T) {
	s, ch := fixture(t)
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	s.ctx = context.Background()
	s.mu.Lock()
	s.api = newAPI("cli_app", "test")
	s.api.bot = "bot"
	s.mu.Unlock()
	t.Cleanup(s.mu.Lock)
	top := ch.Topics[0]

	call := func(op string, extra obj) obj {
		t.Helper()
		payload := obj{}
		for k, v := range extra {
			payload[k] = v
		}
		if op != "" {
			payload["op"] = op
		}
		out, err := s.RPC(s.ctx, encode(payload))
		if err != nil {
			t.Fatalf("RPC(%q) failed: %v", op, err)
		}
		m, ok := out.(obj)
		if !ok {
			t.Fatalf("RPC(%q) returned %T, want obj", op, out)
		}
		return m
	}

	view := call("", nil)
	if view["app"] != "cli_app" {
		t.Fatalf("view app = %v, want cli_app", view["app"])
	}

	call("pair", obj{"cid": ch.ID})
	view = call("view", nil)
	pairRaw, _ := json.Marshal(view["pair"])
	var p pairing
	if err := json.Unmarshal(pairRaw, &p); err != nil || p.Code == "" || p.Channel != ch.ID {
		t.Fatalf("expected active pairing, got %+v err=%v", p, err)
	}
	call("cancel_pair", obj{"cid": ch.ID})
	view = call("view", nil)
	pairRaw, _ = json.Marshal(view["pair"])
	p = pairing{}
	_ = json.Unmarshal(pairRaw, &p)
	if p.Code != "" || p.Channel != "" {
		t.Fatalf("cancel_pair left pairing active: %+v", p)
	}

	call("channel", obj{"cid": ch.ID, "admins": "ou_admin", "editors": "ou_edit", "options": options{Enabled: true, Auto: true, Notify: true, Reply: true, Control: true}})
	call("pause", obj{"cid": ch.ID, "tid": top.ID})
	if !s.cfg.Links[top.ID].Paused {
		t.Fatal("expected topic paused")
	}
	call("resume", obj{"cid": ch.ID, "tid": top.ID})
	if s.cfg.Links[top.ID].Paused {
		t.Fatal("expected topic resumed")
	}
	call("topic", obj{"cid": ch.ID, "tid": top.ID, "options": options{Enabled: true, Notify: false}})
	if s.cfg.Links[top.ID].Override == nil || s.cfg.Links[top.ID].Override.Notify {
		t.Fatalf("expected topic override saved, got %+v", s.cfg.Links[top.ID].Override)
	}
	call("inherit", obj{"cid": ch.ID, "tid": top.ID})
	if s.cfg.Links[top.ID].Override != nil {
		t.Fatal("expected topic override cleared")
	}
	call("detach", obj{"cid": ch.ID, "tid": top.ID})
	if !s.cfg.Links[top.ID].Detached {
		t.Fatal("expected topic detached")
	}
	if _, err := s.RPC(s.ctx, json.RawMessage(`{invalid`)); err == nil {
		t.Fatal("expected malformed JSON error")
	}
}
