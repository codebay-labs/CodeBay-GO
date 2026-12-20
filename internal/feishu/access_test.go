package feishu

import (
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"strings"
	"testing"
)

func TestFeishuPersonalAndExclusiveGroups(t *testing.T) {
	s, ch := fixture(t)
	b := s.cfg.Bindings[ch.ID]
	b.Private = true
	tid := ch.Topics[0].ID
	s.cfg.Links[tid] = &link{Channel: ch.ID, Root: "dmroot", Epoch: "old"}
	s.initAccess()
	if s.cfg.DirectLinks[tid].Root != "dmroot" || len(s.cfg.Bindings) != 0 {
		t.Fatal("migration")
	}
	calls := captureCards(t, s)
	next, err := s.store.CreateChannel(channels.Channel{Name: "新频道", ProjectKey: "new-project"})
	if err != nil {
		t.Fatal(err)
	}
	send := func(chat, cmd string) {
		t.Helper()
		v := msg(t, "admin", cmd, "")
		v.Event.Message.Chat = chat
		v.Event.Message.ID = id()
		v.Header.ID = id()
		if chat == "chat" {
			v.Event.Message.ChatType = "p2p"
		} else {
			v.Event.Message.Thread = "omt_first"
		}
		if e := s.enqueue(s.cfg.App, encode(v)); e != nil {
			t.Fatal(e)
		}
		s.drain()
	}
	find := func(chat, cmd string) (string, menu) {
		t.Helper()
		for k, m := range s.menus {
			if m.chat == chat && m.cmd == cmd {
				return k, m
			}
		}
		t.Fatalf("no %s for %s: %v", cmd, chat, s.lastErr)
		return "", menu{}
	}
	click := func(key string, m menu, cid, actor string) error {
		chat := m.chat
		if m.cmd == "bind" {
			chat = "chat"
		}
		var v envelope
		data := obj{"header": obj{"app_id": "cli_app", "event_type": "card.action.trigger", "event_id": id(), "tenant_key": "tenant"}, "event": obj{"operator": obj{"open_id": actor}, "context": obj{"open_chat_id": chat, "open_message_id": m.message}, "action": obj{"value": obj{"key": key, "op": cid}}}}
		if err := json.Unmarshal(encode(data), &v); err != nil {
			t.Fatal(err)
		}
		return s.handle(v)
	}
	send("g1", "你好")
	if len(*calls) != 2 || strings.Contains((*calls)[0].rawJSON, ch.Name) || !strings.Contains((*calls)[1].rawJSON, ch.Name) {
		t.Fatal("project names outside personal card")
	}
	k, m := find("g1", "bind")
	if !m.ids[next.ID] || !m.ids[ch.ID] || click(k, m, ch.ID, "guest") == nil {
		t.Fatal("unsafe menu")
	}
	send("g2", "你好")
	k2, m2 := find("g2", "bind")
	if err := click(k, m, ch.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	if click(k, m, next.ID, "admin") == nil {
		t.Fatal("reused button")
	}
	_ = click(k2, m2, ch.ID, "admin")
	if _, g := s.group("tenant", "g2"); g != nil {
		t.Fatal("project reused")
	}
	send("g1", "/p "+next.ID)
	if len(s.cfg.Bindings) != 1 || s.cfg.Bindings[ch.ID].Chat != "g1" {
		t.Fatal("replaced")
	}
	send("g1", "/t "+tid)
	if s.cfg.Links[tid] == nil || s.cfg.Links[tid].Root != "" {
		t.Fatal("shared private thread")
	}
	send("chat", "/p new-project")
	if !strings.Contains((*calls)[len(*calls)-1].rawJSON, next.Name) {
		t.Fatal("project alias")
	}
	send("chat", "/p "+ch.ID)
	send("chat", "/t "+tid)
	send("g1", "/unbind")
	k, m = find("g1", "unbind")
	if err := click(k, m, ch.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	if len(s.cfg.Bindings) != 0 || s.cfg.Links[tid] != nil || s.cfg.DirectLinks[tid].Root != "dmroot" || s.cfg.Selections[uuid(s.cfg.App, "tenant", "chat", "admin")].Topic != tid {
		t.Fatal("bad unlink")
	}
	send("g1", "你好")
	k, m = find("g1", "bind")
	if err := click(k, m, next.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	if s.cfg.Bindings[next.ID].Chat != "g1" {
		t.Fatal("rebind")
	}
}
func TestFeishuPersonalVerification(t *testing.T) {
	s, ch := fixture(t)
	calls := captureCards(t, s)
	v := msg(t, "visitor", "/p", "")
	v.Event.Message.Chat = "dm"
	v.Event.Message.ChatType = "p2p"
	if err := s.handle(v); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || strings.Contains((*calls)[0].rawJSON, ch.ID) {
		t.Fatal("leak")
	}
	if _, err := s.execute(s.ctx, command{Op: "authorize", Owner: "visitor", Chat: "wrong"}); err == nil {
		t.Fatal("wrong account")
	}
	if _, err := s.execute(s.ctx, command{Op: "authorize", Owner: "visitor", Chat: "dm"}); err != nil {
		t.Fatal(err)
	}
	if err := s.handle(v); err != nil || !strings.Contains((*calls)[1].rawJSON, ch.ID) {
		t.Fatal("private access", err)
	}
}

func TestFeishuPrivateInboxWithoutBindings(t *testing.T) {
	s, ch := fixture(t)
	if err := s.unbindGroup(ch.ID); err != nil {
		t.Fatal(err)
	}
	calls := captureCards(t, s)
	send := func(text string, mention bool) {
		t.Helper()
		v := msg(t, "me", text, "")
		m := &v.Event.Message
		m.ChatType = "p2p"
		m.Chat = "dm"
		m.ID = id()
		if !mention {
			m.Mentions = nil
			m.Content = string(encode(obj{"text": text}))
		}
		before := len(*calls)
		if err := s.enqueue(s.cfg.App, encode(v)); err != nil {
			t.Fatal(err)
		}
		s.drain()
		if len(*calls) != before+1 {
			t.Fatalf("no reply for %q (mention=%v): %s", text, mention, s.lastErr)
		}
	}
	send("你好", false)
	send("你好", true)
	for _, c := range *calls {
		if !strings.Contains(c.rawJSON, "确认本人身份") || strings.Contains(c.rawJSON, ch.ID) {
			t.Fatal("missing verification prompt or exposed channel")
		}
	}
	if _, err := s.execute(s.ctx, command{Op: "authorize", Chat: "dm", Owner: "me"}); err != nil {
		t.Fatal(err)
	}
	send("/p", false)
	if !strings.Contains((*calls)[2].rawJSON, ch.ID) || len(s.cfg.Bindings) != 0 {
		t.Fatal("personal project list requires a group")
	}
}
