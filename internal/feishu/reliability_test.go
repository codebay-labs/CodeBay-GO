package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestFeishuVisibilityBoundary(t *testing.T) {
	s, ch := fixture(t)
	top := ch.Topics[0]
	b := s.cfg.Bindings[ch.ID]
	calls := captureCards(t, s)
	appendAnswer := func(text string) {
		t.Helper()
		_, err := s.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: "a", Text: text, Status: channels.MessageDone, CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
	}
	appendAnswer("历史信息")
	if err := s.handle(msg(t, "admin", "/t "+top.ID, "")); err != nil {
		t.Fatal(err)
	}
	syncNow := func() {
		t.Helper()
		if err := s.syncTopic(ch, top, b); err != nil {
			t.Fatal(err)
		}
	}
	syncNow()
	for _, op := range []string{"pause", "resume", "rebind"} {
		if _, err := s.execute(s.ctx, command{CID: ch.ID, TID: top.ID, Op: op}); err != nil {
			t.Fatal(err)
		}
		if op == "pause" {
			appendAnswer("暂停信息")
		}
		syncNow()
	}
	appendAnswer("新结果")
	syncNow()
	for _, c := range *calls {
		if strings.Contains(c.rawJSON, "历史信息") || strings.Contains(c.rawJSON, "暂停信息") {
			t.Fatal("exposed old reply")
		}
	}
	if !strings.Contains((*calls)[len(*calls)-1].body, "新结果") {
		t.Fatal("new reply missing")
	}
}

func TestFeishuFileFailureDoesNotBlockText(t *testing.T) {
	s, ch := fixture(t)
	top := ch.Topics[0]
	b := s.cfg.Bindings[ch.ID]
	b.Files = true
	if err := s.hub.PublishFile(top.ID, "test.txt", []byte("test")); err != nil {
		t.Fatal(err)
	}
	m, err := s.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: "a", Text: "最终回答", Status: channels.MessageDone, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	calls := captureCards(t, s)
	base := s.api.http.Transport
	fail := true
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/files") {
			if fail {
				return nil, errors.New("offline")
			}
			return response(obj{"data": obj{"file_key": "f"}}), nil
		}
		return base.RoundTrip(r)
	})
	if err = s.syncTopic(ch, top, b); err != nil {
		t.Fatal(err)
	}
	l := s.cfg.Links[top.ID]
	if len(l.PendingFiles) != 1 || l.Cursor != m.ID || !strings.Contains((*calls)[len(*calls)-1].body, "最终回答") {
		t.Fatal("blocked final answer")
	}
	fail = false
	if err = s.syncTopic(ch, top, b); err != nil || len(l.PendingFiles) != 0 {
		t.Fatal("retry", err)
	}
}

func TestFeishuInboxRecovery(t *testing.T) {
	s, ch := fixture(t)
	tid := ch.Topics[0].ID
	s.cfg.Links[tid] = &link{Channel: ch.ID, Root: "root"}
	b := s.cfg.Bindings[ch.ID]
	b.Free = true
	b.Files = true
	v := msg(t, "admin", "", "root")
	v.Event.Message.Kind = "file"
	v.Event.Message.Content = `{"file_key":"f","file_name":"test.txt"}`
	captureCards(t, s)
	n := 0
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		n++
		if n == 1 {
			return nil, errors.New("connection lost")
		}
		return response(obj{"data": obj{"message_id": "sent"}}), nil
	})
	if err := s.enqueue(s.cfg.App, encode(v)); err != nil {
		t.Fatal(err)
	}
	s.drain()
	if res, err := s.db.Exec("UPDATE delivery SET next=0 WHERE attempts=1"); err != nil {
		t.Fatal(err)
	} else if rows, _ := res.RowsAffected(); rows != 1 {
		t.Fatal("no retry")
	}
	s.drain()
	s.drain()
	files, err := s.store.Artifacts(tid, false)
	if err != nil || len(files) != 1 || n != 2 {
		t.Fatal("delivery count", n, err)
	}
	v = msg(t, "admin", "never repeat", "root")
	v.Event.Message.ID = "second"
	if err = s.enqueue(s.cfg.App, encode(v)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("INSERT INTO delivery(id,started) VALUES('cli_app:second',1)"); err != nil {
		t.Fatal(err)
	}
	s.drain()
	list, _ := s.store.ListTopicMessages(tid, 0)
	for _, m := range list {
		if m.Text == "never repeat" {
			t.Fatal("replayed uncertain task")
		}
	}
}

