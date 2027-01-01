package feishu

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

type identity struct {
	Open string `json:"open_id"`
}
type incoming struct {
	query    string
	formTask bool
	tenant   string
	claim    func() error
	actor    string
	ID       string `json:"message_id"`
	Chat     string `json:"chat_id"`
	ChatType string `json:"chat_type"`
	Root     string `json:"root_id"`
	Parent   string `json:"parent_id"`
	Thread   string `json:"thread_id"`
	Kind     string `json:"message_type"`
	Content  string
	Mentions []struct {
		Key string
		ID  identity
	}
}

func (m incoming) start() error {
	if m.claim != nil {
		return m.claim()
	}
	return nil
}

type envelope struct {
	Header struct {
		App    string `json:"app_id"`
		ID     string `json:"event_id"`
		Tenant string `json:"tenant_key"`
		Kind   string `json:"event_type"`
	}
	Event struct {
		Sender struct {
			ID     identity `json:"sender_id"`
			Kind   string   `json:"sender_type"`
			Tenant string   `json:"tenant_key"`
		}
		Message incoming
		callback.CardActionTriggerRequest
	}
}

var denied = errors.New("unauthorized or stale interaction")

func (b *binding) can(actor string, admin bool) bool {
	return actor != "" && b.Enabled && (actor == b.Owner || slices.Contains(strings.Fields(b.Admins), actor) || !admin && slices.Contains(strings.Fields(b.Editors), actor))
}

