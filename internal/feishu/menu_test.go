package feishu

import (
	"encoding/json"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"strings"
	"testing"
)

func TestFeishuTopicPaginationAndPin(t *testing.T) {
	s, ch := fixture(t)
	calls := captureCards(t, s)
	for i := 2; i < 100; i++ {
		if _, err := s.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: fmt.Sprintf("飞书任务%03d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	ch, err := s.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.handle(msg(t, "admin", "/t", "")); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || !strings.Contains((*calls)[0].rawJSON, "1 / 20") {
		t.Fatal("expected one card for 100 topics")
	}
	current := func() (string, menu) {
		t.Helper()
		if len(s.menus) != 1 {
			t.Fatalf("%d active menus", len(s.menus))
		}
		for key, m := range s.menus {
			return key, m
		}
		panic("missing")
	}
	click := func(key, op, who, input string) error {
		var v envelope
		raw := obj{"header": obj{"app_id": "cli_app", "event_type": "card.action.trigger", "tenant_key": "tenant", "event_id": id()}, "event": obj{"operator": obj{"open_id": who}, "context": obj{"open_chat_id": "chat", "open_message_id": "root"}, "action": obj{"value": obj{"key": key, "op": op}, "form_value": obj{"query": input}}}}
		if err := json.Unmarshal(encode(raw), &v); err != nil {
			t.Fatal(err)
		}
		return s.handle(v)
	}
	tap := func(op, input string) {
		t.Helper()
		key, _ := current()
		if e := click(key, op, "admin", input); e != nil {
			t.Fatal(op, e)
		}
	}
	k, first := current()
	for i, top := range ch.Topics {
		if first.ids["pin:"+top.ID] != (i < 5) {
			t.Fatal("incorrect page boundary", i)
		}
	}
	if click(k, "next", "dev", "") != denied {
		t.Fatal("another user changed page")
	}
	tap("next", "")
	if click(k, "next", "admin", "") != denied {
		t.Fatal("replayed next page")
	}
	_, second := current()
	tid := ch.Topics[6].ID
	if second.page != 1 || !second.ids["pin:"+tid] {
		t.Fatal("wrong second page")
	}
	tap("pin:"+tid, "")
	_, pinned := current()
	if pinned.page != 0 || !pinned.ids["unpin:"+tid] {
		t.Fatal("not pinned on page one")
	}
	var raw []byte
	var saved config
	if err = s.db.QueryRow("SELECT data FROM settings WHERE id=1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &saved); err != nil || !saved.Pins[uuid(first.actor, ch.ID, tid)] {
		t.Fatal("pin not persisted")
	}
	other := menu{cmd: "/t", actor: "other", channel: ch.ID}
	s.menuCard("other", &other, s.topicChoices(ch, s.cfg.Bindings[ch.ID]), "")
	if other.ids["unpin:"+tid] || other.ids["pin:"+tid] {
		t.Fatal("personal pin leaked")
	}
	tap("unpin:"+tid, "")
	tap("search", "")
	tap("submit", "飞书任务")
	_, filtered := current()
	if filtered.query != "飞书任务" || !filtered.ids["clear"] {
		t.Fatal("missing filter")
	}
	tap("next", "")
	tap("clear", "")
	tap("next", "")
	tap("prev", "")
	for _, c := range (*calls)[1:] {
		if c.method != "PATCH" || !strings.HasSuffix(c.path, "/root") {
			t.Fatal("posted a second card", c.method, c.path)
		}
	}
	tap("search", "")
	tap("submit", "任务076")
	selected := s.cfg.Selections[first.actor]
	top, ok := ch.TopicByID(selected.Topic)
	if !ok || top.Title != "飞书任务076" {
		t.Fatal("unique match not selected")
	}
}

func TestFeishuProjectPaginationAndSearch(t *testing.T) {
	s, ch := fixture(t)
	s.cfg.Bindings[ch.ID].Private = true
	s.initAccess()
	calls := captureCards(t, s)
	for i := 0; i < 11; i++ {
		if _, err := s.store.CreateChannel(channels.Channel{Name: fmt.Sprintf("客户端%d", i), ProjectKey: fmt.Sprintf("Mobile-%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	send := func(text string) {
		t.Helper()
		v := msg(t, "admin", text, "")
		v.Event.Message.ID = id()
		v.Event.Message.ChatType = "p2p"
		if err := s.handle(v); err != nil {
			t.Fatal(err)
		}
	}
	send("/p")
	if len(*calls) != 1 || !strings.Contains((*calls)[0].rawJSON, "1 / 3") {
		t.Fatal("project pagination")
	}
	send("/p obile-09")
	if !strings.Contains((*calls)[1].rawJSON, "客户端9") {
		t.Fatal("project key search")
	}
	send("/t 不存在")
	if !strings.Contains((*calls)[2].rawJSON, "没有匹配项") {
		t.Fatal("empty results")
	}
}

func TestFeishuMenuCreateOnce(t *testing.T) {
	s, ch := fixture(t)
	calls := captureCards(t, s)
	if err := s.handle(msg(t, "admin", "/t", "")); err != nil {
		t.Fatal(err)
	}
	fire := func(key, op string) error {
		var v envelope
		data := obj{"header": obj{"app_id": "cli_app", "event_type": "card.action.trigger", "event_id": id(), "tenant_key": "tenant"}, "event": obj{"operator": obj{"open_id": "admin"}, "context": obj{"open_chat_id": "chat", "open_message_id": "root"}, "action": obj{"value": obj{"key": key, "op": op}, "form_value": obj{"query": "ch-123 新任务"}}}}
		if err := json.Unmarshal(encode(data), &v); err != nil {
			t.Fatal(err)
		}
		return s.handle(v)
	}
	var key string
	for k := range s.menus {
		key = k
	}
	if err := fire(key, "create"); err != nil {
		t.Fatal(err)
	}
	for k := range s.menus {
		key = k
	}
	if err := fire(key, "submit"); err != nil {
		t.Fatal(err)
	}
	if fire(key, "submit") != denied {
		t.Fatal("form replay")
	}
	topics, err := s.store.ListTopics(ch.ID)
	if err != nil || len(topics) != 3 || len(*calls) != 3 {
		t.Fatal("expected one new topic", err)
	}
	found := false
	for _, topic := range topics {
		if topic.Title == "ch-123 新任务" {
			found = true
		}
	}
	if !found {
		t.Fatal("form parsed the task as a project override")
	}
}
