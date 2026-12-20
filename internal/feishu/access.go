package feishu

import (
	"errors"
	"strings"
	"time"
)

func defaultAccess() options {
	return options{Enabled: true, Approve: true, Ask: true, Reply: true, Control: true, Notify: true}
}

// Keep the personal inbox independent from group ownership and thread cursors.
func (s *Service) initAccess() {
	if s.cfg.DirectLinks == nil {
		s.cfg.DirectLinks = map[string]*link{}
	}
	if s.cfg.Links == nil {
		s.cfg.Links = map[string]*link{}
	}
	if s.cfg.Bindings == nil {
		s.cfg.Bindings = map[string]*binding{}
	}
	// Never infer an all-project owner from conflicting legacy identities.
	var candidate *binding
	conflict := false
	for _, b := range s.cfg.Bindings {
		if !b.Private || !b.Enabled {
			continue
		}
		if candidate != nil && (candidate.Owner != b.Owner || candidate.Chat != b.Chat || candidate.Tenant != b.Tenant) {
			conflict = true
		}
		candidate = b
	}
	if s.cfg.Personal == nil && !conflict && candidate != nil {
		b := candidate
		if b.Tenant != "" && b.Owner != "" && b.Chat != "" {
			s.cfg.Personal = &binding{Private: true, Tenant: b.Tenant, Chat: b.Chat, Owner: b.Owner, Since: b.Since, options: defaultAccess()}
		}
	}
	if b := s.cfg.Personal; b != nil {
		k := uuid(s.cfg.App, b.Tenant, b.Chat, b.Owner)
		if sel, ok := s.cfg.Selections[k]; ok {
			sel.Private = true
			s.cfg.Selections[k] = sel
		}
	}
	// Keep legacy duplicate assignments visible for cleanup, but stop all routing.
	for cid, b := range s.cfg.Bindings {
		if !b.Private {
			if s.conflictingGroup(cid, b) {
				b.Enabled = false
			}
			continue
		}
		for tid, l := range s.cfg.Links {
			if l.Channel != cid {
				continue
			}
			if s.personal(b.Tenant, b.Chat, b.Owner) {
				if l.Override == nil {
					opts := b.options
					l.Override = &opts
				}
				s.cfg.DirectLinks[tid] = l
			}
			delete(s.cfg.Links, tid)
		}
		delete(s.cfg.Bindings, cid)
	}
}
func (s *Service) personal(tenant, chat, who string) bool {
	b := s.cfg.Personal
	return b != nil && b.Owner == who && b.Tenant == tenant && b.Chat == chat && who != ""
}
func (s *Service) owner(tenant, who string) bool {
	b := s.cfg.Personal
	return b != nil && b.Owner == who && b.Tenant == tenant && who != ""
}
func (s *Service) links(b *binding) map[string]*link {
	if b != nil && b == s.cfg.Personal {
		return s.cfg.DirectLinks
	}
	return s.cfg.Links
}
func (s *Service) destination(cid, tenant, chat, who string) *binding {
	if s.personal(tenant, chat, who) {
		return s.cfg.Personal
	}
	return s.cfg.Bindings[cid]
}
func (s *Service) group(tenant, chat string) (string, *binding) {
	for cid, b := range s.cfg.Bindings {
		if b.Tenant == tenant && b.Chat == chat {
			return cid, b
		}
	}
	return "", nil
}

func (s *Service) conflictingGroup(cid string, b *binding) bool {
	for other, v := range s.cfg.Bindings {
		if other != cid && !v.Private && v.Tenant == b.Tenant && v.Chat == b.Chat {
			return true
		}
	}
	return false
}

