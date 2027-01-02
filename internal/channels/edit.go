package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// EditRequest identifies a single local user message. Original prevents a stale
// editor from silently overwriting another edit. A nil image list keeps attachments, an empty list clears them.
type EditRequest struct {
	ChannelID        string      `json:"channel_id"`
	TopicID          string      `json:"topic_id"`
	MessageID        int64       `json:"message_id"`
	Original         string      `json:"original"`
	ConfirmedThrough int64       `json:"confirmed_through,omitempty"`
	Text             string      `json:"text"`
	Images           []acp.Image `json:"images"`
	RevertWorkspace  bool        `json:"revert_workspace,omitempty"`
}

// EditPreview counts the entire suffix, including messages outside the UI page.
func (s *Store) EditPreview(topic string, id int64) (count int, through int64, err error) {
	err = s.db.QueryRow(`SELECT count(*),coalesce(max(id),?) FROM channel_messages WHERE topic_id=? AND id>? AND status!='archived'`, id, topic, id).Scan(&count, &through)
	return
}

func (m Message) Editable() bool {
	return m.ID > 0 && m.SenderType == SenderUser && m.Source == SourceCodeBayUI && m.Status == MessageDone && (strings.TrimSpace(m.Text) != "" || len(m.Images) > 0)
}

// EditAndRerun replaces the request in place and dispatches from a clean
// session. Only an explicit rollback request may restore workspace files.
func (h *Hub) EditAndRerun(ctx context.Context, p EditRequest) (Message, error) {
	if err := h.store.RequireExecutionTarget(p.ChannelID, p.TopicID, ""); err != nil {
		return Message{}, err
	}
	text := strings.TrimSpace(p.Text)
	if p.MessageID <= 0 {
		return Message{}, errors.New("请输入修改后的消息")
	}
	if h.driver == nil {
		return Message{}, errors.New("频道服务未连接")
	}
	if _, ok, _ := ParseSideCommand(text); ok {
		return Message{}, errors.New("旁路命令不能用于重新运行")
	}
	ch, err := h.store.GetChannel(p.ChannelID)
	if err != nil {
		return Message{}, err
	}
	if _, ok := ch.TopicByID(p.TopicID); !ok {
		return Message{}, ErrNotFound
	}
	msg, err := h.store.TopicMessage(p.TopicID, p.MessageID)
	if err != nil {
		return Message{}, err
	}
	if !msg.Editable() || msg.ChannelID != ch.ID || msg.Text != p.Original {
		return Message{}, errors.New("原消息不可编辑或已变更，请重新打开")
	}
	if p.Images != nil {
		msg.Images = p.Images
	}
	if text == "" && len(msg.Images) == 0 {
		return Message{}, errors.New("请输入消息或添加图片")
	}
	targets, kind := h.withSkills(ch).ResolveUserTargets(text, nil)
	if len(targets) == 0 {
		return Message{}, errors.New("请 @ 一位已启用的成员后重新运行")
	}
	msg.Text = text
	msg.Mentions = nil
	if kind == "mention" {
		for _, target := range targets {
			msg.Mentions = append(msg.Mentions, target.Handle)
		}
	}
	if p.RevertWorkspace {
		err = h.restoreAndRewind(ctx, ch, msg, p)
	} else {
		err = h.rewindTopic(ch, msg, p)
	}
	if err != nil {
		return Message{}, err
	}
	if !p.RevertWorkspace {
		for _, m := range ch.Members {
			h.driver.CloseMember(ch.ID, msg.TopicID, m.ID)
		}
	}
	for _, target := range targets {
		h.triggerMemberWith(ctx, ch.ID, msg.TopicID, target.ID, 0, &msg, false)
	}
	h.notifyReason(ch.ID, msg.TopicID, protocol.ReasonRewind)
	return msg, nil
}

// Keep the original history and snapshots until every restore succeeds.
// Git and SSH operations must run outside the hub and database locks.
func (h *Hub) restoreAndRewind(ctx context.Context, ch Channel, msg Message, p EditRequest) error {
	snapper := h.getSnapshotter()
	if snapper == nil {
		return errors.New("工作区快照服务不可用，未重新运行")
	}
	targets, err := h.store.earliestSnapshotsAfter(msg.TopicID, msg.ID)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return errors.New("没有可用的工作区快照，未重新运行")
	}
	if p.ConfirmedThrough > 0 {
		var newer bool
		err = h.store.db.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_messages WHERE topic_id=? AND id>? AND sender_type IN ('user','external'))", msg.TopicID, p.ConfirmedThrough).Scan(&newer)
		if err != nil {
			return err
		}
		if newer {
			return errors.New("话题收到新消息，请核对后重新确认")
		}
	}
	// Mark restored directories as restoring so concurrent turns cannot write
	// into a checkout mid-revert; new turns fail fast instead of queueing.
	token := newID("revert")
	h.mu.Lock()
	if h.activeDirs == nil {
		h.activeDirs = map[string]dirActivity{}
	}
	for _, snap := range targets {
		key := hostDirKey(snap.Remote, snap.WorkDir)
		if act, ok := h.activeDirs[key]; ok {
			if act.restoring {
				h.mu.Unlock()
				return fmt.Errorf("工作区 %s 正在回滚，未重新运行", snap.WorkDir)
			}
			for _, owner := range act.owners {
				if !strings.HasPrefix(owner, "chan:"+ch.ID+":"+msg.TopicID+":") {
					h.mu.Unlock()
					return fmt.Errorf("工作区 %s 正在使用，未重新运行", snap.WorkDir)
				}
			}
		}
	}
	for _, snap := range targets {
		h.activeDirs[hostDirKey(snap.Remote, snap.WorkDir)] = dirActivity{restoring: true, owners: map[string]string{token: token}}
	}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.releaseWorkspaceOwnerLocked(token)
		h.mu.Unlock()
	}()
	h.CancelTopic(ch.ID, msg.TopicID)
	for _, m := range ch.Members {
		h.driver.CloseMember(ch.ID, msg.TopicID, m.ID)
	}
	var restored []TurnSnapshot
	undo := func(cause error) error {
		for i := len(restored) - 1; i >= 0; i-- {
			snap := restored[i]
			if snap.AfterTree == "" {
				cause = errors.Join(cause, fmt.Errorf("%s 缺少撤销快照", snap.WorkDir))
				continue
			}
			if _, err := snapper.Revert(context.WithoutCancel(ctx), snap.Remote, snap.WorkDir, snap.AfterTree); err != nil {
				cause = errors.Join(cause, fmt.Errorf("撤销 %s 的回滚失败: %w", snap.WorkDir, err))
			}
		}
		return cause
	}
	for _, snap := range targets {
		tree, err := snapper.Revert(ctx, snap.Remote, snap.WorkDir, snap.BeforeTree)
		if err != nil {
			return undo(fmt.Errorf("工作区 %s 回滚失败，未重新运行: %w", snap.WorkDir, err))
		}
		snap.AfterTree = tree
		restored = append(restored, snap)
	}
	if err := h.rewindTopic(ch, msg, p); err != nil {
		return undo(err)
	}
	return nil
}

