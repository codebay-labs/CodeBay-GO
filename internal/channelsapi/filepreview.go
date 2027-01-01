package channelsapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type filePreviewRequest struct {
	ChannelID string `json:"channel_id"`
	TopicID   string `json:"topic_id"`
	MessageID int64  `json:"message_id"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	EndLine   int    `json:"end_line"`
	Offset    int    `json:"offset"`
}

const filePreviewMaxLine = 10_000_000

// filePreview answers channels.file.preview: a bounded, root-confined preview
// of a file referenced by a message, read locally or transparently on the
// sender's remote host.
func (s *Service) filePreview(ctx context.Context, raw json.RawMessage) (any, error) {
	var p filePreviewRequest
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	if channelID == "" || p.MessageID <= 0 || strings.TrimSpace(p.Path) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id, message_id and path are required")
	}
	if p.Line < 0 || p.EndLine < 0 || p.Offset < 0 ||
		p.Line > filePreviewMaxLine || p.EndLine > filePreviewMaxLine || p.Offset > filePreviewMaxLine {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid line range")
	}
	if p.EndLine > 0 && p.Line > 0 && p.EndLine < p.Line {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "end_line must not be before line")
	}
	ch, err := s.store.GetChannel(channelID)
	if err != nil {
		if errors.Is(err, channels.ErrNotFound) {
			return nil, protocol.Errorf(protocol.CodeNotFound, "channel not found")
		}
		return nil, err
	}
	msg, err := s.store.GetMessage(p.MessageID)
	if err != nil {
		if errors.Is(err, channels.ErrNotFound) {
			return nil, protocol.Errorf(protocol.CodeNotFound, "message not found")
		}
		return nil, err
	}
	if msg.ChannelID != channelID {
		return nil, protocol.Errorf(protocol.CodeNotFound, "message not found")
	}
	requestedTopic := strings.TrimSpace(p.TopicID)
	if requestedTopic != "" && msg.TopicID != requestedTopic {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message does not belong to topic")
	}
	topicID := requestedTopic
	if topicID == "" {
		topicID = msg.TopicID
	}
	var topic channels.Topic
	hasTopic := false
	if topicID != "" {
		t, ok := ch.TopicByID(topicID)
		if !ok {
			return nil, protocol.Errorf(protocol.CodeNotFound, "topic not found")
		}
		topic = t
		hasTopic = true
	}

	// An exact captured revision is collaboration data, not a live remote
	// workspace operation. It can be safely served by any verified replica.
	captured, found, err := s.store.ReadCapturedFile(channelID, topicID, p.MessageID, p.Path)
	if found && !errors.Is(err, channels.ErrCapturedFileMetadataOnly) {
		if errors.Is(err, channels.ErrCapturedFileDeleted) {
			return nil, protocol.Errorf(protocol.CodeNotFound, "file was deleted in this result")
		}
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeHostUnavailable, "captured result is not available on this node")
		}
		preview, e := files.PreviewCaptured(ctx, files.PreviewRequest{Path: p.Path, Line: p.Line, EndLine: p.EndLine, Offset: p.Offset}, captured.Path, captured.Data, captured.CreatedAt)
		if e != nil {
			return nil, previewProtocolError(e)
		}
		preview.Source = "deliverable"
		preview.Digest = captured.Digest
		preview.Remote = captured.Host
		return preview, nil
	}
	if err != nil && !errors.Is(err, channels.ErrCapturedFileMetadataOnly) {
		return nil, err
	}
	// Metadata-only capture can only fall back to a root-confined LIVE file
	// on the owning execution node; it is deliberately labelled live.
	// Live-file preview still requires the owning execution node. A replica
	// must never probe its own disk for an unrelated path.
	if err := s.requireMeshTarget(channelID, topicID, ""); err != nil {
		return nil, err
	}

	remote := strings.TrimSpace(msg.SenderRemote)
	if remote == "" && (msg.SenderType == channels.SenderMember || msg.SenderType == channels.SenderExternal) {
		matchedID := false
		for _, m := range ch.Members {
			if msg.SenderID != "" && m.ID == msg.SenderID {
				remote = strings.TrimSpace(m.Remote)
				matchedID = true
				break
			}
		}
		if !matchedID && msg.SenderHandle != "" {
			for _, m := range ch.Members {
				if m.Handle == msg.SenderHandle {
					remote = strings.TrimSpace(m.Remote)
					break
				}
			}
		}
	}

	roots := previewRoots(s.store, ch, topic, hasTopic, remote, msg.SenderID, msg.SenderHandle)
	roots = append(roots, s.projectPreviewRoots(remote)...)
	roots = dedupePreviewRoots(roots)
	// Only the local desktop may open a referenced local plugin cache.
	// Paired devices and remote senders retain the original workspace roots.
	if caller, ok := protocol.CallerFromContext(ctx); ok && caller.Kind == protocol.CallerLocalIPC && remote == "" && msg.SenderType == channels.SenderMember {
		if dir := messageCacheDirectory(msg.Text, p.Path); dir != "" {
			root, err := resolveMessageCache(dir)
			if err != nil {
				return nil, previewProtocolError(err)
			}
			roots = []string{root}
		}
	}
	if len(roots) == 0 {
		return nil, protocol.Errorf(protocol.CodeNotFound, "no accessible workspace root for this file")
	}
	req := files.PreviewRequest{
		Roots:   roots,
		Path:    p.Path,
		Line:    p.Line,
		EndLine: p.EndLine,
		Offset:  p.Offset,
	}
	var preview files.Preview
	if remote != "" {
		var remoteBridge RemoteBridge
		if s.driver != nil {
			remoteBridge = s.driver.getRemote()
		}
		rb, ok := remoteBridge.(RemoteFileBridge)
		if !ok || rb == nil {
			return nil, protocol.Errorf(protocol.CodeBusy, "remote host is unavailable")
		}
		preview, err = rb.PreviewFile(ctx, remote, req)
		if err != nil {
			return nil, previewProtocolError(err)
		}
	} else {
		service := s.files
		if service == nil {
			service = files.New()
		}
		preview, err = service.Preview(ctx, req)
		if err != nil {
			return nil, previewProtocolError(err)
		}
	}
	preview.Remote = remote
	preview.Source = "live"
	return preview, nil
}

// previewRoots lists workspace roots for members assigned to remote in priority
// order: the sender's active topic worktree, other active worktrees, the
// sender's effective workdir, and other members' effective workdirs.
func previewRoots(store *channels.Store, ch channels.Channel, topic channels.Topic, hasTopic bool, remote, senderID, senderHandle string) []string {
	senderID = strings.TrimSpace(senderID)
	senderHandle = strings.TrimSpace(senderHandle)
	memberID := ""
	for _, m := range ch.Members {
		if senderID != "" && m.ID == senderID {
			memberID = m.ID
			break
		}
	}
	if memberID == "" && senderHandle != "" {
		for _, m := range ch.Members {
			if m.Handle == senderHandle {
				memberID = m.ID
				break
			}
		}
	}
	if memberID == "" {
		memberID = senderID
	}
	isSenderMember := func(m channels.Member) bool {
		if memberID != "" && m.ID == memberID {
			return true
		}
		return senderID == "" && senderHandle != "" && m.Handle == senderHandle
	}

	var senderWorktrees, otherWorktrees []string
	if hasTopic && store != nil {
		if worktrees, err := store.ListTopicWorktrees(topic.ID); err == nil {
			for _, wt := range worktrees {
				if wt.Status != "active" || strings.TrimSpace(wt.Remote) != remote {
					continue
				}
				dir := strings.TrimSpace(wt.WorktreePath)
				if dir == "" {
					continue
				}
				if memberID != "" && wt.MemberID == memberID {
					senderWorktrees = append(senderWorktrees, dir)
				} else {
					otherWorktrees = append(otherWorktrees, dir)
				}
			}
		}
	}

	var senderDirs, otherDirs []string
	for _, m := range ch.Members {
		if strings.TrimSpace(m.Remote) != remote {
			continue
		}
		dir := ""
		if hasTopic {
			dir = topic.EffectiveWorkDir(m)
		} else {
			dir = strings.TrimSpace(m.WorkDir)
		}
		if dir == "" {
			continue
		}
		if isSenderMember(m) {
			senderDirs = append(senderDirs, dir)
		} else {
			otherDirs = append(otherDirs, dir)
		}
	}

	var roots []string
	roots = append(roots, senderWorktrees...)
	roots = append(roots, otherWorktrees...)
	roots = append(roots, senderDirs...)
	roots = append(roots, otherDirs...)
	return roots
}

func (s *Service) projectPreviewRoots(remote string) []string {
	if s.projects == nil {
		return nil
	}
	projects, err := s.projects.Load()
	if err != nil {
		return nil
	}
	var roots []string
	for _, project := range projects {
		if strings.TrimSpace(project.Remote) != remote {
			continue
		}
		if dir := strings.TrimSpace(project.Path); dir != "" {
			roots = append(roots, dir)
		}
	}
	return roots
}

func dedupePreviewRoots(roots []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		out = append(out, root)
	}
	return out
}

func previewProtocolError(err error) error {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return err
	}
	switch {
	case errors.Is(err, files.ErrOutsideRoot), errors.Is(err, files.ErrInvalid),
		errors.Is(err, files.ErrNotAFile), errors.Is(err, files.ErrNotADirectory):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	case errors.Is(err, files.ErrNotFound):
		return protocol.Errorf(protocol.CodeNotFound, "%v", err)
	case errors.Is(err, context.DeadlineExceeded):
		return protocol.Errorf(protocol.CodeTimeout, "%v", err)
	case errors.Is(err, context.Canceled):
		return protocol.Errorf(protocol.CodeTimeout, "%v", err)
	}
	return err
}
