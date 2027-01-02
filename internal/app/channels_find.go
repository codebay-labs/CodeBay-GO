package app

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

// channelFindHighlightState is the reactive snapshot read by mounted
// TextHighlighters. CurrentID is derived from the same findMatches/findIdx
// used by the counter and navigation so the orange mark never drifts from the
// "N/M" status.
type channelFindHighlightState struct {
	Active    bool
	Query     string
	CurrentID int64
}

func (st *channelsState) channelFindHighlightState() channelFindHighlightState {
	if st == nil || !st.findHighlight {
		return channelFindHighlightState{}
	}
	q := strings.TrimSpace(st.findLastQuery)
	if q == "" {
		q = strings.TrimSpace(st.findQuery)
	}
	if q == "" || len(st.findMatches) == 0 || st.findIdx < 0 || st.findIdx >= len(st.findMatches) {
		return channelFindHighlightState{}
	}
	return channelFindHighlightState{
		Active:    true,
		Query:     q,
		CurrentID: st.findMatches[st.findIdx],
	}
}

// publishChannelFindHighlight updates the mounted highlight signal only when
// the derived snapshot changes, so typing and navigation repaint existing
// cards without remounting the timeline.
func (st *channelsState) publishChannelFindHighlight() {
	if st == nil || st.findHLSig == nil {
		return
	}
	next := st.channelFindHighlightState()
	if st.findHLSig.Peek() != next {
		st.findHLSig.Set(next)
	}
}

func (a *App) channelFindHighlighter(msgID int64) *ui.TextHighlight {
	st := a.channels
	if st == nil || st.findHLSig == nil {
		return nil
	}
	sig := st.findHLSig
	return &ui.TextHighlight{
		Terms: func() []string {
			state := sig.Get()
			if !state.Active || state.Query == "" {
				return nil
			}
			return []string{state.Query}
		},
		Current: func() int {
			state := sig.Get()
			if state.Active && state.CurrentID == msgID {
				return 0
			}
			return -1
		},
	}
}

func (a *App) highlightChannelText(el ui.Element, msgID int64) ui.Element {
	if hl := a.channelFindHighlighter(msgID); hl != nil {
		return el.HighlightText(hl)
	}
	return el
}

// channelFindHighlightSlots coordinates the separate highlighters mounted for
// one message (header, tools, markdown body, error, footer). The first mounted
// container with a visible match marks its first match as current; later
// containers render ordinary highlights so a message never shows two oranges.
type channelFindHighlightSlots struct {
	msgID int64
	slots []*channelFindHighlightSlot
}

type channelFindHighlightSlot struct {
	order int
	hl    *ui.TextHighlight
}

func newChannelFindHighlightSlots(msgID int64) *channelFindHighlightSlots {
	return &channelFindHighlightSlots{msgID: msgID}
}

func (s *channelFindHighlightSlots) highlighter(a *App, order int) *ui.TextHighlight {
	if s == nil {
		return nil
	}
	st := a.channels
	if st == nil || st.findHLSig == nil {
		return nil
	}
	sig := st.findHLSig
	slot := &channelFindHighlightSlot{order: order}
	slot.hl = &ui.TextHighlight{
		Terms: func() []string {
			state := sig.Get()
			if !state.Active || state.Query == "" {
				return nil
			}
			return []string{state.Query}
		},
		Current: func() int {
			state := sig.Get()
			if !state.Active || state.CurrentID != s.msgID {
				return -1
			}
			for _, prev := range s.slots {
				if prev.order < order && prev.hl != nil && prev.hl.Count() > 0 {
					return -1
				}
			}
			return 0
		},
	}
	s.slots = append(s.slots, slot)
	st.findHLSlotsDirty = true
	ui.OnCleanup(func() {
		for i, prev := range s.slots {
			if prev == slot {
				s.slots = append(s.slots[:i], s.slots[i+1:]...)
				st.findHLSlotsDirty = true
				return
			}
		}
	})
	return slot.hl
}

func (a *App) highlightChannelElWithSlots(el ui.Element, slots *channelFindHighlightSlots, order int) ui.Element {
	if hl := slots.highlighter(a, order); hl != nil {
		return el.HighlightText(hl)
	}
	return el
}

