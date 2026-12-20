package feishu

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type delivery struct {
	id, actor         string
	event             envelope
	attempts, started int
	next              int64
}

func (s *Service) drain() { s.processInbox(false) }

// Keep each actor's commands in order, even when a download is being retried.
func (s *Service) processInbox(async bool) {
	rows, err := s.db.Query(`SELECT i.id,i.body,coalesce(d.attempts,0),coalesce(d.next,0),coalesce(d.started,0)
 FROM inbox i LEFT JOIN delivery d ON i.id=d.id WHERE i.app=? AND i.body IS NOT NULL ORDER BY i.rowid LIMIT 100`, s.cfg.App)
	if err != nil {
		s.lastErr = err.Error()
		return
	}
	var batch []delivery
	seen := map[string]bool{}
	for rows.Next() {
		var d delivery
		var data []byte
		if err = rows.Scan(&d.id, &data, &d.attempts, &d.next, &d.started); err != nil {
			break
		}
		if json.Unmarshal(data, &d.event) != nil {
			d.started = 1
		}
		v := d.event
		d.actor = uuid(v.Header.Tenant, v.Event.Message.Chat, v.Event.Sender.ID.Open)
		if v.Event.Operator != nil && v.Event.Context != nil {
			d.actor = uuid(v.Header.Tenant, v.Event.Context.OpenChatID, v.Event.Operator.OpenID)
		}
		if seen[d.actor] || s.processing[d.actor] {
			continue
		}
		seen[d.actor] = true
		if d.next <= time.Now().Unix() {
			batch = append(batch, d)
		}
	}
	rows.Close()
	if err != nil {
		s.lastErr = err.Error()
		return
	}
	app := s.cfg.App
	for _, d := range batch {
		if !async {
			s.deliver(d)
			continue
		}
		if len(s.processing) >= 8 {
			break
		}
		s.processing[d.actor] = true
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.mu.Lock()
			defer s.mu.Unlock()
			defer delete(s.processing, d.actor)
			if s.ctx.Err() != nil || s.api == nil || app != s.cfg.App {
				return
			}
			s.deliver(d)
			select {
			case s.wake <- struct{}{}:
			default:
			}
		}()
	}
}

// Persist the barrier immediately before a non-idempotent action. An ambiguous
// outcome after a crash requires confirmation, never an automatic second run.
func (s *Service) deliver(d delivery) {
	v := d.event
	v.Event.Message.claim = func() error {
		_, err := s.db.Exec("INSERT OR REPLACE INTO delivery(id,started) VALUES(?,1)", d.id)
		if err == nil {
			d.started = 1
		}
		return err
	}
	var err error
	if d.started != 0 {
		err = errors.New("执行结果未知，请先检查 CodeBay 中的任务状态")
	} else {
		err = s.handle(v)
	}
	if err != nil {
		s.lastErr = err.Error()
		if s.ctx.Err() != nil && d.started == 0 {
			return
		}
		if d.started == 0 && !errors.Is(err, denied) && !errors.Is(err, errReconfigured) && d.attempts < 3 {
			_, e := s.db.Exec("INSERT OR REPLACE INTO delivery(id,attempts,next) VALUES(?,?,?)", d.id, d.attempts+1, time.Now().Unix()+(2<<d.attempts))
			if e != nil {
				s.lastErr = e.Error()
			}
			return
		}
		if s.api != nil && v.Header.App == s.cfg.App {
			s.reportFailure(v, err)
		}
	}
	if _, e := s.db.Exec("UPDATE inbox SET body=NULL WHERE id=?", d.id); e != nil {
		s.lastErr = e.Error()
		return
	}
	if _, e := s.db.Exec("DELETE FROM delivery WHERE id=?", d.id); e != nil {
		s.lastErr = e.Error()
	}
}

func (s *Service) reportFailure(v envelope, err error) {
	m, who := v.Event.Message, v.Event.Sender.ID.Open
	label := "任务提交失败"
	reason := "请检查频道成员、任务状态和机器人权限。"
	if v.Header.Kind == "card.action.trigger" {
		if v.Event.Context == nil || v.Event.Operator == nil {
			return
		}
		m.Chat = v.Event.Context.OpenChatID
		m.Root = v.Event.Context.OpenMessageID
		who = v.Event.Operator.OpenID
		label = "卡片操作失败"
		if v.Event.Action != nil {
			switch v.Event.Action.Value["op"] {
			case "allow_once", "reject_once":
				label = "审批失败"
			case "answer", "decline":
				label = "回答提交失败"
			}
		}
		reason = "请求可能已结束，请在 CodeBay 核对执行状态。"
	}
	index := s.allowed.Load()
	if index == nil || !(*index)[[3]string{v.Header.Tenant, m.Chat, who}] {
		return
	}
	switch {
	case errors.Is(err, denied):
		reason = "权限不足、操作已过期或话题不匹配，请检查当前频道和最新卡片。"
	case errors.Is(err, errReconfigured):
		reason = err.Error()
	case strings.HasPrefix(err.Error(), "操作已执行"):
		label = "操作已执行"
		reason = "卡片更新失败，请勿重复提交。"
	case strings.HasPrefix(err.Error(), "执行结果未知"):
		label = "执行结果待确认"
		reason = err.Error()
	case err.Error() == "invalid answer":
		reason = "请检查必填项和回答格式。"
	case m.Kind == "image" || m.Kind == "file" || m.Kind == "post":
		reason = "附件处理失败，请检查文件访问权限和大小（上限 10 MiB）。"
	}
	_, e := s.api.send(s.ctx, m.Chat, m.Root, "text", obj{"text": fmt.Sprintf("%s · %s", label, reason)}, uuid(v.Header.ID, "failure"))
	if e != nil {
		s.lastErr = e.Error()
	}
}
