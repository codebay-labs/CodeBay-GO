package feishu

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

// A selection only applies to unthreaded messages by one actor in one chat.
type selection struct {
	Channel, Topic string
	Private        bool
}

type choice struct{ id, name, detail string }

const noChoice = "未找到可用项，请检查名称、ID 和访问权限。"

func resolveChoice(items []choice, query string) (string, string) {
	var match string
	for _, item := range items {
		if item.id == query {
			return item.id, ""
		}
	}
	for _, item := range items {
		if strings.EqualFold(item.name, query) {
			if match != "" {
				return "", "名称重复，请使用完整 ID。"
			}
			match = item.id
		}
	}
	if match == "" {
		return "", noChoice
	}
	return match, ""
}

func (s *Service) available(cid, tenant, chat, who string) bool {
	b := s.destination(cid, tenant, chat, who)
	return b != nil && b.Chat == chat && b.Tenant == tenant && b.can(who, false)
}

func (s *Service) remember(key string, sel selection) error {
	if s.cfg.Selections == nil {
		s.cfg.Selections = map[string]selection{}
	}
	old := s.cfg.Selections[key]
	s.cfg.Selections[key] = sel
	if err := s.save(); err != nil {
		s.cfg.Selections[key] = old
		return err
	}
	return nil
}

