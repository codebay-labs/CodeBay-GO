package feishu

import (
	"context"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

// Match complete, read-only questions only. Mixed instructions remain normal tasks.
func progressShortcut(text string) (channels.SideCommand, bool) {
	fields := strings.Fields(text)
	target := ""
	if len(fields) == 2 && strings.HasPrefix(fields[0], "@") && len(fields[0]) > 1 {
		target = fields[0][1:]
		text = fields[1]
	}
	switch strings.TrimRight(strings.TrimSpace(text), "？?。") {
	case "怎么回事，还没完", "怎么回事，还没完成", "还没完吗", "看一下当前执行到什么进度了", "当前进度如何", "进度怎么样", "现在到哪了", "现在进度如何", "目前进度如何", "当前执行到什么进度了":
		return channels.SideCommand{Kind: "progress", Target: target}, true
	}
	return channels.SideCommand{}, false
}

type publicSideRecord struct {
	Epoch, Member, RemoteID string
	Ref                     sidequery.Reference
}

func sideCardText(payload obj) string {
	body, _ := payload["body"].(obj)
	elements, _ := body["elements"].([]obj)
	var lines []string
	for _, elem := range elements {
		text, _ := elem["text"].(obj)
		v, _ := text["content"].(string)
		if v != "" {
			lines = append(lines, v)
		}
	}
	return sidequery.Sanitize(strings.Join(lines, "\n"))
}
func (l *link) rememberPublic(r publicSideRecord) {
	if r.Ref.Text == "" {
		return
	}
	r.Ref.Text = truncateRunes(r.Ref.Text, 1500)
	for i, v := range l.public {
		if v.RemoteID == r.RemoteID {
			l.public[i] = r
			return
		}
	}
	l.public = append(l.public, r)
	if len(l.public) > 48 {
		l.public = append([]publicSideRecord(nil), l.public[len(l.public)-48:]...)
	}
}

type sideScope struct {
	app, tenant, chat, who, topic, channel, epoch string
	private, groupAI                              bool
	revision                                      uint64
}
type sideRefresh struct {
	scope         sideScope
	request       sidequery.Request
	message, root string
	until         time.Time
}

func (s *Service) SetSideQuery(e *sidequery.Engine) { s.mu.Lock(); defer s.mu.Unlock(); s.side = e }
func (s *Service) sideValid(sc sideScope) (*link, bool) {
	if s.ctx.Err() != nil || s.api == nil || s.cfg.App != sc.app || s.revision != sc.revision {
		return nil, false
	}
	b := s.destination(sc.channel, sc.tenant, sc.chat, sc.who)
	if b == nil || b.Private != sc.private || b.Chat != sc.chat || b.Tenant != sc.tenant || !b.can(sc.who, false) || !sc.private && s.conflictingGroup(sc.channel, b) {
		return nil, false
	}
	l := s.links(b)[sc.topic]
	if l == nil || l.Channel != sc.channel || l.Epoch != sc.epoch || l.Detached || l.Paused || !l.effective(b).Enabled || sc.groupAI && (!b.SideQuestions || l.Override != nil && !l.Override.SideQuestions) {
		return nil, false
	}
	top, e := s.store.GetTopic(sc.topic)
	return l, e == nil && top.ChannelID == sc.channel
}
func (s *Service) handleSideQuery(v envelope, m incoming, who string, addressed bool, cmd channels.SideCommand, problem string, attachments bool) error {
	tid, l, b, known := s.route(v.Header.Tenant, m)
	private := m.ChatType == "p2p"
	if l == nil && !known && m.Root == "" && m.Thread == "" && addressed {
		sel := s.cfg.Selections[m.actor]
		if s.available(sel.Channel, v.Header.Tenant, m.Chat, who) {
			b = s.destination(sel.Channel, v.Header.Tenant, m.Chat, who)
			tid = sel.Topic
			l = s.links(b)[tid]
		}
	}
	if l == nil || b == nil {
		if addressed {
			return s.navigationReply(m, "请先用 /p、/t 选择可用话题，或在已同步的话题内发起查询。")
		}
		return nil
	}
	if !b.can(who, false) || l.Detached || l.Paused || !l.effective(b).Enabled || !addressed && !l.effective(b).Free {
		return nil
	}
	sc := sideScope{app: s.cfg.App, tenant: v.Header.Tenant, chat: m.Chat, who: who, topic: tid, channel: l.Channel, epoch: l.Epoch, private: private, groupAI: !private && b.SideQuestions && (l.Override == nil || l.Override.SideQuestions), revision: s.revision}
	if _, ok := s.sideValid(sc); !ok {
		return denied
	}
	if attachments {
		return s.navigationReply(m, "旁路提问不支持附件。")
	}
	if problem != "" {
		return s.navigationReply(m, problem)
	}
	req := sidequery.FromCommand(uuid(v.Header.ID, m.ID, "side"), l.Channel, tid, cmd)
	if req.Target == "" && cmd.Kind == "btw" && m.Parent != "" {
		for _, r := range l.public {
			if r.Epoch == l.Epoch && r.RemoteID == m.Parent {
				req.MemberID = r.Member
				break
			}
		}
	}
	if err := m.start(); err != nil {
		return err
	}
	return s.launchSide(sc, req, m.Root, "", "")
}

// launchSide is invoked with the service lock held. The model and database
// reads run without it; each delivery revalidates the original scope.
func (s *Service) launchSide(sc sideScope, req sidequery.Request, root, message, key string) error {
	if s.sideRunning >= 16 {
		if message != "" {
			return s.api.patch(s.ctx, message, card("旁路查询", "grey", "查询较多，请稍后刷新"))
		}
		_, err := s.api.send(s.ctx, sc.chat, root, "text", obj{"text": "查询较多，请稍后重试。"}, uuid(req.RequestID, "busy"))
		return err
	}
	if s.side == nil {
		s.side = sidequery.New(s.store, s.hub, nil)
	}
	engine := s.side
	s.sideRunning++
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() { s.mu.Lock(); s.sideRunning--; s.mu.Unlock() }()
		p := sidequery.Principal{Key: uuid(sc.app, sc.tenant, sc.who), Group: !sc.private, GroupAI: sc.groupAI,
			Authorize: func() bool { s.mu.Lock(); defer s.mu.Unlock(); _, ok := s.sideValid(sc); return ok },
			Public: func(member string) []sidequery.Reference {
				s.mu.Lock()
				defer s.mu.Unlock()
				l, ok := s.sideValid(sc)
				if !ok {
					return nil
				}
				var refs []sidequery.Reference
				for i := len(l.public) - 1; i >= 0; i-- {
					r := l.public[i]
					if r.Epoch == sc.epoch && r.Member == member && r.Ref.ID > l.Floor {
						if _, err := s.store.TopicMessage(sc.topic, r.Ref.ID); err == nil {
							refs = append(refs, r.Ref)
						}
					}
				}
				return refs
			}}
		ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		defer cancel()
		type outcome struct {
			r sidequery.Result
			e error
		}
		out := make(chan outcome, 1)
		go func() { r, e := engine.Query(ctx, p, req); out <- outcome{r, e} }()
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		var v outcome
		select {
		case v = <-out:
		case <-timer.C:
			s.mu.Lock()
			if _, ok := s.sideValid(sc); ok && message == "" {
				if sent, err := s.api.send(ctx, sc.chat, root, "interactive", card("旁路查询", "blue", "正在查询，原任务继续执行"), uuid(req.RequestID, "pending")); err == nil {
					message = sent.Data.ID
				}
			}
			s.mu.Unlock()
			v = <-out
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.sideValid(sc); !ok {
			return
		}
		if v.e == nil && !engine.ValidResult(req, v.r) {
			return
		}
		if v.e != nil && (v.e.Error() == "denied" || v.e.Error() == "stale_binding") {
			return
		}
		body := v.r.Text()
		if v.e != nil {
			body = v.e.Error()
		}
		if s.sideCards == nil {
			s.sideCards = map[string]sideRefresh{}
		}
		for k, refresh := range s.sideCards {
			if time.Now().After(refresh.until) || refresh.scope.revision != s.revision {
				delete(s.sideCards, k)
			}
		}
		var buttons []obj
		if v.e == nil && len(v.r.Members) > 0 && len(s.sideCards) < 256 {
			if key == "" {
				key = id()
			}
			buttons = append(buttons, button(key, "side_refresh", "刷新进度", "default"))
			if v.r.Page > 0 {
				buttons = append(buttons, button(key, "side_prev", "上一页", "default"))
			}
			if v.r.Page+1 < v.r.Pages {
				buttons = append(buttons, button(key, "side_next", "下一页", "default"))
			}
		}
		body, _ = fitText(redact(body), cardMaxRunes, cardMaxBytes, "\n…（内容过长，请在 CodeBay 查看）")
		payload := buildCard("旁路查询 · 原任务继续执行", "blue", append(paragraphs(body), buttons...))
		if message != "" {
			if err := s.api.patch(s.ctx, message, payload); err != nil {
				// A missing message is the only unambiguous failure we retry as text.
				if err.Error() == "Feishu HTTP 404" {
					if _, ok := s.sideValid(sc); ok && engine.ValidResult(req, v.r) {
						_, _ = s.api.send(s.ctx, sc.chat, root, "text", obj{"text": body}, uuid(req.RequestID, "fallback"))
					}
				}
				return
			}
		} else {
			sent, err := s.api.send(s.ctx, sc.chat, root, "interactive", payload, uuid(req.RequestID, "answer"))
			if err != nil {
				return
			}
			message = sent.Data.ID
		}
		if _, ok := s.sideValid(sc); !ok {
			return
		}
		if len(buttons) > 0 {
			req.Kind = "progress"
			req.Question = ""
			req.Page = v.r.Page
			if v.r.Pages <= 1 && len(v.r.Members) == 1 && (req.Target != "" || req.MemberID != "" || v.r.Answer != "") {
				req.MemberID = v.r.Members[0].MemberID
				req.Target = ""
			}
			s.sideCards[key] = sideRefresh{scope: sc, request: req, message: message, root: root, until: time.Now().Add(10 * time.Minute)}
		}
	}()
	return nil
}
func (s *Service) refreshSide(v envelope, key, op string) error {
	t, ok := s.sideCards[key]
	c, u := v.Event.Context, v.Event.Operator
	if !ok || c == nil || u == nil || t.scope.tenant != v.Header.Tenant || t.scope.chat != c.OpenChatID || t.message != c.OpenMessageID || time.Now().After(t.until) {
		return denied
	}
	if u.OpenID != t.scope.who {
		b := s.destination(t.scope.channel, t.scope.tenant, t.scope.chat, u.OpenID)
		if b == nil || !b.can(u.OpenID, false) {
			return denied
		}
		return s.navigationReply(incoming{Chat: c.OpenChatID, Root: t.root, ID: v.Header.ID}, "请自行发送 /progress 查询进度。")
	}
	if _, ok := s.sideValid(t.scope); !ok {
		return denied
	}
	if err := v.Event.Message.start(); err != nil {
		return err
	}
	delete(s.sideCards, key)
	t.request.RequestID = uuid(v.Header.ID, "side-refresh")
	switch op {
	case "side_next":
		t.request.Page++
	case "side_prev":
		t.request.Page--
	}
	return s.launchSide(t.scope, t.request, t.root, t.message, key)
}
