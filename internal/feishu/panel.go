package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RPC dispatches Feishu configuration and binding operations over the daemon RPC channel.
func (s *Service) RPC(ctx context.Context, raw json.RawMessage) (any, error) {
	var cmd command
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &cmd); err != nil {
			return nil, fmt.Errorf("malformed feishu rpc params: %w", err)
		}
	}
	if cmd.Op == "" {
		cmd.Op = "view"
	}
	if cmd.Op == "begin" || cmd.Op == "poll" || cmd.Op == "test" || cmd.Op == "save" {
		s.setupMu.Lock()
		defer s.setupMu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch cmd.Op {
	case "channel", "topic", "inherit", "pause", "resume", "detach", "rebind", "confirm", "unbind", "save":
		s.revision++
	}
	return s.execute(ctx, cmd)
}

type command struct {
	Channels                                                []string
	Op, App, Secret, CID, TID, Admins, Editors, Chat, Owner string
	Enabled                                                 bool
	Options                                                 options
}

func (s *Service) execute(ctx context.Context, p command) (obj, error) {
	switch p.Op {
	case "view":
		channels, e := s.store.ListChannels()
		if e != nil {
			return nil, e
		}
		list := []obj{}
		for _, ch := range channels {
			topics := []obj{}
			for _, t := range ch.Topics {
				row := obj{"id": t.ID, "title": t.Title}
				if l := s.cfg.Links[t.ID]; l != nil {
					var override *options
					if l.Override != nil {
						copyOptions := *l.Override
						override = &copyOptions
					}
					row["link"] = obj{"root": l.Root, "paused": l.Paused, "detached": l.Detached, "override": override}
				}
				topics = append(topics, row)
			}
			list = append(list, obj{"id": ch.ID, "name": ch.Name, "project": ch.ProjectKey, "topics": topics})
		}
		bindings := make(map[string]binding, len(s.cfg.Bindings))
		for cid, b := range s.cfg.Bindings {
			bindings[cid] = *b
		}
		pending := s.pending
		if time.Now().After(pending.Until) {
			pending = pairing{}
		}
		request := s.accessRequest
		if time.Now().After(request.Until) {
			request = pairing{}
		}
		owner := ""
		if s.cfg.Personal != nil {
			owner = s.cfg.Personal.Owner
		}
		return obj{"personalOwner": owner, "accessRequest": request, "app": s.cfg.App, "enabled": s.cfg.Enabled, "connection": s.connection.Load(), "errorText": s.lastErr, "bindings": bindings, "channels": list, "pair": pending}, nil
	case "authorize":
		q := s.accessRequest
		if q.Owner == "" || q.Chat != p.Chat || q.Owner != p.Owner || time.Now().After(q.Until) || s.cfg.Personal != nil {
			return nil, denied
		}
		s.cfg.Personal = &binding{Private: true, Owner: q.Owner, Tenant: q.Tenant, Chat: q.Chat, options: defaultAccess()}
		if err := s.save(); err != nil {
			s.cfg.Personal = nil
			s.refreshAllowed()
			return nil, err
		}
		s.accessRequest = pairing{}
		return obj{"ok": true}, nil
	case "revoke":
		if s.cfg.Personal == nil || p.Owner != s.cfg.Personal.Owner {
			return nil, denied
		}
		s.revision++
		previous := s.cfg
		s.cfg.Personal = nil
		s.cfg.DirectLinks = map[string]*link{}
		s.cfg.Selections = map[string]selection{}
		for k, sel := range previous.Selections {
			if !sel.Private {
				s.cfg.Selections[k] = sel
			}
		}
		if err := s.save(); err != nil {
			s.cfg = previous
			s.refreshAllowed()
			return nil, err
		}
		for k, c := range s.cards {
			if l := previous.DirectLinks[c.Topic]; l != nil && l.Epoch == c.Epoch {
				delete(s.cards, k)
			}
		}
		s.menus = map[string]menu{}
		return obj{"ok": true}, nil
	case "begin", "poll":
		return s.register(ctx, p.Op == "begin")
	case "cancel_pair":
		s.pending = pairing{}
		s.lastErr = ""
		return obj{"ok": true}, nil
	case "save", "test":
		p.App = strings.TrimSpace(p.App)
		p.Secret = strings.TrimSpace(p.Secret)
		if p.Op == "test" || p.Enabled || p.Secret != "" {
			supplied := p.Secret != ""
			if !supplied {
				s.mu.Unlock()
				v, e := getSecret(p.App)
				s.mu.Lock()
				if e != nil {
					return nil, e
				}
				p.Secret = v
			}
			if !strings.HasPrefix(p.App, "cli_") || p.Secret == "" {
				return nil, errors.New("App ID / Secret required")
			}
			s.mu.Unlock()
			err := newAPI(p.App, p.Secret).identify(ctx)
			s.mu.Lock()
			if e := err; e != nil {
				return nil, e
			}
			if p.Op == "test" {
				return obj{"ok": true}, nil
			}
			if supplied {
				s.mu.Unlock()
				err := putSecret(p.App, p.Secret)
				s.mu.Lock()
				if e := err; e != nil {
					return nil, e
				}
			}
		}
		if s.cfg.App != p.App {
			if len(s.cfg.Bindings) > 0 {
				return nil, errors.New("unbind existing channels before switching app")
			}
			s.pending = pairing{}
			s.accessRequest = pairing{}
			s.cfg.Personal = nil
			s.cfg.DirectLinks = map[string]*link{}
			s.menus = map[string]menu{}
		}
		s.cfg.App = p.App
		s.cfg.Enabled = p.Enabled
		s.lastErr = ""
		if e := s.save(); e != nil {
			return nil, e
		}
		s.connect()
		return obj{"ok": true}, nil
	}
	ch, e := s.store.GetChannel(p.CID)
	if e != nil {
		return nil, e
	}
	b := s.cfg.Bindings[ch.ID]
	switch p.Op {
	case "pair":
		if s.api == nil {
			return nil, errors.New("enable bot first")
		}
		s.lastErr = ""
		s.pending = pairing{Channel: ch.ID, Code: id()[:10], Until: time.Now().Add(5 * time.Minute)}
		return obj{"ok": true}, nil
	case "confirm":
		q := s.pending
		if time.Now().After(q.Until) {
			return nil, errors.New("绑定码已过期，请重新生成")
		}
		if q.Channel != ch.ID || q.Owner == "" || q.Chat == "" || q.Chat != p.Chat || q.Owner != p.Owner {
			return nil, errors.New("绑定信息已变化，请刷新后核对会话和管理员")
		}
		if q.Private {
			if s.cfg.Personal != nil && !s.personal(q.Tenant, q.Chat, q.Owner) {
				return nil, denied
			}
			s.cfg.Personal = &binding{Private: true, Tenant: q.Tenant, Chat: q.Chat, Owner: q.Owner, options: defaultAccess()}
		} else if err := s.bindGroup(q.Tenant, q.Chat, q.Owner, ch.ID); err != nil {
			return nil, err
		}
		s.pending = pairing{}
	case "unbind":
		if b == nil || p.Chat != "" && (b.Chat != p.Chat || b.Owner != p.Owner) {
			return nil, denied
		}
		s.pending = pairing{}
		return obj{"ok": true}, s.unbindGroup(ch.ID)
	case "share":
		return nil, errors.New("私聊可直接切换所有项目，群聊仅允许绑定一个项目")
	case "channel":
		if b == nil {
			return nil, denied
		}
		if p.Options.Enabled && s.conflictingGroup(ch.ID, b) {
			return nil, errors.New("此群已有多个旧绑定，请先解绑多余项目")
		}
		if !b.Enabled && p.Options.Enabled {
			now := time.Now().UnixMilli() + 1
			cursors := map[string]int64{}
			for tid, l := range s.cfg.Links {
				if l.Channel == ch.ID {
					cursor, err := s.store.MessageCursor(tid, now)
					if err != nil {
						return nil, err
					}
					cursors[tid] = cursor
				}
			}
			for tid, cursor := range cursors {
				s.resetVisibility(tid, s.cfg.Links[tid], cursor)
			}
			b.Since = now
		}
		b.options = p.Options
		b.Admins = p.Admins
		b.Editors = p.Editors
		for _, t := range ch.Topics {
			s.Notify(t.ID)
		}
	case "send":
		if b == nil || s.api == nil {
			return nil, denied
		}
		_, e = s.api.send(ctx, b.Chat, "", "text", obj{"text": "CodeBay · " + ch.Name + " · 测试消息"}, id())
		return obj{"ok": e == nil}, e
	default:
		top, ok := ch.TopicByID(p.TID)
		if b == nil || !ok {
			return nil, denied
		}
		l := s.cfg.Links[top.ID]
		if l == nil || p.Op == "rebind" {
			cursor, e := s.store.MessageCursor(top.ID, time.Now().UnixMilli()+1)
			if e != nil {
				return nil, e
			}
			l = &link{Channel: ch.ID, Epoch: id(), Floor: cursor, Cursor: cursor}
		}
		wasEnabled := l.effective(b).Enabled
		switch p.Op {
		case "detach":
			l.Detached = true
			l.Root = ""
			l.Thread = ""
			l.Epoch = id()
			l.OpenCards = nil
			l.LastUser = 0
			l.Status = ""
		case "pause":
			l.Paused = true
		case "resume", "rebind":
			if l.Paused || l.Detached {
				cursor, e := s.store.MessageCursor(top.ID, time.Now().UnixMilli()+1)
				if e != nil {
					return nil, e
				}
				s.resetVisibility(top.ID, l, cursor)
			}
			l.Paused = false
			l.Detached = false
			l.Status = ""
		case "inherit":
			l.Override = nil
		case "topic":
			l.Override = &p.Options
		default:
			return nil, fmt.Errorf("unknown operation")
		}
		if !wasEnabled && l.effective(b).Enabled {
			cursor, err := s.store.MessageCursor(top.ID, time.Now().UnixMilli()+1)
			if err != nil {
				return nil, err
			}
			s.resetVisibility(top.ID, l, cursor)
		}
		if p.Op == "detach" || p.Op == "rebind" || p.Op == "pause" {
			for key, card := range s.cards {
				if card.Topic == top.ID && card.Epoch == l.Epoch {
					delete(s.cards, key)
				}
			}
		}
		delete(s.retries, top.ID)
		s.cfg.Links[top.ID] = l
		s.Notify(top.ID)
	}
	return obj{"ok": true}, s.save()
}

func (s *Service) resetVisibility(tid string, l *link, cursor int64) {
	l.Floor, l.Cursor, l.LastUser = cursor, cursor, 0
	l.Sent = nil
	l.public = nil
	l.PendingFiles = nil
	l.Status = ""
	oldEpoch := l.Epoch
	l.Epoch = id()
	for k, t := range s.cards {
		if t.Topic == tid && t.Epoch == oldEpoch {
			delete(s.cards, k)
		}
	}
	delete(s.retries, tid)
}