func TestFeishuMenuAndContext(t *testing.T) {
	s, ch := fixture(t)
	calls := captureCards(t, s)
	top := ch.Topics[0]
	send := func(cmd, root string) {
		t.Helper()
		v := msg(t, "admin", cmd, root)
		v.Event.Message.ID = id()
		if err := s.handle(v); err != nil {
			t.Fatal(err)
		}
	}
	send("/t", "")
	if len(s.menus) != 1 {
		t.Fatal("missing buttons")
	}
	for key, m := range s.menus {
		click := func(who string) error {
			var v envelope
			data := obj{"header": obj{"app_id": "cli_app", "event_type": "card.action.trigger", "event_id": id(), "tenant_key": "tenant"}, "event": obj{"operator": obj{"open_id": who}, "context": obj{"open_chat_id": "chat", "open_message_id": m.message}, "action": obj{"value": obj{"key": key, "op": top.ID}}}}
			if err := json.Unmarshal(encode(data), &v); err != nil {
				t.Fatal(err)
			}
			return s.handle(v)
		}
		if click("dev") != denied {
			t.Fatal("wrong actor")
		}
		if err := click("admin"); err != nil {
			t.Fatal(err)
		}
	}
	send("/status", "")
	if !strings.Contains((*calls)[len(*calls)-1].rawJSON, top.ID) {
		t.Fatal("wrong status")
	}
	send("/help", "")
	if !strings.Contains((*calls)[len(*calls)-1].rawJSON, "/status") {
		t.Fatal("help")
	}
	s.cfg.Links[top.ID].Root = "thread"
	other, err := s.store.CreateChannel(channels.Channel{Name: "Other", ProjectKey: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.execute(s.ctx, command{Op: "share", CID: ch.ID, Owner: "admin", Chat: "chat", Channels: []string{other.ID}}); err == nil {
		t.Fatal("group added a second project")
	}
	send("/p "+other.ID, "")
	send("/new 线程任务", "thread")
	list, _ := s.store.ListTopics(ch.ID)
	if len(list) != 3 {
		t.Fatal("wrong project")
	}
}

func TestFeishuViewWhileSending(t *testing.T) {
	s, ch := fixture(t)
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	s.ctx = context.Background()
	s.api = newAPI("cli_app", "secret")
	s.api.owner = s
	s.api.expires = time.Now().Add(time.Hour)
	entered, release := make(chan struct{}), make(chan struct{})
	s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		close(entered)
		<-release
		return response(obj{"data": obj{"message_id": "ok"}}), nil
	})
	s.mu.Unlock()
	defer s.mu.Lock()
	done := make(chan error, 1)
	go func() { _, err := s.RPC(s.ctx, encode(command{Op: "send", CID: ch.ID})); done <- err }()
	<-entered
	view := make(chan any, 1)
	go func() { out, _ := s.RPC(s.ctx, nil); view <- out }()
	select {
	case out := <-view:
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		before := string(encode(out))
		if _, err := s.RPC(s.ctx, encode(command{Op: "unbind", CID: ch.ID})); err != nil {
			t.Fatal(err)
		}
		if string(encode(out)) != before {
			t.Fatal("mutable RPC view")
		}
	case <-time.After(2 * time.Second):
		close(release)
		<-done
		t.Fatal("blocked view")
	}
}