// Serialize with ACP completion and MCP publication. Invalidate live attempts
// only after commit, before any driver close callback can run.
func (h *Hub) rewindTopic(ch Channel, msg Message, edit EditRequest) error {
	h.finishMu.Lock()
	defer h.finishMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	topic := msg.TopicID
	tx, err := h.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	handles, err := json.Marshal(msg.Mentions)
	if err != nil {
		return err
	}
	images, err := json.Marshal(msg.Images)
	if err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE channel_messages SET text=?,mentions_json=?,images_json=? WHERE id=? AND channel_id=? AND topic_id=? AND sender_type='user' AND source=? AND status='done' AND text=?`, msg.Text, string(handles), string(images), msg.ID, ch.ID, topic, SourceCodeBayUI, edit.Original)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrNotFound
	}
	// Never erase a new human request received after the confirmation opened.
	if edit.ConfirmedThrough > 0 {
		var newer bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_messages WHERE topic_id=? AND id>? AND sender_type IN ('user','external'))`, topic, edit.ConfirmedThrough).Scan(&newer); err != nil {
			return err
		}
		if newer {
			return errors.New("话题收到新消息，请核对后重新确认")
		}
	}
	// A queued user message can be newer than a still-running placeholder.
	// Preserve that earlier card, including its last unflushed output.
	for _, m := range ch.Members {
		live := h.live[SessionKey(ch.ID, topic, m.ID)]
		if live == nil || live.activeMsgID <= 0 || live.activeMsgID >= msg.ID {
			continue
		}
		if text, tools, dirty := snapshotCancelPayloadLocked(live); dirty {
			raw, err := json.Marshal(tools)
			if err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE channel_messages SET text=?,tools_json=? WHERE topic_id=? AND id=? AND status='streaming'", text, string(raw), topic, live.activeMsgID); err != nil {
				return err
			}
		}
	}
	now := time.Now().UnixMilli()
	if _, err = tx.Exec(cancelStreamingSQL+"topic_id=? AND id<?", MessageCancelled, now, MessageStreaming, topic, msg.ID); err != nil {
		return err
	}
	// Artifact versions have a cascading foreign key to their original post.
	// Keep only an invisible parent row, with no message payload or publication.
	if _, err = tx.Exec(`DELETE FROM channel_publications WHERE topic=? AND message>?`, topic, msg.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE channel_messages SET status='archived',sender_type='system',text='',work_json='',tools_json='[]',images_json='[]',mentions_json='[]',error='',trigger_id=0 WHERE topic_id=? AND id>? AND id IN (SELECT message FROM channel_artifacts WHERE topic=?)`, topic, msg.ID, topic); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM channel_messages WHERE topic_id=? AND id>? AND status!='archived'`, topic, msg.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM channel_turn_snapshots WHERE topic_id=? AND message_id>?`, topic, msg.ID); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM channel_topic_member_state WHERE topic_id=?", topic); err != nil {
		return err
	}
	var verification string
	if err = tx.QueryRow("SELECT verify_json FROM channel_topics WHERE id=?", topic).Scan(&verification); err != nil {
		return err
	}
	var old Topic
	decodeVerify(&old, verification)
	if old.Verify.At.UnixMilli() >= msg.CreatedAt.UnixMilli() {
		verification = ""
	}
	if _, err = tx.Exec("UPDATE channel_topics SET next_hint='',verify_json=?,status=?,updated_at=? WHERE id=?", verification, TopicOpen, now, topic); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM channel_topic_auto_title WHERE topic_id=? AND generation<>''", topic); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	delete(h.paused, topic)
	for _, m := range ch.Members {
		key := SessionKey(ch.ID, topic, m.ID)
		live := h.live[key]
		stopStreamFlushLocked(live)
		h.markStageCancelledLocked(live)
		h.abandonTurnAuditLocked(live)
		h.releaseMemberWorkspaceLocked(live)
		h.live[key] = &memberLive{state: MemberIdle, mcpAttached: true, rewound: true}
	}
	return nil
}