func (st *channelsState) clearChannelFind() {
	st.findOpen = false
	st.findQuery = ""
	st.findLastQuery = ""
	st.findTopicID = ""
	st.findMatches = nil
	st.findIdx = 0
	st.findHighlight = false
	st.findCacheRev = 0
	st.publishChannelFindHighlight()
}

func (a *App) channelModalBlockingFind() bool {
	st := a.channels
	if st == nil {
		return false
	}
	return st.chModalOpen || st.topicModalOpen || st.memModalOpen ||
		st.polModalOpen || st.verModalOpen || st.edit != nil ||
		st.confirmDeleteID != "" || st.confirmDeleteTopicID != ""
}

func (a *App) openChannelFind() {
	a.ensureChannelsLoaded()
	if a.channelModalBlockingFind() {
		return
	}
	_, top, ok := a.activeTopic()
	if !ok || top.ID == "" {
		return
	}
	st := a.channels
	if st.findTopicID != top.ID {
		st.findQuery = ""
		st.findLastQuery = ""
		st.findMatches = nil
		st.findIdx = 0
		st.findHighlight = false
		st.findCacheRev = 0
	}
	st.findOpen = true
	st.findTopicID = top.ID
	st.findFocusSeq++
	st.publishChannelFindHighlight()
	a.notifyChannelsUI()
}

func (a *App) closeChannelFind() {
	st := a.channels
	if st == nil {
		return
	}
	hadHighlight := st.findHighlight
	st.clearChannelFind()
	if hadHighlight {
		st.highlightMsgID = 0
		a.redrawChannelTimeline(0)
	}
	a.notifyChannelsUI()
}

func (a *App) toggleChannelFind() {
	st := a.channels
	if st == nil {
		return
	}
	if st.findOpen {
		a.closeChannelFind()
		return
	}
	a.openChannelFind()
}

func channelMessageMatches(ch channels.Channel, msg channels.Message, q string) (matched bool, toolsOnly bool) {
	idTag := fmt.Sprintf("#%d", msg.ID)
	senderLabel := msg.SenderName
	if mem, ok := ch.MemberByID(msg.SenderID); ok && strings.TrimSpace(mem.Label()) != "" {
		senderLabel = mem.Label()
	}
	textHit := strings.EqualFold(idTag, q) ||
		strings.Contains(strings.ToLower(msg.Text), q) ||
		strings.Contains(strings.ToLower(msg.Error), q) ||
		strings.Contains(strings.ToLower(msg.SenderName), q) ||
		strings.Contains(strings.ToLower(msg.SenderHandle), q) ||
		strings.Contains(strings.ToLower(senderLabel), q)
	toolHit := false
	for _, tl := range msg.Tools {
		if strings.Contains(strings.ToLower(tl.Name), q) ||
			strings.Contains(strings.ToLower(tl.Detail), q) ||
			strings.Contains(strings.ToLower(tl.Command), q) ||
			strings.Contains(strings.ToLower(tl.Output), q) ||
			strings.Contains(strings.ToLower(tl.Phase), q) {
			toolHit = true
			break
		}
	}
	return textHit || toolHit, toolHit && !textHit
}

func channelRowMatches(ch channels.Channel, row channelDisplayRow, q string) (matched bool, toolsOnly bool) {
	m, only := channelMessageMatches(ch, row.msg, q)
	textHit := m && !only
	toolHit := m && only
	for _, p := range row.extraPosts {
		pm, pOnly := channelMessageMatches(ch, p, q)
		if pm {
			if pOnly {
				toolHit = true
			} else {
				textHit = true
			}
		}
	}
	for _, f := range row.extraFiles {
		fm, fOnly := channelMessageMatches(ch, f, q)
		if fm {
			if fOnly {
				toolHit = true
			} else {
				textHit = true
			}
		}
	}
	return textHit || toolHit, toolHit && !textHit
}