func (s *Service) freeProjects() ([]choice, error) {
	list, err := s.store.ListChannels()
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, ch := range list {
		if s.cfg.Bindings[ch.ID] != nil && ch.ProjectKey != "" {
			used[ch.ProjectKey] = true
		}
	}
	var out []choice
	for _, ch := range list {
		if s.cfg.Bindings[ch.ID] == nil && !used[ch.ProjectKey] {
			out = append(out, choice{ch.ID, ch.Name, ch.ProjectKey})
		}
	}
	return out, nil
}
func (s *Service) bindGroup(tenant, chat, who, cid string) error {
	if _, b := s.group(tenant, chat); b != nil {
		return denied
	}
	choices, err := s.freeProjects()
	if err != nil {
		return err
	}
	for _, c := range choices {
		if c.id == cid {
			s.revision++
			s.cfg.Bindings[cid] = &binding{Tenant: tenant, Chat: chat, Owner: who, Since: time.Now().UnixMilli(), options: defaultAccess()}
			if err = s.save(); err != nil {
				delete(s.cfg.Bindings, cid)
				s.refreshAllowed()
				return err
			}
			s.invalidateMenus(tenant, chat)
			return nil
		}
	}
	return denied
}
func (s *Service) invalidateMenus(tenant, chat string) {
	for key, m := range s.menus {
		if m.chat == chat && m.tenant == tenant {
			delete(s.menus, key)
		}
	}
}
func (s *Service) unbindGroup(cid string) error {
	b := s.cfg.Bindings[cid]
	if b == nil {
		return denied
	}
	s.revision++
	oldLinks, oldSelections := s.cfg.Links, s.cfg.Selections
	s.cfg.Links = map[string]*link{}
	for tid, l := range oldLinks {
		if l.Channel != cid {
			s.cfg.Links[tid] = l
		}
	}
	s.cfg.Selections = map[string]selection{}
	for k, sel := range oldSelections {
		if sel.Channel != cid || sel.Private {
			s.cfg.Selections[k] = sel
		}
	}
	delete(s.cfg.Bindings, cid)
	if err := s.save(); err != nil {
		s.cfg.Bindings[cid] = b
		s.cfg.Links = oldLinks
		s.cfg.Selections = oldSelections
		s.refreshAllowed()
		return err
	}
	for k, c := range s.cards {
		if l := oldLinks[c.Topic]; l != nil && l.Channel == cid && c.Epoch == l.Epoch {
			delete(s.cards, k)
		}
	}
	s.invalidateMenus(b.Tenant, b.Chat)
	return nil
}
func (s *Service) requestIdentity(tenant, who string, m incoming) error {
	if s.cfg.Personal != nil {
		return s.navigationReply(m, "此机器人已有授权账号。")
	}
	if time.Now().After(s.accessRequest.Until) || s.accessRequest.Owner == who {
		s.accessRequest = pairing{Private: true, Owner: who, Tenant: tenant, Chat: m.Chat, Until: time.Now().Add(5 * time.Minute)}
	}
	return s.navigationReply(m, "请在 CodeBay → 设置 → IM 设置 → 飞书中刷新并确认本人身份。确认一次后，使用 /p 和 /t 自由切换，无需绑定项目。")
}
func (s *Service) groupPrompt(tenant, who string, m incoming, cmd string) error {
	cid, b := s.group(tenant, m.Chat)
	if b == nil {
		if !s.owner(tenant, who) {
			_, err := s.api.send(s.ctx, m.Chat, m.Root, "interactive", card("本群尚未绑定项目", "blue", "请由 CodeBay 使用者先私聊机器人确认身份，再在本群 @ 机器人选择项目。"), uuid(m.ID, "setup"))
			return err
		}
		items, err := s.freeProjects()
		if err != nil {
			return err
		}
		if len(items) == 0 {
			_, err := s.api.send(s.ctx, m.Chat, m.Root, "interactive", card("暂无可绑定的项目", "blue", "请先新建频道，或在原群发送 /unbind 解绑。"), uuid(m.ID, "empty"))
			return err
		}
		// Topic groups cannot display recipient-only cards. Keep the project list in DM.
		ref := strings.ToUpper(uuid(m.Chat, m.ID)[:6])
		_, err = s.api.send(s.ctx, m.Chat, m.Root, "interactive", card("绑定项目 · "+ref, "blue", "本群尚未绑定项目。请在机器人私聊里选择项目，核对卡片编号 "+ref+"。有效期 15 分钟。"), uuid(m.ID, "group-prompt"))
		if err != nil {
			return err
		}
		return s.sendMenu(m, "请核对目标群内的编号 "+ref+"。绑定后，群内可查看所选项目的话题列表和已同步的消息。", items, "", "", "bind", "为群聊绑定项目 · "+ref, "绑定 ")
	}
	if s.conflictingGroup(cid, b) {
		return s.navigationReply(m, "该群存在多个旧绑定。请在 CodeBay → 设置 → IM 设置 → 飞书中解绑多余项目后再启用。")
	}
	if !b.can(who, true) && !s.owner(tenant, who) {
		return denied
	}
	ch, err := s.store.GetChannel(cid)
	if err != nil {
		return err
	}
	if cmd == "/unbind" {
		return s.sendMenu(m, "解绑将停止本群同步，保留 CodeBay 项目和话题。", []choice{{cid, ch.Name, ch.ProjectKey}}, "", "", "unbind", "确认解除群绑定", "确认解绑 ")
	}
	return s.navigationReply(m, "本群已绑定 "+clean(ch.Name)+" · "+clean(ch.ProjectKey)+"。使用 /t 切换话题，切换项目前请先 /unbind。")
}
func (s *Service) bindingAction(v envelope, entry menu, cid string) error {
	u, c := v.Event.Operator, v.Event.Context
	tenant := v.Header.Tenant
	m := incoming{Chat: entry.chat, ChatType: entry.mode, ID: v.Header.ID, actor: uuid(v.Header.App, tenant, entry.chat, u.OpenID), tenant: tenant}
	if entry.mode == "p2p" {
		return denied
	}
	current, b := s.group(tenant, m.Chat)
	if entry.cmd == "bind" {
		if !s.personal(tenant, c.OpenChatID, u.OpenID) {
			return denied
		}
		if b != nil {
			return s.navigationReply(incoming{Chat: c.OpenChatID, ID: v.Header.ID}, "该群已绑定项目，请先在群内 /unbind。")
		}
		if err := v.Event.Message.start(); err != nil {
			return err
		}
		if err := s.bindGroup(tenant, m.Chat, u.OpenID, cid); err != nil {
			if errors.Is(err, denied) {
				return s.groupPrompt(tenant, u.OpenID, m, "/bind")
			}
			return err
		}
		s.audit(u.OpenID, cid, "bind")
		ch, err := s.store.GetChannel(cid)
		if err != nil {
			return err
		}
		if err = s.remember(m.actor, selection{Channel: cid}); err != nil {
			return err
		}
		return s.navigationReply(m, "本群已绑定 "+clean(ch.Name)+" · "+clean(ch.ProjectKey)+"。请 @ 机器人发送 /t 选择话题，或 /new 任务描述 新建话题。发送 /unbind 可解绑。")
	}
	if c.OpenChatID != m.Chat || b == nil || current != cid || (!b.can(u.OpenID, true) && !s.owner(tenant, u.OpenID)) {
		return denied
	}
	if err := v.Event.Message.start(); err != nil {
		return err
	}
	if err := s.unbindGroup(cid); err != nil {
		return err
	}
	s.audit(u.OpenID, cid, "unbind")
	return s.navigationReply(m, "本群已解绑。再次 @ 机器人即可选择未绑定的项目。")
}
func isBindingCommand(words []string) bool {
	return len(words) == 1 && (strings.EqualFold(words[0], "/bind") || strings.EqualFold(words[0], "/unbind"))
}