// known is true even if a paused or conflicting thread cannot be routed.
func (s *Service) route(tenant string, m incoming) (string, *link, *binding, bool) {
	known := false
	links := s.cfg.Links
	if m.ChatType == "p2p" {
		links = s.cfg.DirectLinks
	}
	for topic, l := range links {
		b := s.cfg.Bindings[l.Channel]
		if m.ChatType == "p2p" {
			b = s.cfg.Personal
		}
		if b == nil || b.Chat != m.Chat || b.Tenant != tenant {
			continue
		}
		if (m.Root != "" && m.Root == l.Root) || (m.Thread != "" && m.Thread == l.Thread) {
			known = true
		}
		if !b.Enabled || l.Paused || l.Detached || l.Root == "" {
			continue
		}
		if m.Root != "" && l.Root != m.Root || m.Thread != "" && l.Thread != "" && m.Thread != l.Thread {
			continue
		}
		if m.Root == l.Root || m.Thread != "" && m.Thread == l.Thread {
			return topic, l, b, true
		}
	}
	return "", nil, nil, known
}
func (s *Service) handle(v envelope) error {
	if v.Header.App != s.cfg.App || v.Header.Tenant == "" {
		return denied
	}
	if v.Header.Kind == "card.action.trigger" {
		return s.action(v)
	}
	sender, m := v.Event.Sender, v.Event.Message
	who := sender.ID.Open
	private := m.ChatType == "p2p"
	if sender.Kind != "user" || who == "" || m.Chat == "" || (!private && m.ChatType != "group" && m.ChatType != "topic_group") || sender.Tenant != "" && sender.Tenant != v.Header.Tenant {
		return denied
	}
	var body struct {
		Text  string
		File  string `json:"file_key"`
		Image string `json:"image_key"`
		Name  string `json:"file_name"`
	}
	if err := json.Unmarshal([]byte(m.Content), &body); err != nil {
		return err
	}
	at := false
	var images []string
	if m.Kind == "post" {
		var post struct {
			Title   string
			Content [][]struct {
				Tag, Text string
				User      string `json:"user_id"`
				Image     string `json:"image_key"`
			}
		}
		if err := json.Unmarshal([]byte(m.Content), &post); err != nil {
			return err
		}
		var lines []string
		if post.Title != "" {
			lines = append(lines, post.Title)
		}
		for _, row := range post.Content {
			var line strings.Builder
			for _, element := range row {
				switch element.Tag {
				case "text", "a":
					line.WriteString(element.Text)
				case "code_block":
					line.WriteString("\x60\x60\x60\n" + element.Text + "\n\x60\x60\x60")
				case "at":
					if element.User == s.api.bot && s.api.bot != "" {
						at = true
					} else {
						line.WriteString(element.User)
					}
				case "img":
					images = append(images, element.Image)
				}
			}
			lines = append(lines, line.String())
		}
		body.Text = strings.Join(lines, "\n")
		if len(images) == 0 {
			m.Kind = "text"
		} else {
			m.Kind = "image"
		}
	}
	for _, mention := range m.Mentions {
		if mention.ID.Open == s.api.bot && s.api.bot != "" {
			at = true
			body.Text = strings.ReplaceAll(body.Text, mention.Key, "")
		}
	}
	text := strings.TrimSpace(body.Text)
	// Private chats have no bot mention. Keep explicit addressing for group commands.
	addressed := private || at
	words := strings.Fields(strings.Trim(strings.TrimSpace(text), "`"))
	m.tenant = v.Header.Tenant
	m.actor = uuid(v.Header.App, v.Header.Tenant, m.Chat, who)
	if m.Kind == "text" && len(words) > 1 && words[0] == "/bind" {
		q := &s.pending
		if q.Code == "" || !time.Now().Before(q.Until) {
			return nil
		}
		if !addressed {
			q.Issue = "mention"
			return nil
		}
		if len(words) != 2 || words[1] != q.Code {
			q.Issue = "mismatch"
			return nil
		}
		q.Chat = m.Chat
		q.Tenant = v.Header.Tenant
		q.Owner = who
		q.Private = private
		q.Code = ""
		q.Issue = ""
		s.lastErr = ""
		return nil
	}
	key := m.actor
	if private && !s.personal(m.tenant, m.Chat, who) {
		return s.requestIdentity(m.tenant, who, m)
	}
	if private && isBindingCommand(words) {
		return s.navigationReply(m, "私聊无需绑定。发送 /p 切换项目，/t 切换话题。群聊绑定和解绑请在目标群内进行。")
	}
	if !private && addressed {
		_, group := s.group(m.tenant, m.Chat)
		if group == nil || isBindingCommand(words) || !group.Enabled {
			cmd := ""
			if len(words) > 0 {
				cmd = strings.ToLower(words[0])
			}
			return s.groupPrompt(m.tenant, who, m, cmd)
		}
	}
	if m.Kind == "text" && len(images) == 0 {
		if cmd, ok := progressShortcut(text); ok {
			return s.handleSideQuery(v, m, who, addressed, cmd, "", false)
		}
	}
	if cmd, recognized, problem := channels.ParseSideCommand(text); recognized {
		// A legacy /btw command must not become a new task (even if the
		// parser normalizes its text into a progress query).
		if len(words) > 0 && strings.EqualFold(words[0], "/btw") {
			cmd.Kind = "btw"
		}
		return s.handleSideQuery(v, m, who, addressed, cmd, problem, len(images) > 0 || m.Kind != "text")
	}
	if m.Kind == "text" && len(words) > 0 {
		cmd := strings.ToLower(words[0])
		switch cmd {
		case "/project", "/p", "/topic", "/t", "/new", "/help", "/status":
			if !addressed {
				return nil
			}
			arg := strings.TrimSpace(strings.TrimPrefix(strings.Trim(text, "`"), words[0]))
			return s.navigate(v.Header.Tenant, who, m, key, cmd, arg)
		}
	}
	tid, l, b, known := s.route(v.Header.Tenant, m)
	mainChat := !known && m.Root == "" && (!private || m.Thread == "") && addressed
	if mainChat {
		sel := s.cfg.Selections[key]
		if s.available(sel.Channel, v.Header.Tenant, m.Chat, who) {
			tid = sel.Topic
			b = s.destination(sel.Channel, m.tenant, m.Chat, who)
			l = s.links(b)[tid]
			if l == nil || l.Channel != sel.Channel || l.Detached || l.Paused {
				return s.navigate(v.Header.Tenant, who, m, key, "/t", "")
			}
		} else {
			return s.navigate(v.Header.Tenant, who, m, key, "/t", "")
		}
	}
	if l == nil || !b.can(who, false) {
		return nil
	}
	o := l.effective(b)
	if !o.Enabled || !o.Reply || !addressed && !o.Free {
		if mainChat {
			return s.navigate(v.Header.Tenant, who, m, key, "/t", "")
		}
		return nil
	}
	top, e := s.store.GetTopic(tid)
	if e != nil || top.ChannelID != l.Channel || top.Status != channels.TopicOpen {
		if mainChat {
			return s.navigate(v.Header.Tenant, who, m, key, "/t", "")
		}
		return denied
	}
	if m.Kind == "text" {
		if text == "/stop" || text == "/retry" || strings.HasPrefix(text, "/take ") {
			if !b.can(who, true) || !o.Control {
				return denied
			}
			op := strings.TrimPrefix(text, "/")
			if strings.HasPrefix(op, "take ") {
				ch, e := s.store.GetChannel(l.Channel)
				if e != nil {
					return e
				}
				member, ok := ch.MemberByHandle(strings.TrimPrefix(strings.TrimSpace(op[5:]), "@"))
				if !ok {
					return denied
				}
				op = "take:" + member.ID
			}
			if err := m.start(); err != nil {
				return err
			}
			return s.control(tid, l, op, who)
		}
		if err := m.start(); err != nil {
			return err
		}
		return s.dispatch(tid, l.Channel, who, text, nil, nil)
	}
	if !o.Files || m.Kind != "file" && m.Kind != "image" {
		return nil
	}
	download := func(resource string) ([]byte, error) {
		if resource == "" || strings.ContainsAny(resource, "/\\") || resource == ".." || resource == "." {
			return nil, denied
		}
		return s.api.request(s.ctx, "GET", "/open-apis/im/v1/messages/"+url.PathEscape(m.ID)+"/resources/"+url.PathEscape(resource)+"?type="+m.Kind, "", nil, true)
	}
	if m.Kind == "file" {
		data, e := download(body.File)
		if e != nil {
			return e
		}
		if err := m.start(); err != nil {
			return err
		}
		if e = s.hub.PublishInboundFile(tid, body.Name, data, "feishu"); e != nil {
			return e
		}
		return s.dispatch(tid, l.Channel, who, "已上传共享文件："+body.Name, nil, nil)
	}
	if len(images) == 0 {
		images = []string{body.Image}
	}
	if len(images) > 10 {
		return errors.New("too many images")
	}
	var incoming []acp.Image
	total := 0
	for _, image := range images {
		data, e := download(image)
		if e != nil {
			return e
		}
		total += len(data)
		mime := http.DetectContentType(data)
		if !strings.HasPrefix(mime, "image/") || total > 10<<20 {
			return errors.New("invalid image or total size exceeds 10 MiB")
		}
		incoming = append(incoming, acp.Image{MimeType: mime, Data: base64.StdEncoding.EncodeToString(data)})
	}
	if err := m.start(); err != nil {
		return err
	}
	return s.dispatch(tid, l.Channel, who, text, incoming, nil)
}
func (s *Service) dispatch(tid, cid, who, text string, images []acp.Image, members []string) error {
	s.audit(who, tid, "message")
	_, e := s.hub.SendExternalMessage(s.ctx, channels.InboundMessage{ChannelID: cid, TopicID: tid, Source: "feishu", SenderID: who, SenderName: "飞书用户", Text: text, Images: images, Members: members})
	return e
}
func (s *Service) control(tid string, l *link, op, who string) error {
	running := s.hub.TopicRunningCount(l.Channel, tid) > 0
	if op == "stop" && running {
		s.hub.CancelTopic(l.Channel, tid)
		s.audit(who, tid, op)
		return nil
	}
	if running || l.LastUser <= l.Floor {
		return denied
	}
	later, err := s.store.ListTopicMessagesAfter(tid, l.LastUser)
	if err != nil {
		return err
	}
	for _, m := range later {
		if isHumanMessage(m) {
			return denied
		}
	}
	var targets []string
	if strings.HasPrefix(op, "take:") {
		ch, e := s.store.GetChannel(l.Channel)
		if e != nil {
			return e
		}
		m, ok := ch.MemberByID(op[5:])
		if !ok || !m.Enabled {
			return denied
		}
		targets = []string{m.ID}
	} else if op != "retry" {
		return denied
	}
	msg, e := s.store.TopicMessage(tid, l.LastUser)
	if e != nil {
		return e
	}
	if msg.SenderType != channels.SenderUser && msg.SenderType != channels.SenderExternal {
		return denied
	}
	s.audit(who, tid, op)
	return s.dispatch(tid, l.Channel, who, msg.Text, msg.Images, targets)
}
func (s *Service) action(v envelope) error {
	a, c, u := v.Event.Action, v.Event.Context, v.Event.Operator
	if a == nil || c == nil || u == nil || u.TenantKey != nil && *u.TenantKey != v.Header.Tenant {
		return denied
	}
	key, _ := a.Value["key"].(string)
	op, _ := a.Value["op"].(string)
	if op == "side_refresh" || op == "side_next" || op == "side_prev" {
		return s.refreshSide(v, key, op)
	}
	if menu, ok := s.menus[key]; ok {
		return s.menuAction(v, key, menu, op)
	}
	t, ok := s.cards[key]
	if !ok || t.Message != c.OpenMessageID {
		return denied
	}
	var b *binding
	if s.personal(v.Header.Tenant, c.OpenChatID, u.OpenID) {
		b = s.cfg.Personal
	}
	l := s.links(b)[t.Topic]
	if l == nil || l.Epoch != t.Epoch || l.Paused || l.Detached {
		return denied
	}
	if b == nil {
		b = s.cfg.Bindings[l.Channel]
	}
	if b == nil || b.Chat != c.OpenChatID || b.Tenant != v.Header.Tenant || !b.can(u.OpenID, true) {
		return denied
	}
	o := l.effective(b)
	top, e := s.store.GetTopic(t.Topic)
	if !o.Enabled || e != nil || top.ChannelID != l.Channel || top.Status != channels.TopicOpen {
		return denied
	}
	if t.Operation == "control" {
		last, e := s.store.MessageCursor(t.Topic, time.Now().UnixMilli()+1)
		if e != nil || !o.Control || last != t.Version {
			return denied
		}
		if err := v.Event.Message.start(); err != nil {
			return err
		}
		if e = s.control(t.Topic, l, op, u.OpenID); e != nil {
			return e
		}
		delete(s.cards, key)
		l.Status = ""
		s.Notify(t.Topic)
		return nil
	}
	p := t.Input
	if s.agents == nil || !s.hub.IsActiveAttempt(p.ID, p.Attempt) || !time.Now().Before(p.Expires) || s.hub.IsTopicPaused(t.Topic) {
		return denied
	}
	found := false
	for _, head := range s.agents.PendingInputs(p.ID) {
		if key == s.inputKey(l, head) {
			found = true
		}
	}
	if !found {
		return denied
	}
	label := "已拒绝"
	switch {
	case p.Permission != nil && o.Approve && (op == "allow_once" || op == "reject_once"):
		req := p.Permission
		if op == "allow_once" {
			body := req.ToolCall.Title + "\n" + string(req.ToolCall.RawInput)
			if clean(body) != body || len(req.ToolCall.RawInput) == 0 {
				return denied
			}
			label = "已允许一次"
		}
		option := ""
		for _, choice := range req.Options {
			if choice.Kind == op {
				option = choice.OptionID
				break
			}
		}
		if option == "" {
			return denied
		}
		if err := v.Event.Message.start(); err != nil {
			return err
		}
		_, e = s.agents.Approve(s.ctx, encode(acpservice.ApproveParams{ID: p.ID, RequestID: p.RequestID, OptionID: option}))
	case p.Question != nil && o.Ask && (op == "answer" || op == "decline"):
		params := acpservice.ElicitParams{ID: p.ID, RequestID: p.RequestID, Action: "decline"}
		if op == "answer" {
			params.Action = "accept"
			params.Content, e = answers(p.Question.RequestedSchema, a.FormValue)
			if e != nil {
				return e
			}
			label = "已提交回答"
		}
		if err := v.Event.Message.start(); err != nil {
			return err
		}
		_, e = s.agents.Elicit(s.ctx, encode(params))
	default:
		return denied
	}
	if e != nil {
		return e
	}
	s.audit(u.OpenID, t.Topic, op)
	delete(s.cards, key)
	s.Notify(t.Topic)
	if e = s.api.patch(s.ctx, t.Message, card(label, "green", fmt.Sprint("飞书 · ", time.Now().Format(time.DateTime)))); e != nil {
		return fmt.Errorf("操作已执行，卡片更新失败：%w", e)
	}
	delete(l.OpenCards, key)
	return s.save()
}