func (a *App) computeChannelFindMatches(ch channels.Channel, topicID, rawQuery string) []int64 {
	st := a.channels
	if st == nil || topicID == "" {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(rawQuery))
	if q == "" {
		return nil
	}
	seen := map[int64]bool{}
	var ids []int64
	addID := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	loaded := st.messages[topicID]
	var earliestLoadedID int64
	if len(loaded) > 0 {
		earliestLoadedID = loaded[0].ID
		for _, row := range a.channelRowsForTopic(topicID, loaded) {
			if ok, _ := channelRowMatches(ch, row, q); ok {
				addID(row.msg.ID)
			}
		}
	}

	if st.older[topicID] && a.channelStoreReady() {
		if olderIDs, err := a.channelGW().SearchTopicMessageIDs(topicID, q, earliestLoadedID); err == nil {
			for _, id := range olderIDs {
				addID(id)
			}
		}
	}

	if st.history.topic == topicID && len(st.history.page) > 0 {
		// Map folded posts on the currently displayed history page to their visible parent row.
		for _, row := range a.channelRowsForTopic(topicID, st.history.page) {
			if ok, _ := channelRowMatches(ch, row, q); ok {
				addID(row.msg.ID)
			}
		}
	}

	slices.Sort(ids)
	return ids
}

func (a *App) channelFindToolsOnlyForID(ch channels.Channel, topicID string, targetID int64, rawQuery string) bool {
	st := a.channels
	q := strings.ToLower(strings.TrimSpace(rawQuery))
	if st == nil || q == "" {
		return false
	}
	check := func(msgs []channels.Message) (found, toolsOnly bool) {
		for _, row := range a.channelRowsForTopic(topicID, msgs) {
			if row.msg.ID == targetID {
				matched, only := channelRowMatches(ch, row, q)
				return matched, matched && only
			}
		}
		return false, false
	}
	if st.history.topic == topicID {
		if found, only := check(st.history.page); found {
			return only
		}
	}
	_, only := check(st.messages[topicID])
	return only
}

func (a *App) focusChannelFindMatch(topicID string) {
	st := a.channels
	if st == nil || len(st.findMatches) == 0 {
		return
	}
	if st.findIdx < 0 {
		st.findIdx = 0
	} else if st.findIdx >= len(st.findMatches) {
		st.findIdx = len(st.findMatches) - 1
	}
	targetID := st.findMatches[st.findIdx]
	ch, _ := a.activeChannel()
	q := st.findLastQuery
	if strings.TrimSpace(q) == "" {
		q = st.findQuery
	}
	if a.channelFindToolsOnlyForID(ch, topicID, targetID, q) {
		if st.expandedTools == nil {
			st.expandedTools = map[int64]bool{}
		}
		st.expandedTools[targetID] = true
	}
	st.findHighlight = true
	st.publishChannelFindHighlight()
	a.jumpToChannelMessage(topicID, targetID)
}

func (a *App) onChannelFindQueryChanged(topicID, next string) {
	st := a.channels
	if st == nil || topicID == "" {
		return
	}
	q := strings.TrimSpace(next)
	st.findTopicID = topicID
	st.findLastQuery = q
	if q == "" {
		st.findMatches = nil
		st.findIdx = 0
		if st.findHighlight {
			st.findHighlight = false
			st.highlightMsgID = 0
			a.redrawChannelTimeline(0)
		}
		st.findCacheRev = st.revision
		st.publishChannelFindHighlight()
		return
	}
	ch, _ := a.activeChannel()
	matches := a.computeChannelFindMatches(ch, topicID, q)
	st.findMatches = matches
	if len(matches) == 0 {
		st.findIdx = 0
		if st.findHighlight {
			st.findHighlight = false
			st.highlightMsgID = 0
			a.redrawChannelTimeline(0)
		}
		st.findCacheRev = st.revision
		st.publishChannelFindHighlight()
		return
	}
	st.findIdx = len(matches) - 1
	a.focusChannelFindMatch(topicID)
	st.findCacheRev = st.revision
}

func (a *App) stepChannelFind(topicID string, delta int) {
	st := a.channels
	if st == nil || topicID == "" {
		return
	}
	q := strings.TrimSpace(st.findQuery)
	if st.findCacheRev != st.revision || st.findTopicID != topicID || q != st.findLastQuery {
		var prevID int64
		if st.findIdx >= 0 && st.findIdx < len(st.findMatches) {
			prevID = st.findMatches[st.findIdx]
		}
		ch, _ := a.activeChannel()
		st.findMatches = a.computeChannelFindMatches(ch, topicID, q)
		st.findTopicID = topicID
		st.findLastQuery = q
		st.findCacheRev = st.revision
		if prevID > 0 {
			if idx := slices.Index(st.findMatches, prevID); idx >= 0 {
				st.findIdx = idx
			}
		}
	}
	if len(st.findMatches) == 0 {
		return
	}
	st.findIdx = (st.findIdx + delta + len(st.findMatches)) % len(st.findMatches)
	a.focusChannelFindMatch(topicID)
	st.findCacheRev = st.revision
}

