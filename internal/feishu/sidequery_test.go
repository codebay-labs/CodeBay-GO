package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

func TestFeishuSideQueryRoutesThreadWithoutSendingTask(t *testing.T) {
	for _, mode := range []string{"p2p", "group", "topic_group"} {
		t.Run(mode, func(t *testing.T) {
			store, err := channels.Open(filepath.Join(t.TempDir(), "channels"))
			if err != nil {
				t.Fatal(err)
			}
			ch, err := store.CreateChannel(channels.Channel{Name: "研发", ProjectKey: "p", Topics: []channels.Topic{{Title: "A"}, {Title: "B"}}})
			if err != nil {
				store.Close()
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			s := &Service{ctx: ctx, cancel: cancel, store: store, hub: channels.NewHub(store, nil, nil), api: newAPI("cli_app", "test"), cfg: config{App: "cli_app", Bindings: map[string]*binding{}, Links: map[string]*link{}}}
			s.api.bot = "bot"
			s.cfg.Bindings[ch.ID] = &binding{Chat: "chat", Owner: "admin", Tenant: "tenant", options: options{Enabled: true, Free: true}}
			s.initAccess()
			t.Cleanup(func() { cancel(); s.wg.Wait(); store.Close() })
			s.mu.Lock()
			defer s.mu.Unlock()
			a, b := ch.Topics[0].ID, ch.Topics[1].ID
			binding := s.cfg.Bindings[ch.ID]
			binding.Private = mode == "p2p"
			if binding.Private {
				s.initAccess()
				binding = s.cfg.Personal
			}
			s.links(binding)[a] = &link{Channel: ch.ID, Root: "ra", Epoch: "a"}
			s.links(binding)[b] = &link{Channel: ch.ID, Root: "rb", Epoch: "b"}
			m, err := s.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "打杂的", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			s.cfg.Selections = map[string]selection{}
			s.cfg.Selections[uuid("cli_app", "tenant", "chat", "admin")] = selection{Channel: ch.ID, Topic: a, Private: binding.Private}
			replies := make(chan string, 4)
			s.api.expires = time.Now().Add(time.Hour)
			s.api.token = "test"
			s.api.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
				var input struct{ Content string }
				_ = json.NewDecoder(r.Body).Decode(&input)
				if strings.Contains(r.URL.Path, "/rb/reply") {
					replies <- input.Content
				}
				return response(obj{"data": obj{"message_id": "out"}}), nil
			})
			v := msg(t, "admin", "/progress @"+m.Handle, "rb")
			v.Event.Message.ChatType = mode
			if mode == "p2p" {
				v.Event.Message.Mentions = nil
				v.Event.Message.Content = string(encode(obj{"text": "/progress @" + m.Handle}))
			}
			if err := s.handle(v); err != nil {
				t.Fatal(err)
			}
			s.mu.Unlock()
			select {
			case reply := <-replies:
				if !strings.Contains(reply, "打杂的") {
					t.Errorf("bad reply %s", reply)
				}
			case <-time.After(3 * time.Second):
				t.Error("no reply")
			}
			s.mu.Lock()
			for _, tid := range []string{a, b} {
				messages, _ := s.store.ListTopicMessages(tid, 0)
				if len(messages) != 0 {
					t.Errorf("query became a task: %+v", messages)
				}
			}
		})
	}
}

func TestFeishuSidePublicProjection(t *testing.T) {
	cards := messageCards("dev", "blue", "visible\napi_key=sk-secret\n/Users/wu/project")
	if len(cards) != 1 {
		t.Fatal(cards)
	}
	safe := sideCardText(cards[0])
	if !strings.Contains(safe, "visible") || strings.Contains(safe, "sk-secret") || strings.Contains(safe, "/Users/wu/project") {
		t.Fatalf("unsafe evidence: %q", safe)
	}
	l := &link{Epoch: "one"}
	for i := 0; i < 60; i++ {
		l.rememberPublic(publicSideRecord{Epoch: "one", RemoteID: fmt.Sprint(i), Ref: sidequery.Reference{ID: int64(i + 1), Text: "visible"}})
	}
	if len(l.public) != 48 || l.public[0].Ref.ID != 13 {
		t.Fatalf("unbounded cache: %d", len(l.public))
	}
}

func TestFeishuProgressShortcut(t *testing.T) {
	for _, text := range []string{"看一下当前执行到什么进度了", "@打杂的 当前进度如何？", "现在到哪了?", "怎么回事，还没完？"} {
		if c, ok := progressShortcut(text); !ok || c.Kind != "progress" || strings.HasPrefix(text, "@") && c.Target != "打杂的" {
			t.Fatal(text)
		}
	}
	for _, text := range []string{"进度怎么样，继续修复", "/new 当前进度如何", "@甲 @乙 当前进度如何", "看一下当前执行到什么进度了 然后推送"} {
		if _, ok := progressShortcut(text); ok {
			t.Fatal(text)
		}
	}
}
