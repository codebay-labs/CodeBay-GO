package feishu

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const pageSize = 5

// Prefer an exact ID or name over a substring. Ambiguous names stay selectable.
func filterChoices(items []choice, query string) []choice {
	if query == "" {
		return items
	}
	var exact, aliases, partial []choice
	q := strings.ToLower(query)
	for _, c := range items {
		if c.id == query {
			return []choice{c}
		}
		switch {
		case strings.EqualFold(c.name, query):
			exact = append(exact, c)
		case strings.EqualFold(c.detail, query):
			aliases = append(aliases, c)
		case strings.Contains(strings.ToLower(c.name), q) || strings.Contains(strings.ToLower(c.detail), q):
			partial = append(partial, c)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	if len(aliases) > 0 {
		return aliases
	}
	return partial
}

func (s *Service) setPinned(actor, cid, tid string, on bool) error {
	if s.cfg.Pins == nil {
		s.cfg.Pins = map[string]bool{}
	}
	key := uuid(actor, cid, tid)
	old := s.cfg.Pins[key]
	if old == on {
		return nil
	}
	if on {
		s.cfg.Pins[key] = true
	} else {
		delete(s.cfg.Pins, key)
	}
	if err := s.save(); err != nil {
		if old {
			s.cfg.Pins[key] = true
		} else {
			delete(s.cfg.Pins, key)
		}
		return err
	}
	return nil
}

func menuRow(cells ...obj) obj {
	cols := make([]obj, 0, len(cells))
	for i, cell := range cells {
		col := obj{"tag": "column", "width": "auto", "vertical_align": "center", "elements": []obj{cell}}
		if i == 0 {
			col["width"] = "weighted"
			col["weight"] = 1
		}
		cols = append(cols, col)
	}
	return obj{"tag": "column_set", "flex_mode": "none", "horizontal_spacing": "small", "columns": cols}
}

func (s *Service) menuCard(key string, m *menu, items []choice, active string) obj {
	m.ids = map[string]bool{}
	btn := func(op, label, style string) obj {
		m.ids[op] = true
		return button(key, op, label, style)
	}
	elems := []obj{paragraph(m.summary)}
	if m.input != "" {
		prompt, submit := "输入名称、关键词或 ID", "搜索"
		if m.input == "create" {
			prompt, submit = "输入新任务描述，提交后立即执行", "新建并执行"
		}
		send := btn("submit", submit, "primary")
		send["name"] = "submit"
		send["form_action_type"] = "submit"
		field := obj{"tag": "input", "name": "query", "required": true, "placeholder": plain(prompt)}
		elems = append(elems, obj{"tag": "form", "name": "navigation", "elements": []obj{field, send}}, btn("back", "返回列表", "default"))
		return buildCard(m.title, "blue", elems)
	}
	items = filterChoices(items, m.query)
	pinned := map[string]bool{}
	if m.cmd == "/t" && len(s.cfg.Pins) > 0 {
		// Stable partition preserves the store's recent activity order within each group.
		ordered := make([]choice, 0, len(items))
		for _, c := range items {
			if s.cfg.Pins[uuid(m.actor, m.channel, c.id)] {
				pinned[c.id] = true
				ordered = append(ordered, c)
			}
		}
		for _, c := range items {
			if !pinned[c.id] {
				ordered = append(ordered, c)
			}
		}
		items = ordered
	}
	pages := max(1, (len(items)+pageSize-1)/pageSize)
	m.page = max(0, min(m.page, pages-1))
	start := m.page * pageSize
	if m.query != "" {
		elems = append(elems, menuRow(paragraph(fmt.Sprintf("搜索「%s」 · %d 项", truncateRunes(clean(m.query), 40), len(items))), btn("clear", "全部", "default")))
	}
	if len(items) == 0 {
		elems = append(elems, paragraph("没有匹配项"))
	}
	counts := map[string]int{}
	for _, item := range items {
		counts[truncateRunes(item.name, 48)]++
	}
	for _, c := range items[start:min(start+pageSize, len(items))] {
		label := truncateRunes(clean(c.name), 48)
		if c.detail != "" {
			label += " · " + truncateRunes(clean(c.detail), 32)
		}
		if counts[truncateRunes(c.name, 48)] > 1 {
			label += " · " + c.id[max(0, len(c.id)-6):]
		}
		if pinned[c.id] {
			label = "📌 " + label
		}
		if c.id == active {
			label = "✓ " + label
		}
		row := []obj{paragraph(label)}
		if m.cmd == "/t" {
			if pinned[c.id] {
				row = append(row, btn("unpin:"+c.id, "取消置顶", "default"))
			} else {
				row = append(row, btn("pin:"+c.id, "置顶", "default"))
			}
		}
		if c.id == active && m.cmd == "/p" {
			row = append(row, btn(c.id, "查看话题", "default"))
		} else if c.id == active {
			row = append(row, paragraph("当前"))
		} else {
			row = append(row, btn(c.id, m.verb, "primary"))
		}
		elems = append(elems, menuRow(row...))
	}
	if pages > 1 {
		nav := []obj{paragraph(fmt.Sprintf("第 %d / %d 页 · 共 %d 项", m.page+1, pages, len(items)))}
		if m.page > 0 {
			nav = append(nav, btn("prev", "上一页", "default"))
		}
		if m.page+1 < pages {
			nav = append(nav, btn("next", "下一页", "default"))
		}
		elems = append(elems, menuRow(nav...))
	}
	if m.cmd != "/unbind" {
		label := "搜索项目"
		if m.cmd == "/t" {
			label = "搜索话题"
		}
		tools := []obj{btn("search", label, "default")}
		if m.cmd == "/t" {
			tools = append(tools, btn("create", "新建话题", "default"))
		}
		elems = append(elems, menuRow(tools...))
	}
	return buildCard(m.title, "blue", elems)
}

func (s *Service) sendMenu(m incoming, summary string, items []choice, active, channel, cmd, title, verb string) error {
	for k, v := range s.menus {
		if time.Now().After(v.until) {
			delete(s.menus, k)
		}
	}
	chat, root, actor := m.Chat, m.Root, m.actor
	if cmd == "bind" {
		owner := s.cfg.Personal
		if owner == nil || owner.Tenant != m.tenant {
			return denied
		}
		chat, root = owner.Chat, ""
		actor = uuid(s.cfg.App, owner.Tenant, chat, owner.Owner)
	}
	key := uuid(m.ID, m.actor, cmd)
	entry := menu{tenant: m.tenant, chat: m.Chat, actor: actor, cmd: cmd, channel: channel, mode: m.ChatType, until: time.Now().Add(15 * time.Minute), summary: summary, title: title, verb: strings.TrimSpace(verb), query: m.query}
	payload := s.menuCard(key, &entry, items, active)
	r, err := s.api.send(s.ctx, chat, root, "interactive", payload, key)
	if err != nil {
		return err
	}
	entry.message = r.Data.ID
	s.menus[key] = entry
	return nil
}

// Recheck permissions and available choices on every click, even for old cards.
func (s *Service) menuAction(v envelope, key string, entry menu, op string) error {
	c, u := v.Event.Context, v.Event.Operator
	tenant, who := v.Header.Tenant, u.OpenID
	actor := uuid(v.Header.App, tenant, c.OpenChatID, who)
	if entry.actor != actor || entry.message != c.OpenMessageID || !time.Now().Before(entry.until) || !entry.ids[op] {
		return denied
	}
	m := incoming{ID: v.Header.ID, Chat: c.OpenChatID, ChatType: entry.mode, actor: actor, tenant: tenant, claim: v.Event.Message.claim}
	sel := s.cfg.Selections[actor]
	var items []choice
	var err error
	active := ""
	switch entry.cmd {
	case "unbind":
		return s.bindingAction(v, entry, op)
	case "bind":
		if !s.personal(tenant, m.Chat, who) {
			return denied
		}
		if _, b := s.group(tenant, entry.chat); b != nil {
			return denied
		}
		items, err = s.freeProjects()
	case "/p":
		items, err = s.choices(tenant, m.Chat, who)
		active = sel.Channel
		if len(items) == 0 {
			return denied
		}
	case "/t":
		if !s.available(entry.channel, tenant, m.Chat, who) {
			return denied
		}
		if sel.Channel != entry.channel {
			projects, e := s.choices(tenant, m.Chat, who)
			if e != nil {
				return e
			}
			if sel.Channel != "" || len(projects) != 1 || projects[0].id != entry.channel {
				return denied
			}
		}
		ch, e := s.store.GetChannel(entry.channel)
		if e != nil {
			return e
		}
		items = s.topicChoices(ch, s.destination(entry.channel, tenant, m.Chat, who))
		active = sel.Topic
	default:
		return denied
	}
	if err != nil {
		return err
	}
	valid := func(id string) bool { return slices.ContainsFunc(items, func(c choice) bool { return c.id == id }) }
	switch op {
	case "next":
		entry.page++
	case "prev":
		entry.page--
	case "clear":
		entry.query = ""
		entry.page = 0
	case "search", "create":
		entry.input = op
	case "back":
		entry.input = ""
	case "submit":
		text, _ := v.Event.Action.FormValue["query"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return denied
		}
		if entry.input == "create" && entry.cmd == "/t" {
			// Form text is a task description, never a channel override.
			m.formTask = true
			delete(s.menus, key)
			if err := s.navigate(tenant, who, m, actor, "/new", text); err != nil {
				return err
			}
			if err := s.api.patch(s.ctx, entry.message, card("话题已创建", "green", "已提交任务，请在新话题中查看结果。")); err != nil {
				s.lastErr = err.Error()
			}
			return nil
		}
		if entry.input != "search" {
			return denied
		}
		entry.query = text
		entry.page = 0
		entry.input = ""
		if matches := filterChoices(items, text); len(matches) == 1 && entry.cmd != "bind" {
			return s.navigate(tenant, who, m, actor, entry.cmd, matches[0].id)
		}
	default:
		if prefix, tid, ok := strings.Cut(op, ":"); ok && (prefix == "pin" || prefix == "unpin") {
			if entry.cmd != "/t" || !valid(tid) {
				return denied
			}
			if err := s.setPinned(actor, entry.channel, tid, prefix == "pin"); err != nil {
				return err
			}
			entry.page = 0
		} else {
			if entry.cmd == "bind" {
				return s.bindingAction(v, entry, op)
			}
			if !valid(op) {
				return denied
			}
			return s.navigate(tenant, who, m, actor, entry.cmd, op)
		}
	}
	// Rotate the token so delayed callbacks cannot advance the next page twice.
	next := id()
	payload := s.menuCard(next, &entry, items, active)
	if err = s.api.patch(s.ctx, entry.message, payload); err != nil {
		return err
	}
	delete(s.menus, key)
	s.menus[next] = entry
	return nil
}