// Refresh matches when background messages change while the search stays open.
func (a *App) refreshChannelFindMatches(top channels.Topic) {
	st := a.channels
	q := strings.TrimSpace(st.findQuery)
	if q != "" && (st.findCacheRev != st.revision || st.findTopicID != top.ID || q != st.findLastQuery) {
		var prevID int64
		if st.findIdx >= 0 && st.findIdx < len(st.findMatches) {
			prevID = st.findMatches[st.findIdx]
		}
		curCh, _ := a.activeChannel()
		st.findMatches = a.computeChannelFindMatches(curCh, top.ID, q)
		st.findTopicID = top.ID
		st.findLastQuery = q
		st.findCacheRev = st.revision
		if len(st.findMatches) == 0 {
			st.findIdx = 0
		} else if prevID > 0 {
			if idx := slices.Index(st.findMatches, prevID); idx >= 0 {
				st.findIdx = idx
			} else if st.findIdx >= len(st.findMatches) {
				st.findIdx = len(st.findMatches) - 1
			}
		} else if st.findIdx >= len(st.findMatches) {
			st.findIdx = len(st.findMatches) - 1
		}
	}
	if q != "" {
		if len(st.findMatches) > 0 {
			if st.findIdx < 0 || st.findIdx >= len(st.findMatches) {
				st.findIdx = len(st.findMatches) - 1
			}
			// Matches may appear later from streaming text even when the
			// query first had none; keep the highlight state and focus id
			// aligned with the current match list.
			st.findHighlight = true
			st.highlightMsgID = st.findMatches[st.findIdx]
		} else if st.findHighlight {
			st.findHighlight = false
			st.highlightMsgID = 0
		}
	}
	st.publishChannelFindHighlight()
}