func (s *Service) choices(tenant, chat, who string) ([]choice, error) {
	list, e := s.store.ListChannels()
	if e != nil {
		return nil, e
	}
	// Use the most recent topic activity for each project.
	for i := range list {
		for _, topic := range list[i].Topics {
			if topic.UpdatedAt.After(list[i].UpdatedAt) {
				list[i].UpdatedAt = topic.UpdatedAt
			}
		}
	}
	slices.SortStableFunc(list, func(a, b channels.Channel) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	var result []choice
	for _, ch := range list {
		if s.available(ch.ID, tenant, chat, who) {
			result = append(result, choice{ch.ID, ch.Name, ch.ProjectKey})
		}
	}
	return result, nil
}

func (s *Service) topicChoices(ch channels.Channel, b *binding) []choice {
	var result []choice
	for _, top := range ch.Topics {
		l := s.links(b)[top.ID]
		if top.Status != channels.TopicOpen || l != nil && (l.Detached || l.Paused || l.Channel != ch.ID) {
			continue
		}
		o := l.effective(b)
		if o.Enabled && o.Reply {
			result = append(result, choice{top.ID, top.Title, ""})
		}
	}
	return result
}

type menu struct {
	page                                             int
	query, input, title, summary, verb               string
	actor, message, channel, cmd, mode, tenant, chat string
	ids                                              map[string]bool
	until                                            time.Time
}

func (s *Service) navigationReply(m incoming, summary string) error {
	_, err := s.api.send(s.ctx, m.Chat, m.Root, "text", obj{"text": summary}, uuid(m.ID, "navigation"))
	return err
}
func (s *Service) showMenu(m incoming, summary string, items []choice, active, channel string) error {
	cmd, title := "/p", "选择项目"
	if channel != "" {
		cmd, title = "/t", "选择话题"
	}
	return s.sendMenu(m, summary, items, active, channel, cmd, title, "切换")
}
func (s *Service) navigate(tenant, who string, m incoming, key, cmd, arg string) error {
	projects, e := s.choices(tenant, m.Chat, who)
	if e != nil {
		return e
	}
	if len(projects) == 0 && s.personal(tenant, m.Chat, who) {
		return s.navigationReply(m, "暂无可用项目，请先在 CodeBay 创建频道。")
	}
	if len(projects) == 0 {
		return nil
	}
	sel := s.cfg.Selections[key]
	if cid, _ := resolveChoice(projects, sel.Channel); cid == "" || cid != sel.Channel {
		sel = selection{}
	}
	if sel.Channel == "" && len(projects) == 1 {
		sel.Channel = projects[0].id
	}
	showProjects := func(note string) error {
		if m.ChatType != "p2p" {
			note += "本群仅限已绑定项目，换项目前请先 /unbind。\n"
		}
		return s.showMenu(m, note+"项目 · /p 关键词或 ID 切换", projects, sel.Channel, "")
	}
	if cmd == "/help" {
		if m.ChatType != "p2p" {
			return s.navigationReply(m, "本群固定一个项目。/p 查看项目，/t 搜索话题，可在卡片上置顶，/new 描述 新建话题，/status 查看状态，/progress 查看成员进度，/btw @成员 问题 旁路提问，/unbind 确认解绑。群内请 @ 机器人。")
		}
		return s.navigationReply(m, "/p 或 /project 查看频道，后接关键词或 ID 切换\n/t 或 /topic 查看话题，后接关键词或 ID 切换，卡片可置顶或取消置顶\n/new 描述 新建话题\n/status 查看当前频道、话题和执行状态\n/progress [@成员] 查看进度\n/btw @成员 问题 旁路提问（不打断任务）\n管理员可用 /stop 停止、/retry 重试、/take @成员 转交\n群内请 @ 机器人。话题内回复以原话题为准。")
	}
	inThread := m.Root != "" || m.Thread != ""
	if inThread && (cmd == "/new" || cmd == "/status") {
		tid, l, b, known := s.route(tenant, m)
		if l != nil && b.can(who, false) && l.effective(b).Enabled {
			sel = selection{l.Channel, tid, b.Private}
		} else {
			// Feishu-native posts can have a root before CodeBay has ever created a thread.
			// Only explicit commands may use the group's unique destination in this case.
			if known || m.ChatType == "p2p" || len(projects) != 1 {
				return denied
			}
			cid, group := s.group(tenant, m.Chat)
			if group == nil || group.Private || cid != projects[0].id || s.conflictingGroup(cid, group) || !group.can(who, false) {
				return denied
			}
			sel = selection{Channel: cid}
		}
	}
	prefix := ""
	if cmd == "/p" || cmd == "/project" {
		if arg == "" {
			return showProjects("")
		}
		matches := filterChoices(projects, arg)
		if len(matches) != 1 {
			m.query = arg
			return showProjects("")
		}
		cid := matches[0].id
		if cid != sel.Channel {
			sel = selection{Channel: cid, Private: m.ChatType == "p2p"}
		}
		if e = s.remember(key, sel); e != nil {
			return e
		}
		arg = ""
		prefix = "当前频道 · "
	}
	if cmd == "/new" && !m.formTask {
		// Preserve the original /new <channel-id> <task> syntax.
		if first, rest, _ := strings.Cut(arg, " "); strings.HasPrefix(first, "ch-") || s.cfg.Bindings[first] != nil {
			if inThread && first != sel.Channel {
				return denied
			}
			if !s.available(first, tenant, m.Chat, who) {
				return showProjects("该频道不可用。\n")
			}
			sel = selection{Channel: first}
			arg = strings.TrimSpace(rest)
		}
	}
	if sel.Channel == "" {
		return showProjects("请先选择频道。\n")
	}
	ch, e := s.store.GetChannel(sel.Channel)
	if e != nil {
		return e
	}
	b := s.destination(ch.ID, tenant, m.Chat, who)
	links := s.links(b)
	if cmd == "/new" {
		if !b.Reply {
			return s.navigationReply(m, "此频道未开启追加任务。")
		}
		if arg == "" {
			return s.navigationReply(m, "使用 /new 任务描述 新建话题。")
		}
		if err := m.start(); err != nil {
			return err
		}
		top, e := s.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: arg})
		if e != nil {
			return e
		}
		s.links(b)[top.ID] = &link{Channel: ch.ID, Epoch: id()}
		if e = s.remember(key, selection{ch.ID, top.ID, b.Private}); e != nil {
			return e
		}
		if s.changed != nil {
			s.changed(ch.ID, top.ID)
		}
		return s.dispatch(top.ID, ch.ID, who, arg, nil, nil)
	}
	if cmd == "/status" {
		status := "当前频道 · " + clean(ch.Name) + " [" + ch.ID + "]"
		top, ok := ch.TopicByID(sel.Topic)
		l := links[sel.Topic]
		if !ok || l == nil || l.Channel != ch.ID || l.Detached || !l.effective(b).Enabled {
			status += "\n未选择可用话题，请用 /t 选择。"
		} else {
			state := "空闲"
			if top.Status == channels.TopicResolved {
				state = "已归档"
			} else if l.Paused || s.hub.IsTopicPaused(top.ID) {
				state = "已暂停"
			} else if s.hub.TopicRunningCount(ch.ID, top.ID) > 0 {
				state = "执行中"
			}
			for _, c := range s.cards {
				if c.Topic == top.ID && c.Epoch == l.Epoch && c.Operation == "input" {
					state = "等待审批或回答"
					break
				}
			}
			status += "\n当前话题 · " + clean(top.Title) + " [" + top.ID + "]\n" + state
		}
		return s.navigationReply(m, status)
	}
	topics := s.topicChoices(ch, b)
	showTopics := func(note string) error {
		title := prefix + clean(ch.Name) + " · /t 关键词或 ID · 置顶优先，最近活跃在前"
		if t, ok := ch.TopicByID(sel.Topic); ok {
			title += "\n当前话题 · " + truncateRunes(clean(t.Title), 48)
		} else {
			title += "\n尚未选择话题"
		}
		if len(topics) == 0 {
			title += "\n暂无可用话题。"
		}
		return s.showMenu(m, note+title, topics, sel.Topic, ch.ID)
	}
	if arg == "" {
		return showTopics("")
	}
	matches := filterChoices(topics, arg)
	if len(matches) != 1 {
		m.query = arg
		return showTopics("")
	}
	tid := matches[0].id
	if links[tid] == nil {
		cursor, e := s.store.MessageCursor(tid, time.Now().UnixMilli()+1)
		if e != nil {
			return e
		}
		links[tid] = &link{Channel: ch.ID, Epoch: id(), Floor: cursor, Cursor: cursor}
	}
	if e = s.remember(key, selection{ch.ID, tid, b.Private}); e != nil {
		return e
	}
	s.Notify(tid)
	top, _ := ch.TopicByID(tid)
	hint := "在主会话直接发送消息即可追加任务。"
	if m.ChatType == "p2p" {
		if groupLink := s.cfg.Links[tid]; groupLink != nil && !groupLink.Detached && !groupLink.Paused {
			hint += "\n此话题也在群聊中同步。私密任务请使用 /new 新建话题。"
		}
	} else {
		hint = "在群聊主窗口 @ 机器人发送消息即可追加任务，仅对你生效。"
	}
	return s.navigationReply(m, fmt.Sprintf("已切换到 [%s] %s\n%s\n话题内回复仍发往原话题。", clean(ch.Name), clean(top.Title), hint))
}
