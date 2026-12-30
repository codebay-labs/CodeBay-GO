package channelsapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// defaultTopicStateLimit bounds channels.topic.state when the caller omits an
// explicit limit; it matches the desktop channel page size.
const defaultTopicStateLimit = 200

// desktopPageBudget bounds the encoded messages of one desktop page. About
// 1 MiB of the 4 MiB IPC frame limit stays free for the response envelope,
// member sync and topic metadata so a topic with large tool logs or inline
// images still opens instead of failing with payload_too_large (postmortem
// 015).
const desktopPageBudget = 3 << 20

const desktopTruncatedMarker = "…[truncated]…"

// mapStoreErr converts store-level not-found errors into the standard RPC
// contract code so clients can tell a missing row from a server fault.
func mapStoreErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, channels.ErrNotFound) {
		return protocol.Errorf(protocol.CodeNotFound, "%v", err)
	}
	return err
}

func desktopMessageSize(msg channels.Message) int {
	raw, err := json.Marshal(msg)
	if err != nil {
		return 0
	}
	return len(raw)
}

// clipDesktopField trims one string to at most limit bytes at a rune boundary
// and appends a truncation marker. A non-positive limit keeps the marker only.
func clipDesktopField(raw string, limit int, tail bool) string {
	if raw == "" {
		return ""
	}
	s := strings.ToValidUTF8(raw, "")
	if limit >= len(s) {
		return s
	}
	if limit <= 0 {
		return desktopTruncatedMarker
	}
	if tail {
		start := len(s) - limit
		for start < len(s) && !utf8.RuneStart(s[start]) {
			start++
		}
		return desktopTruncatedMarker + "\n" + s[start:]
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + desktopTruncatedMarker
}

// clipDesktopTools returns a copy of msg whose tool output/detail fields are
// each capped at limit bytes. The original message is never mutated.
func clipDesktopTools(msg channels.Message, limit int) channels.Message {
	out := msg
	if len(msg.Tools) == 0 {
		return out
	}
	out.Tools = make([]channels.ToolSummary, len(msg.Tools))
	copy(out.Tools, msg.Tools)
	for i := range out.Tools {
		if len(out.Tools[i].Output) > limit {
			out.Tools[i].Output = clipDesktopField(out.Tools[i].Output, limit, true)
		}
		if len(out.Tools[i].Detail) > limit {
			out.Tools[i].Detail = clipDesktopField(out.Tools[i].Detail, limit, false)
		}
	}
	return out
}

// fitDesktopMessage returns a copy of msg whose encoded JSON fits budget. It
// first shrinks overlong tool output/detail as little as needed, then drops
// image payloads and turn context, and finally trims the message text. The
// stored row is never modified.
func fitDesktopMessage(msg channels.Message, budget int) channels.Message {
	if budget <= 0 || desktopMessageSize(msg) <= budget {
		return msg
	}
	fit := func(m channels.Message) bool { return desktopMessageSize(m) <= budget }
	base := msg
	out := msg
	maxField := 0
	for _, tool := range msg.Tools {
		if len(tool.Output) > maxField {
			maxField = len(tool.Output)
		}
		if len(tool.Detail) > maxField {
			maxField = len(tool.Detail)
		}
	}
	if maxField > 0 {
		best := clipDesktopTools(base, 0)
		if fit(best) {
			lo, hi := 0, maxField
			for lo <= hi {
				mid := lo + (hi-lo)/2
				cand := clipDesktopTools(base, mid)
				if fit(cand) {
					best = cand
					lo = mid + 1
				} else {
					hi = mid - 1
				}
			}
		}
		out = best
	}
	if fit(out) {
		return out
	}
	if len(out.Images) > 0 {
		out.Images = nil
	}
	if fit(out) {
		return out
	}
	if out.Context != nil {
		out.Context = nil
	}
	if fit(out) {
		return out
	}
	raw := strings.ToValidUTF8(out.Text, "")
	out.Text = ""
	if fit(out) {
		best := out
		lo, hi := 0, len(raw)
		for lo <= hi {
			mid := lo + (hi-lo)/2
			cand := out
			cand.Text = clipDesktopField(raw, mid, true)
			if fit(cand) {
				best = cand
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		return best
	}
	// Last resort: the metadata or tool markers alone overflow a tiny budget;
	// drop tool rows so the page still carries a valid message frame.
	out.Tools = nil
	out.Images = nil
	out.Context = nil
	out.Text = ""
	return out
}

// boundDesktopMessages keeps the contiguous newest suffix (forward=false) or
// oldest prefix (forward=true) whose encoded JSON fits budget. When the
// boundary message alone exceeds budget it is returned as a clipped copy so a
// page is never empty; trimmed reports whether messages were left out.
func boundDesktopMessages(msgs []channels.Message, forward bool, budget int) (kept []channels.Message, trimmed bool) {
	if len(msgs) == 0 {
		return nil, false
	}
	if budget <= 0 {
		budget = desktopPageBudget
	}
	sizes := make([]int, len(msgs))
	for i := range msgs {
		sizes[i] = desktopMessageSize(msgs[i])
	}
	total := 0
	if forward {
		for i := 0; i < len(msgs); i++ {
			if total+sizes[i] <= budget {
				kept = append(kept, msgs[i])
				total += sizes[i]
				continue
			}
			if len(kept) == 0 {
				clipped := fitDesktopMessage(msgs[i], budget)
				kept = append(kept, clipped)
				if i+1 < len(msgs) {
					trimmed = true
				}
				break
			}
			trimmed = true
			break
		}
		return kept, trimmed
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if total+sizes[i] <= budget {
			kept = append(kept, msgs[i])
			total += sizes[i]
			continue
		}
		if len(kept) == 0 {
			clipped := fitDesktopMessage(msgs[i], budget)
			kept = append(kept, clipped)
			if i > 0 {
				trimmed = true
			}
			break
		}
		trimmed = true
		break
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept, trimmed
}

// topicStateResponse mirrors the desktop channelTopicStateResult shape.
type topicStateResponse struct {
	PendingCount int                                 `json:"pending_count"`
	Sync         map[string]channels.TopicMemberSync `json:"sync"`
	Latest       int64                               `json:"latest"`
	Messages     []channels.Message                  `json:"messages"`
	Older        bool                                `json:"older"`
}

type editPreviewResponse struct {
	Count   int   `json:"count"`
	Through int64 `json:"through"`
}

func (s *Service) channelPreviews(_ context.Context, _ json.RawMessage) (any, error) {
	return s.store.ListChannelPreviews()
}

func (s *Service) channelSetAvatar(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID     string `json:"id"`
		Avatar string `json:"avatar"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	if err := s.store.SetChannelAvatar(p.ID, p.Avatar); err != nil {
		return nil, mapStoreErr(err)
	}
	s.emitMeta(p.ID, "")
	return map[string]bool{"ok": true}, nil
}

func (s *Service) channelSetPinned(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID     string `json:"id"`
		Pinned bool   `json:"pinned"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	if err := s.store.SetChannelPinned(p.ID, p.Pinned); err != nil {
		return nil, mapStoreErr(err)
	}
	s.emitMeta(p.ID, "")
	return map[string]bool{"ok": true}, nil
}

func (s *Service) knownSessions(_ context.Context, _ json.RawMessage) (any, error) {
	return s.store.ListKnownSessionIDs()
}

func (s *Service) topicDefault(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID  string `json:"channel_id"`
		EnsureMain bool   `json:"ensure_main"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	if channelID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	ch, err := s.store.GetChannel(channelID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if p.EnsureMain {
		_, hadMain := ch.MainTopic()
		top, err := s.store.EnsureMainTopic(channelID)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		if !hadMain {
			s.emitMeta(channelID, top.ID)
		}
		return map[string]any{"topic_id": top.ID, "topic": top}, nil
	}
	creates := len(ch.Topics) == 0
	topicID, err := s.store.DefaultTopicID(channelID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if creates {
		s.emitMeta(channelID, topicID)
	}
	return map[string]any{"topic_id": topicID}, nil
}

func (s *Service) topicGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID string `json:"topic_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	topicID := strings.TrimSpace(p.TopicID)
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	top, err := s.store.GetTopic(topicID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return top, nil
}

// topicState returns everything the desktop needs to render a topic header and
// its latest page in one round trip, matching the local channelTopicStateResult
// semantics: pending count and member sync are best-effort, messages are newest
// limit rows, and older reports that earlier pages exist.
func (s *Service) topicState(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		MaxBytes int    `json:"max_bytes"`
		TopicID  string `json:"topic_id"`
		Limit    int    `json:"limit"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.MaxBytes < 0 || pageBudget(false, p.MaxBytes) < 4096 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid budget")
	}
	topicID := strings.TrimSpace(p.TopicID)
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	limit := p.Limit
	if limit <= 0 {
		limit = defaultTopicStateLimit
	}
	var out topicStateResponse
	if n, err := s.store.PendingCount(topicID); err == nil {
		out.PendingCount = n
	}
	if syncMap, _, latest, err := s.store.ListTopicMemberSync(topicID); err == nil {
		out.Sync = syncMap
		out.Latest = latest
	}
	msgs, err := s.store.ListTopicMessages(topicID, limit+1)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if len(msgs) > limit {
		out.Older = true
		msgs = msgs[1:]
	}
	kept, trimmed := boundDesktopMessages(msgs, false, pageBudget(false, p.MaxBytes))
	if trimmed {
		out.Older = true
	}
	out.Messages = kept
	return out, nil
}

func (s *Service) topicMemberState(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID  string `json:"topic_id"`
		MemberID string `json:"member_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	topicID := strings.TrimSpace(p.TopicID)
	memberID := strings.TrimSpace(p.MemberID)
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	if memberID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "member_id is required")
	}
	sessionID, lastSeen, err := s.store.GetTopicMemberState(topicID, memberID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return map[string]any{"session_id": sessionID, "last_seen": lastSeen}, nil
}

func (s *Service) topicSetVerify(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID  string          `json:"channel_id"`
		TopicID    string          `json:"topic_id"`
		Verify     channels.Verify `json:"verify"`
		SystemNote string          `json:"system_note"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	topicID := strings.TrimSpace(p.TopicID)
	if channelID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	top, err := s.store.SetTopicVerify(topicID, p.Verify)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if note := strings.TrimSpace(p.SystemNote); note != "" && s.hub != nil {
		s.hub.PostSystemNote(channelID, topicID, note)
	}
	s.emitMeta(channelID, topicID)
	return top, nil
}

func (s *Service) topicPostSystemNote(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		Text      string `json:"text"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	topicID := strings.TrimSpace(p.TopicID)
	if channelID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	if strings.TrimSpace(p.Text) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "text is required")
	}
	if s.hub != nil {
		s.hub.PostSystemNote(channelID, topicID, p.Text)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Service) threadSummaries(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	if channelID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	sums, err := s.store.ListThreadSummaries(channelID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return sums, nil
}

func (s *Service) threadOpen(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		MessageID int64  `json:"message_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	if channelID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	if p.MessageID <= 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message_id is required")
	}
	msg, err := s.store.GetMessage(p.MessageID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if msg.ChannelID != channelID {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message does not belong to channel")
	}
	thread, err := s.store.FindOrCreateMessageThread(channelID, msg)
	if err != nil {
		return nil, err
	}
	s.emitMeta(channelID, thread.ID)
	return thread, nil
}

func (s *Service) memberGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		MemberID string `json:"member_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	memberID := strings.TrimSpace(p.MemberID)
	if memberID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "member_id is required")
	}
	m, err := s.store.GetMember(memberID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return memberWithAvatar(m), nil
}

func (s *Service) profilesGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	profile, err := s.store.GetMemberProfile(id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return profile, nil
}

func (s *Service) messagesGet(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.MessageID <= 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message_id is required")
	}
	if topicID := strings.TrimSpace(p.TopicID); topicID != "" {
		msg, err := s.store.TopicMessage(topicID, p.MessageID)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		return msg, nil
	}
	msg, err := s.store.GetMessage(p.MessageID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return msg, nil
}

func (s *Service) messagesSearchIDs(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID  string `json:"topic_id"`
		Query    string `json:"query"`
		BeforeID int64  `json:"before_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	topicID := strings.TrimSpace(p.TopicID)
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	ids, err := s.store.SearchTopicMessageIDs(topicID, p.Query, p.BeforeID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return ids, nil
}

func (s *Service) editPreview(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	topicID := strings.TrimSpace(p.TopicID)
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	if p.MessageID <= 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message_id is required")
	}
	count, through, err := s.store.EditPreview(topicID, p.MessageID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return editPreviewResponse{Count: count, Through: through}, nil
}

func (s *Service) knowledgeSaveMessage(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	topicID := strings.TrimSpace(p.TopicID)
	if channelID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	if topicID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "topic_id is required")
	}
	if p.MessageID <= 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "message_id is required")
	}
	item, err := s.store.SaveMessageToKnowledge(channelID, topicID, p.MessageID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	s.emitMeta(channelID, "")
	return item, nil
}

func (s *Service) knowledgeSavedIDs(_ context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(p.ChannelID)
	if channelID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "channel_id is required")
	}
	ids, err := s.store.SavedMessageIDs(channelID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return ids, nil
}