func (a *App) channelFindOverlay(ch channels.Channel, top channels.Topic) {
	st := a.channels
	if st == nil {
		return
	}
	type overlayShellKey struct {
		open    bool
		seq     uint64
		topicID string
	}
	channelRegion(a, func() overlayShellKey { return overlayShellKey{st.findOpen, st.findFocusSeq, top.ID} }, func() {
		if !st.findOpen {
			return
		}
		p := a.palette
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(v, _ bool) {
			if !v && st.findOpen {
				a.closeChannelFind()
			}
		})
		panelDialog(open, func(panel ui.Element) {
			panel.Style(s.Width(dialogWidth(540, 48)), s.MaxWidth(540))
			a.desktopDialogHeader(t("搜索消息", "Search messages"), t("关闭搜索", "Close find"), func() { open.Set(false) })
			querySig := bindUI(&st.findQuery)
			ui.Watch(querySig.Get, func(next, prev string) {
				if next != prev && strings.TrimSpace(next) != st.findLastQuery {
					a.onChannelFindQueryChanged(top.ID, next)
				}
			})
			panelSearchRow(p, func() {
				in := ui.TextInputBase(querySig)
				in.OnTextKey(func(k ui.TextKey) bool {
					switch k.Key {
					case ui.KeyEscape:
						open.Set(false)
						return true
					case ui.KeyEnter:
						if k.Mods == ui.Shift {
							a.stepChannelFind(top.ID, -1)
						} else {
							a.stepChannelFind(top.ID, 1)
						}
						return true
					}
					return false
				})
				in.Key(fmt.Sprintf("ch-find-input:%s:%d", top.ID, st.findFocusSeq)).AutoFocus().Placeholder(t("输入关键词", "Enter keyword")).Label(t("搜索当前话题内容", "Search in this topic")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.Background(s.Transparent), s.BorderWidth(0), s.PlaceholderColor(p.Faint))
			}).Style(s.Height(36), s.Width(s.Fill))
			type statusKey struct {
				q          string
				idx, total int
				rev        uint64
			}
			channelRegion(a, func() statusKey {
				return statusKey{strings.TrimSpace(st.findQuery), st.findIdx, len(st.findMatches), st.revision}
			}, func() {
				a.refreshChannelFindMatches(top)
				q := strings.TrimSpace(st.findQuery)
				ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Align(s.Center), s.Gap(4)).Children(func() {
					if q == "" {
						ui.Text(t("最近消息", "Recent messages")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1))
					} else if len(st.findMatches) == 0 {
						ui.Text(t("无匹配", "No matches")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1))
					} else {
						ui.Textf(t("%d 条匹配", "%d matches"), len(st.findMatches)).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1))
						ui.Textf("%d/%d", st.findIdx+1, len(st.findMatches)).Style(s.FontSize(11), s.TextColor(p.Muted))
					}
					a.channelFooterIconButton("chevron-up", t("上一处", "Previous match"), t("上一处（Shift+Enter）", "Previous match (Shift+Enter)"), func() { a.stepChannelFind(top.ID, -1) })
					a.channelFooterIconButton("chevron-down", t("下一处", "Next match"), t("下一处（Enter）", "Next match (Enter)"), func() { a.stepChannelFind(top.ID, 1) })
				})
				// Reuse the cached timeline and match IDs. Unloaded history shows its
				// ID rather than issuing a network request for each search row.
				cached := map[int64]channels.Message{}
				for _, msg := range st.messages[top.ID] {
					cached[msg.ID] = msg
				}
				for _, msg := range st.timelineMessages(top.ID) {
					cached[msg.ID] = msg
				}
				ids := append([]int64(nil), st.findMatches...)
				if q == "" {
					for id, msg := range cached {
						if msg.SenderType != channels.SenderSystem && id > 0 {
							ids = append(ids, id)
						}
					}
					slices.Sort(ids)
				}
				slices.Reverse(ids)
				if len(ids) == 0 {
					return
				}
				listUI(nil, len(ids), func(i int) {
					id := ids[i]
					msg, found := cached[id]
					label := fmt.Sprintf("#%d", id)
					preview := t("历史消息 · 点击定位", "Earlier message · Click to locate")
					name := label
					if found {
						preview = channelQuotePreview(msg)
						name = msg.SenderName
						if msg.SenderType == channels.SenderUser {
							name = t("我", "Me")
						} else if m, ok := ch.MemberByID(msg.SenderID); ok {
							name = m.Label()
						}
						if name == "" {
							name = label
						}
						name += " · " + msg.CreatedAt.Format("01-02 15:04")
					}
					selected := len(st.findMatches) > 0 && st.findIdx >= 0 && st.findIdx < len(st.findMatches) && st.findMatches[st.findIdx] == id
					row := ui.ButtonBase().Style(s.Height(48), s.Width(s.Fill), s.Padding(0, 9), s.Radius(6), s.Gap(9), s.Align(s.Center), s.Hover(s.Background(p.Hover))).Label(fmt.Sprintf(t("搜索结果 #%d", "Search result #%d"), id)).Tooltip(preview)
					if selected {
						row.Style(s.Background(p.SelectedRow))
					}
					row.Children(func() {
						ui.Icon(Chrome("message-circle")).Style(s.Width(16), s.Height(16), s.TextColor(p.Muted), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							ui.Text(name).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
							ui.Text(preview).Style(s.FontSize(13), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
						})
						ui.Icon(Chrome("chevron-right")).Style(s.Width(12), s.Height(12), s.TextColor(p.Faint))
					})
					row.OnClick(func() {
						// Dismiss the modal before focusing the selected result so
						// the timeline remains readable with the match highlighted.
						st.findOpen = false
						if idx := slices.Index(st.findMatches, id); q != "" && idx >= 0 {
							st.findIdx = idx
							a.focusChannelFindMatch(top.ID)
						} else {
							a.jumpToChannelMessage(top.ID, id)
						}
						open.Set(false)
						st.publishChannelFindHighlight()
						a.notifyChannelsUI()
					})
				}).Style(s.Width(s.Fill), s.Height(dialogHeight(float32(min(340, max(120, len(ids)*48))), 120)), s.MinHeight(0))
			})
		})
	})
}
