package feishu

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

type retry struct {
	after time.Time
	delay time.Duration
}

func uuid(parts ...any) string { return fmt.Sprintf("%x", sha256.Sum256(encode(parts)))[:32] }
func (s *Service) syncTopics(full bool) {
	if len(s.cfg.Bindings) == 0 && s.cfg.Personal == nil {
		s.dirty.Clear()
		return
	}
	ids := map[string]bool{}
	s.dirty.Range(func(k, v any) bool { s.dirty.Delete(k); ids[k.(string)] = true; return true })
	for _, t := range s.cards {
		if t.Operation == "input" {
			ids[t.Topic] = true
		}
	}
	if len(ids) == 0 && !full {
		return
	}
	targets := []map[string]*binding{s.cfg.Bindings}
	if s.cfg.Personal != nil {
		direct := map[string]*binding{}
		for _, l := range s.cfg.DirectLinks {
			direct[l.Channel] = s.cfg.Personal
		}
		targets = append(targets, direct)
	}
	for _, target := range targets {
		for cid, b := range target {
			if !b.Enabled {
				continue
			}
			ch, e := s.store.GetChannel(cid)
			if e != nil {
				continue
			}
			for _, top := range ch.Topics {
				if s.ctx.Err() != nil {
					return
				}
				if !full && !ids[top.ID] {
					continue
				}
				job := top.ID
				if b.Private {
					if s.cfg.DirectLinks[top.ID] == nil {
						continue
					}
					job = "direct:" + job
				}
				backoff := s.retries[job]
				if time.Now().Before(backoff.after) {
					s.dirty.Store(top.ID, true)
					continue
				}
				if s.syncing[job] || len(s.syncing) >= 6 {
					s.dirty.Store(top.ID, true)
					continue
				}
				s.syncing[job] = true
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					s.mu.Lock()
					defer s.mu.Unlock()
					defer delete(s.syncing, job)
					if s.ctx.Err() != nil || s.api == nil || s.destination(ch.ID, b.Tenant, b.Chat, b.Owner) != b || !b.Enabled {
						return
					}
					if e := s.syncTopic(ch, top, b); e != nil {
						backoff.delay = min(time.Minute, max(2*time.Second, backoff.delay*2))
						backoff.after = time.Now().Add(backoff.delay)
						s.retries[job] = backoff
						s.lastErr = e.Error()
						s.dirty.Store(top.ID, true)
					} else {
						delete(s.retries, job)
					}
				}()
			}
		}
	}
}
func (s *Service) syncTopic(ch channels.Channel, top channels.Topic, b *binding) error {
	l := s.links(b)[top.ID]
	o := l.effective(b)
	if !o.Enabled || l != nil && (l.Detached || l.Paused) {
		return nil
	}
	if l == nil {
		if !o.Auto || top.Status == channels.TopicResolved {
			return nil
		}
		cursor, e := s.store.MessageCursor(top.ID, b.Since)
		if e != nil {
			return e
		}
		last, e := s.store.MessageCursor(top.ID, time.Now().UnixMilli()+1)
		if e != nil || last <= cursor {
			return e
		}
		l = &link{Channel: ch.ID, Floor: cursor, Cursor: cursor, Epoch: id()}
		s.links(b)[top.ID] = l
		if e := s.save(); e != nil {
			return e
		}
	}
	title := "[" + ch.Name + "] " + top.Title
	if l.Root == "" {
		r, e := s.api.send(s.ctx, b.Chat, "", "interactive", card(title, "blue", "已同步到 CodeBay"), uuid(l.Epoch, "root"))
		if e != nil {
			return e
		}
		l.Root = r.Data.ID
		l.Thread = r.Data.Thread
		if e = s.save(); e != nil {
			return e
		}
	}
	if e := s.syncInputs(ch, top, b, l, o); e != nil {
		return e
	}
	messages, e := s.store.ListTopicMessagesAfter(top.ID, l.Cursor)
	if e != nil {
		return e
	}
	hasStreaming := false
	for _, m := range messages {
		if m.Status == channels.MessageStreaming {
			hasStreaming = true
			break
		}
	}
	// Query live hub state after reading messages so a turn that completes
	// concurrently cannot leave a stale running=true snapshot with done rows.
	running := s.hub.TopicRunningCount(ch.ID, top.ID) > 0 || hasStreaming
	activeStart := len(messages)
	if running {
		activeStart = 0
		for i := len(messages) - 1; i >= 0; i-- {
			if isHumanMessage(messages[i]) {
				activeStart = i
				break
			}
		}
	}
	finals := finalRoundMessages(messages, activeStart)
	if l.Sent == nil {
		l.Sent = map[string]bool{}
	}
	blocked := false

	dirty := false
	for i, m := range messages {
		if m.Status == channels.MessageStreaming {
			blocked = true
			continue
		}
		key := fmt.Sprint(m.ID)
		fileKey := "files:" + key
		if isHumanMessage(m) && !l.Sent[key] {
			l.LastUser = m.ID
		}
		if !l.Sent[fileKey] && o.Files && m.Source != "feishu" && (len(m.Images) > 0 || m.Source == "channel_mcp" || m.Source == "channel_file") {
			if l.PendingFiles == nil {
				l.PendingFiles = map[int64]bool{}
			}
			l.PendingFiles[m.ID] = true
			l.Sent[fileKey] = true
			dirty = true
		}
		if !o.All && i >= activeStart && m.SenderType == channels.SenderMember && m.Status == channels.MessageDone {
			blocked = true
			continue
		}
		if !l.Sent[key] {
			if e = s.publishText(m, finals[m.ID], b, l, o); e != nil {
				return e
			}
			l.Sent[key] = true
			dirty = true
		}
		if !blocked {
			l.Cursor = m.ID
			delete(l.Sent, key)
			delete(l.Sent, fileKey)
			dirty = true
		}
	}
	if dirty {
		if e = s.save(); e != nil {
			return e
		}
	}
	latestID := l.Cursor
	if len(messages) > 0 {
		latestID = messages[len(messages)-1].ID
	}
	status, label, color, preview := "等待下一条消息", "等待下一条消息", "blue", ""
	if latestID != 0 && !running && top.Status != channels.TopicResolved {
		if round, err := s.currentRoundMessages(top.ID, max(l.Floor, l.LastUser), latestID); err == nil {
			if st, lb, col, pv := roundOutcome(round); st != "" {
				status, label, color, preview = st, lb, col, pv
			}
		}
	}
	hasPendingInput := false
	for _, c := range s.cards {
		if c.Topic == top.ID && c.Epoch == l.Epoch && c.Operation == "input" {
			hasPendingInput = true
			break
		}
	}
	switch {
	case top.Status == channels.TopicResolved:
		status, label, color, preview = "已归档", "已归档", "grey", ""
	case hasPendingInput:
		status, label, color, preview = "等待审批或回答", "等待审批或回答", "orange", ""
	case running:
		status, label, color, preview = "执行中", "执行中", "blue", ""
	case !o.Notify:
		label, preview = status, ""
	}
	version := uuid(title, label, preview, latestID, o.Control, o.Notify)
	if l.Status == version {
		return s.flushFiles(top.ID, b, l, o)
	}
	var extra []obj
	key := id()
	if o.Control && top.Status != channels.TopicResolved {
		if running {
			extra = append(extra, button(key, "stop", "停止任务", "danger"))
		} else if l.LastUser != 0 {
			extra = append(extra, button(key, "retry", "重新发送上一条任务", "primary"))
			for _, m := range ch.Members {
				if m.Enabled && len(extra) < 10 {
					extra = append(extra, button(key, "take:"+m.ID, "交给 "+m.Label(), "default"))
				}
			}
		}
	}
	if e = s.api.patch(s.ctx, l.Root, rootCard(title, color, label, preview, extra...)); e != nil {
		return e
	}
	for k, t := range s.cards {
		if t.Topic == top.ID && t.Epoch == l.Epoch && t.Operation == "control" {
			delete(s.cards, k)
		}
	}
	if len(extra) > 0 {
		s.cards[key] = ticket{Topic: top.ID, Epoch: l.Epoch, Operation: "control", Message: l.Root, Version: latestID}
	}
	l.Status = version
	if err := s.save(); err != nil {
		return err
	}
	return s.flushFiles(top.ID, b, l, o)
}
func isHumanMessage(m channels.Message) bool {
	return (m.SenderType == channels.SenderUser || m.SenderType == channels.SenderExternal) && m.Source != "channel_file"
}
func isPrimaryMemberReply(m channels.Message) bool {
	return m.SenderType == channels.SenderMember && m.Source != "channel_mcp" && m.WorkAction == ""
}
func selectFinalMembers(seg []channels.Message) []channels.Message {
	hasPrimary, hasPrimaryDone := false, false
	var primaryDone []channels.Message
	for _, m := range seg {
		if !isPrimaryMemberReply(m) {
			continue
		}
		hasPrimary = true
		if m.Status == channels.MessageDone {
			hasPrimaryDone = true
			if strings.TrimSpace(m.Text) != "" {
				primaryDone = append(primaryDone, m)
			}
		}
	}
	if len(primaryDone) > 0 {
		maxHop := primaryDone[0].Hop
		for _, m := range primaryDone[1:] {
			if m.Hop > maxHop {
				maxHop = m.Hop
			}
		}
		lastBySender := map[string]int{}
		var candidates []channels.Message
		for _, m := range primaryDone {
			if m.Hop != maxHop {
				continue
			}
			idx := len(candidates)
			candidates = append(candidates, m)
			if m.SenderID != "" {
				lastBySender[m.SenderID] = idx
			}
		}
		var out []channels.Message
		for i, m := range candidates {
			if m.SenderID == "" || lastBySender[m.SenderID] == i {
				out = append(out, m)
			}
		}
		return out
	}
	if hasPrimary && !hasPrimaryDone {
		return nil
	}
	for i := len(seg) - 1; i >= 0; i-- {
		m := seg[i]
		if m.SenderType == channels.SenderMember && m.Status == channels.MessageDone && m.WorkAction == "channel_reply" && strings.TrimSpace(m.Text) != "" {
			return []channels.Message{m}
		}
	}
	for i := len(seg) - 1; i >= 0; i-- {
		m := seg[i]
		if m.SenderType == channels.SenderMember && m.Status == channels.MessageDone && strings.TrimSpace(m.Text) != "" {
			return []channels.Message{m}
		}
	}
	return nil
}
func finalRoundMessages(messages []channels.Message, activeStart int) map[int64]bool {
	finals := map[int64]bool{}
	start := 0
	for i := 0; i < activeStart; i++ {
		if isHumanMessage(messages[i]) {
			for _, m := range selectFinalMembers(messages[start:i]) {
				finals[m.ID] = true
			}
			start = i + 1
		}
	}
	if start < activeStart {
		for _, m := range selectFinalMembers(messages[start:activeStart]) {
			finals[m.ID] = true
		}
	}
	return finals
}
func (s *Service) currentRoundMessages(topicID string, lastUser, latestID int64) ([]channels.Message, error) {
	if latestID == 0 {
		return nil, nil
	}
	var list []channels.Message
	var err error
	if lastUser > 0 {
		list, err = s.store.ListTopicMessagesAfter(topicID, lastUser)
	} else {
		list, err = s.store.ListTopicMessages(topicID, 50)
	}
	if err != nil {
		return nil, err
	}
	var bounded []channels.Message
	cut := 0
	for _, m := range list {
		if m.ID > latestID {
			break
		}
		if isHumanMessage(m) {
			cut = len(bounded) + 1
		}
		bounded = append(bounded, m)
	}
	if cut >= len(bounded) {
		return nil, nil
	}
	return bounded[cut:], nil
}
func formatErrorPreview(m channels.Message) string {
	errText := strings.TrimSpace(m.Error)
	body := strings.TrimSpace(m.Text)
	if errText != "" && body != "" {
		return errText + "\n" + body
	}
	if errText != "" {
		return errText
	}
	return body
}
func formatFinalOutcome(finals []channels.Message) (string, string, string, string) {
	var names []string
	seen := map[string]bool{}
	var parts []string
	status, color := "本轮已结束", "green"
	for _, m := range finals {
		name := strings.TrimSpace(m.SenderName)
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		if strings.Contains(m.Text, "任务未完成") {
			status, color = "任务异常", "red"
		}
		body := strings.TrimSpace(m.Text)
		if len(finals) > 1 && name != "" {
			parts = append(parts, "【"+name+"】\n"+body)
		} else {
			parts = append(parts, body)
		}
	}
	label := status
	if len(names) > 0 {
		label += " · " + strings.Join(names, "、")
	}
	return status, label, color, strings.Join(parts, "\n\n")
}
func roundOutcome(round []channels.Message) (string, string, string, string) {
	var primaries []channels.Message
	for _, m := range round {
		if isPrimaryMemberReply(m) && m.Status != channels.MessageStreaming {
			primaries = append(primaries, m)
		}
	}
	if len(primaries) > 0 {
		last := primaries[len(primaries)-1]
		name := strings.TrimSpace(last.SenderName)
		if last.Status == channels.MessageError || strings.Contains(last.Text, "任务未完成") {
			label := "任务异常"
			if name != "" {
				label += " · " + name
			}
			return "任务异常", label, "red", formatErrorPreview(last)
		}
		if last.Status == channels.MessageCancelled {
			label := "已停止"
			if name != "" {
				label += " · " + name
			}
			return "已停止", label, "grey", strings.TrimSpace(last.Text)
		}
		if finals := selectFinalMembers(round); len(finals) > 0 {
			return formatFinalOutcome(finals)
		}
		label := "本轮已结束"
		if name != "" {
			label += " · " + name
		}
		return "本轮已结束", label, "green", ""
	}
	if finals := selectFinalMembers(round); len(finals) > 0 {
		return formatFinalOutcome(finals)
	}
	for i := len(round) - 1; i >= 0; i-- {
		m := round[i]
		if m.Status == channels.MessageStreaming {
			continue
		}
		switch {
		case m.Status == channels.MessageError || strings.Contains(m.Text, "任务未完成"):
			return "任务异常", "任务异常", "red", formatErrorPreview(m)
		case m.Status == channels.MessageCancelled:
			return "已停止", "已停止", "grey", strings.TrimSpace(m.Text)
		case m.SenderType == channels.SenderMember:
			return "本轮已结束", "本轮已结束", "green", ""
		default:
			return "", "", "", ""
		}
	}
	return "", "", "", ""
}

