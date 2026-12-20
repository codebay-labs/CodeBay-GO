package feishu

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestFeishuProjectAndTopicCommands(t *testing.T) {
	for _, mode := range []string{"p2p", "group", "topic_group"} {
		t.Run(mode, func(t *testing.T) {
			s, ch := fixture(t)
			next, e := s.store.CreateChannel(channels.Channel{Name: "应用 开发", ProjectKey: "mobile", Topics: []channels.Topic{{Title: "检查 日志"}}})
			if e != nil {
				t.Fatal(e)
			}
			b := s.cfg.Bindings[ch.ID]
			b.Private = mode == "p2p"
			if b.Private {
				s.initAccess()
			}
			var reply string
			s.api.expires = time.Now().Add(time.Hour)
			s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
				var body struct{ Content string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				var payload struct{ Text string }
				if err := json.Unmarshal([]byte(body.Content), &payload); err != nil {
					t.Fatal(err)
				}
				reply = payload.Text
				if reply == "" {
					reply = body.Content
				}
				return response(obj{"data": obj{"message_id": "out"}}), nil
			})
			send := func(actor, text, root string) string {
				t.Helper()
				v := msg(t, actor, text, root)
				v.Event.Message.ID = id()
				v.Event.Message.ChatType = mode
				if mode == "p2p" {
					v.Event.Message.Mentions = nil
					v.Event.Message.Content = string(encode(obj{"text": text}))
				}
				reply = ""
				if err := s.handle(v); err != nil {
					t.Fatal(err)
				}
				return reply
			}
			check := func(text, sub string) {
				t.Helper()
				if !strings.Contains(text, sub) {
					t.Fatalf("%q missing %q", text, sub)
				}
			}
			first := ch.Topics[0]
			if mode == "p2p" {
				check(send("admin", "/project", ""), next.ID)
				check(send("admin", "/project "+next.Name, ""), "检查 日志")
				check(send("admin", "/topic", ""), next.Topics[0].ID)
				check(send("admin", "/t 检查 日志", ""), "已切换")
				send("admin", "admin task", "")
				check(send("admin", "/t", ""), "✓ 检查 日志")
			} else {
				if strings.Contains(send("admin", "/project", ""), next.Name) {
					t.Fatal("unbound project leaked")
				}
				if _, err := s.execute(s.ctx, command{Op: "share", CID: ch.ID, Chat: b.Chat, Owner: b.Owner, Channels: []string{next.ID}}); err == nil {
					t.Fatal("group shared")
				}
				if send("visitor", "/p", "") != "" {
					t.Fatal("visitor")
				}
				check(send("dev", "/p "+ch.ID, ""), first.ID)
				check(send("dev", "/topic "+first.ID, ""), "已切换")
				s.cfg.Links[first.ID].Root = "thread1"
				send("dev", "dev task", "")
				send("admin", "original", "thread1")
			}
			check(send("admin", "/p "+ch.ID, ""), first.Title)
			check(send("admin", "no topic", ""), "/t")
			messages := func(tid string) string {
				list, e := s.store.ListTopicMessages(tid, 0)
				if e != nil {
					t.Fatal(e)
				}
				var texts []string
				for _, x := range list {
					if x.SenderType == channels.SenderExternal {
						texts = append(texts, x.Text)
					}
				}
				return strings.Join(texts, "|")
			}
			if got := messages(first.ID); mode != "p2p" && got != "dev task|original" {
				t.Fatal(got)
			}
			if got := messages(next.Topics[0].ID); mode == "p2p" && got != "admin task" {
				t.Fatal(got)
			}
			send("admin", "/new 新需求", "")
			send("admin", "继续", "")
			list, e := s.store.ListTopics(ch.ID)
			if e != nil || len(list) != 3 {
				t.Fatal(e, list)
			}
			for _, top := range list {
				if top.Title == "新需求" && messages(top.ID) != "新需求|继续" {
					t.Fatal("new topic was not selected")
				}
			}
			var saved config
			var raw []byte
			if e = s.db.QueryRow("SELECT data FROM settings WHERE id=1").Scan(&raw); e != nil {
				t.Fatal(e)
			}
			if e = json.Unmarshal(raw, &saved); e != nil || len(saved.Selections) != map[bool]int{true: 1, false: 2}[mode == "p2p"] {
				t.Fatal(e, saved.Selections)
			}
		})
	}
}

func TestFeishuAmbiguousName(t *testing.T) {
	items := []choice{{id: "a", name: "Same"}, {id: "b", name: "same"}}
	if got, why := resolveChoice(items, "same"); got != "" || why == "" {
		t.Fatal("ambiguous selection")
	}
	if got, _ := resolveChoice(items, "b"); got != "b" {
		t.Fatal(got)
	}
}

func TestFeishuNativeGroupNewWithoutLinkedTopic(t *testing.T) {
	for _, mode := range []string{"group", "topic_group"} {
		t.Run(mode, func(t *testing.T) {
			s, ch := fixture(t)
			calls := captureCards(t, s)
			send := func(text string) error {
				v := msg(t, "admin", text, "native-root")
				v.Event.Message.ID = id()
				v.Event.Message.Thread = "native-thread"
				v.Event.Message.ChatType = mode
				return s.handle(v)
			}
			if err := send("/status"); err != nil || len(*calls) != 1 || !strings.Contains((*calls)[0].rawJSON, ch.Name) {
				t.Fatalf("status: %v", err)
			}
			if err := send("/new 测试新任务"); err != nil {
				t.Fatal(err)
			}
			sel := s.cfg.Selections[uuid(s.cfg.App, "tenant", "chat", "admin")]
			if sel.Channel != ch.ID || sel.Topic == "" {
				t.Fatal("wrong destination")
			}
			if err := send("普通回复"); err != nil {
				t.Fatal(err)
			}
			list, err := s.store.ListTopicMessages(sel.Topic, 0)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, m := range list {
				if m.SenderType == channels.SenderExternal {
					count++
					if m.Text != "测试新任务" {
						t.Fatal("unrelated reply routed to new topic")
					}
				}
			}
			if count != 1 {
				t.Fatal("expected exactly one task", count)
			}
			if send("/new ch-foreign 跨项目") == nil {
				t.Fatal("cross-project override")
			}
			l := s.cfg.Links[sel.Topic]
			l.Root = "native-root"
			l.Thread = "different"
			if send("/new 冲突") == nil {
				t.Fatal("conflicting thread accepted")
			}
			l.Thread = "native-thread"
			l.Paused = true
			if send("/new 暂停") == nil {
				t.Fatal("paused thread accepted")
			}
		})
	}
}