// Attachments have a separate durable backlog so failures never hold the text cursor.
func (s *Service) flushFiles(tid string, b *binding, l *link, o options) error {
	if len(l.PendingFiles) == 0 {
		return nil
	}
	var first error
	for _, mid := range slices.Sorted(maps.Keys(l.PendingFiles)) {
		if mid > l.Floor && o.Files {
			m, err := s.store.TopicMessage(tid, mid)
			if err == nil {
				_, err = s.publishFiles(m, b, l, o)
			}
			if err != nil {
				if err == errReconfigured {
					return err
				}
				if first == nil {
					first = err
				}
				continue
			}
		}
		delete(l.PendingFiles, mid)
		if err := s.save(); err != nil {
			return err
		}
	}
	if first != nil {
		s.lastErr = "附件发送失败，将自动重试：" + first.Error()
		// The periodic full sync retries files independently of new text.
	}
	return nil
}
func (s *Service) publishFiles(m channels.Message, b *binding, l *link, o options) (bool, error) {
	if !o.Files || m.Source == "feishu" {
		return false, nil
	}
	send := func(kind string, content obj, suffix string) error {
		r, e := s.api.send(s.ctx, b.Chat, l.Root, kind, content, uuid(l.Epoch, m.ID, suffix))
		if e == nil && r.Data.Thread != "" {
			l.Thread = r.Data.Thread
		}
		return e
	}
	uploaded := false
	for i, img := range m.Images {
		if img.Data == "" {
			continue
		}
		data, e := base64.StdEncoding.DecodeString(img.Data)
		if e != nil {
			continue
		}
		v, e := s.api.upload(s.ctx, "image", "image.png", data)
		if e != nil {
			return uploaded, e
		}
		if e = send("image", v, fmt.Sprint(i)); e != nil {
			return uploaded, e
		}
		uploaded = true
	}
	if m.Source == "channel_mcp" || m.Source == "channel_file" {
		list, e := s.store.Artifacts(m.TopicID, false)
		if e != nil {
			return uploaded, e
		}
		for _, a := range list {
			if a.Message == m.ID {
				_, data, e := s.store.Artifact(m.TopicID, a.ID, a.Version)
				if e != nil {
					return uploaded, e
				}
				v, e := s.api.upload(s.ctx, "file", a.Name, data)
				if e != nil {
					return uploaded, e
				}
				if e = send("file", v, "file"); e != nil {
					return uploaded, e
				}
				uploaded = true
			}
		}
	}
	return uploaded, nil
}
func (s *Service) publishText(m channels.Message, final bool, b *binding, l *link, o options) error {
	if !o.Notify || m.SenderType == channels.SenderExternal {
		return nil
	}
	body := m.Text
	title := strings.TrimSpace(m.SenderName)
	color := "blue"
	switch {
	case m.Status == channels.MessageError:
		title += " · 执行失败"
		body = m.Error + "\n" + body
		color = "red"
	case m.Status == channels.MessageCancelled:
		if body == "" {
			body = "任务已停止"
		}
		title += " · 已停止"
		color = "grey"
	case m.SenderType == channels.SenderSystem:
		if !o.All && !strings.Contains(body, "额度") && !strings.Contains(body, "失败") && !strings.Contains(body, "接管") && !strings.Contains(body, "阻塞") && !strings.Contains(body, "未 @") {
			return nil
		}
		title = "CodeBay · 状态更新"
		color = "orange"
	case m.SenderType == channels.SenderMember && final:
		if title != "" {
			title += " · 本轮结果"
		} else {
			title = "本轮结果"
		}
		color = "green"
	case !o.All:
		return nil
	}
	cards := messageCards(title, color, body)
	var delivered []publicSideRecord
	for i, payload := range cards {
		suffix := "body"
		if i > 0 {
			suffix = fmt.Sprintf("body:%d", i)
		}
		r, e := s.api.send(s.ctx, b.Chat, l.Root, "interactive", payload, uuid(l.Epoch, m.ID, suffix))
		if e != nil {
			return e
		}
		if r.Data.Thread != "" {
			l.Thread = r.Data.Thread
		}
		if m.SenderType == channels.SenderMember && m.Status == channels.MessageDone && m.SenderID != "" {
			delivered = append(delivered, publicSideRecord{Epoch: l.Epoch, Member: m.SenderID, RemoteID: r.Data.ID, Ref: sidequery.Reference{ID: m.ID, Text: sideCardText(payload)}})
		}
	}
	for _, record := range delivered {
		l.rememberPublic(record)
	}
	return nil
}
func (s *Service) syncInputs(ch channels.Channel, top channels.Topic, b *binding, l *link, o options) error {
	active := map[string]bool{}
	if s.agents != nil && top.Status == channels.TopicOpen {
		for _, m := range ch.Members {
			if !m.Enabled || m.Remote != "" {
				continue
			}
			for _, p := range s.agents.PendingInputs(channels.SessionKey(ch.ID, top.ID, m.ID)) {
				if !s.hub.IsActiveAttempt(p.ID, p.Attempt) {
					continue
				}
				if p.Permission != nil && !o.Approve || p.Question != nil && !o.Ask {
					continue
				}
				key := s.inputKey(l, p)
				active[key] = true
				if _, ok := s.cards[key]; ok {
					continue
				}
				r, e := s.api.send(s.ctx, b.Chat, l.Root, "interactive", prompt(key, m.Label(), p), key)
				if e != nil {
					return e
				}
				if l.OpenCards == nil {
					l.OpenCards = map[string]string{}
				}
				l.OpenCards[key] = r.Data.ID
				if e = s.save(); e != nil {
					return e
				}
				s.cards[key] = ticket{Topic: top.ID, Member: m.ID, Message: r.Data.ID, Epoch: l.Epoch, Input: p, Operation: "input"}
			}
		}
	}
	for key, message := range l.OpenCards {
		if active[key] {
			continue
		}
		delete(s.cards, key)
		if e := s.api.patch(s.ctx, message, card("请求已结束", "grey", "已处理、已取消或已过期")); e != nil {
			if e == errReconfigured {
				return e
			}
			s.lastErr = e.Error()
			continue
		}
		delete(l.OpenCards, key)
		if e := s.save(); e != nil {
			return e
		}
	}
	return nil
}
func (s *Service) inputKey(l *link, p acpservice.PendingInput) string {
	return uuid(l.Epoch, p.ID, p.RequestID, p.Attempt, p.Expires)
}
