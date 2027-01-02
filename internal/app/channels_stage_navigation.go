package app

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	stageRailMinPrompts         = 5
	stageRailMaxMarks           = 20
	stageRailPageSize           = 60
	stageRailMaxCached          = 1000
	stageRailWidth      float32 = 34
	stageRailPitch      float32 = 14
)

type channelStageMark struct {
	id                        int64
	title                     string
	created                   time.Time
	artifacts                 int
	replies, files, tests     int
	status, lifecycle, result string
	countKnown                bool
}

type channelStageNavigationState struct {
	channelID, topicID string
	stages             map[int64]channelStageMark
	prompts            map[int64]channelStageMark
	metaStarted        bool
	metaLoaded         bool
	metaAt             time.Time
	metaRevision       uint64
	loading            bool
	nextBefore         int64
	nextID             string
	rawBefore          int64
	rawDone            bool
	err                string
	rev                uint64
	seekSeq            uint64
}

// Limit before copying to avoid retaining a whole conversation body in the
// navigational projection. Keep readable paragraphs while removing empty lines.
func stageRailExcerpt(text string, limit int) string {
	if len(text) > 4096 {
		text = strings.ToValidUTF8(text[:4096], "")
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if clean := strings.Join(strings.Fields(line), " "); clean != "" {
			lines = append(lines, clean)
		}
	}
	r := []rune(strings.Join(lines, "\n"))
	if len(r) > limit {
		return strings.TrimSpace(string(r[:limit])) + "…"
	}
	return string(r)
}

func stageRailProjection(it protocol.Deliverable) channelStageMark {
	title := it.RequestExcerpt
	if title == "" {
		title = it.RequestTitle
	}
	if title == "" {
		title = it.Title
	}
	title = stageRailExcerpt(title, 360)
	if title == "" {
		title = t("消息请求", "Message request")
	}
	result := it.TaskResult
	if result == "" {
		result = it.Summary
	}
	result = stageRailExcerpt(deliverablePlainExcerpt(result), 180)
	if result == title {
		result = ""
	}
	m := channelStageMark{id: it.RequestMessageID, title: title,
		artifacts: max(it.ArtifactCount, len(it.Artifacts)), replies: it.ReplyCount,
		files: it.FileCount, tests: it.TestCount, status: it.TaskStatus,
		lifecycle: it.Status, result: result, countKnown: true}
	if it.RequestCreatedAt > 0 {
		m.created = time.UnixMilli(it.RequestCreatedAt)
	} else if it.CreatedAt > 0 {
		m.created = time.UnixMilli(it.CreatedAt)
	}
	return m
}

// The local message supplies more complete original wording than the bounded
// stage excerpt, and the stage supplies authoritative result/count metadata.
func stageRailMergePrompt(projection, prompt channelStageMark) channelStageMark {
	projection.id = prompt.id
	if prompt.title != "" {
		projection.title = prompt.title
	}
	if !prompt.created.IsZero() {
		projection.created = prompt.created
	}
	return projection
}

// Keep only bounded metadata, never message bodies or tool logs.
func (n *channelStageNavigationState) mergeStages(items []protocol.Deliverable) {
	for _, it := range items {
		if it.Kind != "stage" || it.RequestMessageID <= 0 || it.TopicID != n.topicID || it.ChannelID != n.channelID {
			continue
		}
		m := stageRailProjection(it)
		if len(n.stages) < stageRailMaxCached || n.stages[m.id].id != 0 {
			n.stages[m.id] = m
		}
	}
}

// Sample long conversations proportionally while always retaining the oldest,
// newest and current marker. No extra side panel or scroll rail is created.
func sampleStageNavigation(marks []channelStageMark, limit int, active int64) []channelStageMark {
	if limit < 3 {
		limit = 3
	}
	if len(marks) <= limit {
		return marks
	}
	out := make([]channelStageMark, 0, limit)
	for i := 0; i < limit; i++ {
		index := (i*(len(marks)-1) + (limit-1)/2) / (limit - 1)
		out = append(out, marks[index])
	}
	if active > 0 && !slices.ContainsFunc(out, func(m channelStageMark) bool { return m.id == active }) {
		if i := slices.IndexFunc(marks, func(m channelStageMark) bool { return m.id == active }); i >= 0 {
			slot := 1
			// Replace the nearest interior sample, based on chronology.
			best := len(marks)
			for j := 1; j < len(out)-1; j++ {
				k := (j*(len(marks)-1) + (limit-1)/2) / (limit - 1)
				d := k - i
				if d < 0 {
					d = -d
				}
				if d < best {
					best, slot = d, j
				}
			}
			out[slot] = marks[i]
			slices.SortFunc(out, func(x, y channelStageMark) int {
				if x.id < y.id {
					return -1
				}
				if x.id > y.id {
					return 1
				}
				return 0
			})
		}
	}
	return out
}

func activeStageNavigation(marks []channelStageMark, rowID int64) int64 {
	if len(marks) == 0 || rowID <= 0 {
		return 0
	}
	i := len(marks) - 1
	for i >= 0 && marks[i].id > rowID {
		i--
	}
	if i < 0 {
		return 0
	}
	return marks[i].id
}
func (a *App) stageNavigationVisibleRow(topicID string) int64 {
	st := a.channels
	v := st.timelineViewport
	if v == nil || v.topicID != topicID || v.list == nil || st.rowListTopic != topicID {
		return 0
	}
	first, last := v.list.Visible()
	// While following the live end the last turn is current; otherwise
	// choose the turn containing the first visible conversation row.
	if v.list.AtEnd() && last > 0 {
		first = last - 1
	}
	if first < 0 || first >= len(st.rowListEntries) {
		return 0
	}
	return st.rowListEntries[first].id
}

func stageNavigationTooltip(m channelStageMark) string {
	count := t("成果数量待读取", "Artifact count not loaded")
	if m.countKnown {
		count = fmt.Sprintf(t("%d 份成果", "%d artifacts"), m.artifacts)
	}
	at := ""
	if !m.created.IsZero() {
		at = m.created.Local().Format("01-02 15:04") + " · "
	}
	return m.title + "\n" + at + count
}

// A stage jump loads forward from the old request, unlike a generic
// message link whose history page ends at the target. This lets the reader
// immediately see the associated AI responses and artifacts.
func (a *App) jumpToStageNavigation(n *channelStageNavigationState, id int64) {
	st := a.channels
	if st == nil || st.stageNavigation != n || st.activeTopicID != n.topicID || id <= 0 {
		return
	}
	n.seekSeq++
	seq := n.seekSeq
	rows := a.channelRowsForTopic(n.topicID, st.timelineMessages(n.topicID))
	i := channelRowIndexForMessage(rows, id)
	nearHistoryEnd := st.history.topic == n.topicID && st.history.newer && i >= 0 && i >= len(rows)-2
	if !nearHistoryEnd && (i >= 0 || channelRowIndexForMessage(a.channelRowsForTopic(n.topicID, st.messages[n.topicID]), id) >= 0) {
		a.jumpToChannelMessage(n.topicID, id)
		return
	}
	if !a.channelStoreReady() {
		return
	}
	initialHistory := st.history
	initialHighlight := st.highlightMsgID
	gw := a.channelGW()
	go func() {
		page, older, newer, err := gw.TopicPage(n.topicID, id, true, channelPageSize)
		a.post(func() {
			if a.channels != st || st.stageNavigation != n || n.seekSeq != seq || st.activeTopicID != n.topicID || a.mode() != protocol.WorkspaceChannels || a.activeDeliverablePreview() != nil {
				return
			}
			// Respect a manual history/link jump made during the request.
			if st.highlightMsgID != initialHighlight || st.history.topic != initialHistory.topic || len(st.history.page) != len(initialHistory.page) || len(st.history.page) > 0 && st.history.page[0].ID != initialHistory.page[0].ID {
				return
			}
			if err != nil {
				a.err = err.Error()
				return
			}
			if len(page) == 0 || page[0].ID != id {
				a.err = t("此阶段原消息已不可用。", "The original stage message is unavailable.")
				return
			}
			st.history = channelHistory{topic: n.topicID, page: page, older: older, newer: newer}
			st.highlightMsgID = id
			a.redrawChannelTimeline(id)
		})
	}()
}

// Distance-based magnification keeps hit boxes fixed while the rendered ticks
// form a smooth wheel-like lens around the cursor. A few neighboring marks
// participate; the effect disappears when leaving the rail.
func stageRailMagnification(index int, pointer float32) float32 {
	if pointer < -1 {
		return 0
	}
	d := math.Abs(float64(float32(index) - pointer))
	if d >= 3 {
		return 0
	}
	return float32((1 + math.Cos(math.Pi*d/3)) / 2)
}

func stageNavigationTip(p Palette, btn ui.Element, mark channelStageMark, ordinal, total int, current bool) {
	btn.TooltipPlacement(ui.Placement{Side: ui.SideLeft, Align: s.Center, Offset: 10})
	ui.TooltipBase(btn, stageNavigationTooltip(mark), func(tip ui.Element) {
		tip.Style(s.Width(340), s.MaxWidth(340), s.Padding(14, 16), s.Gap(10), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Shadow(s.BoxShadow{Y: 8, Blur: 26, Color: s.RGBA(0, 0, 0, .22)})).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
				ui.Text(fmt.Sprintf(t("阶段 %d / %d", "Stage %d / %d"), ordinal, total)).Style(s.FontSize(11.5), s.FontWeight(550), s.TextColor(p.Muted))
				if current {
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(p.Brand))
					ui.Text(t("当前位置", "Current")).Style(s.FontSize(11), s.TextColor(p.Brand))
				}
				ui.Spacer()
				if !mark.created.IsZero() {
					ui.Text(mark.created.Local().Format("01-02 15:04")).Style(s.FontSize(11), s.TextColor(p.Faint))
				}
			})
			ui.Text(mark.title).Style(s.Width(s.Fill), s.Font(conversationFontFamily()), s.FontSize(13.5), s.FontWeight(400), s.LineHeight(1.5), s.TextColor(p.Ink), s.MaxLines(8), s.Ellipsis("…"))
			if mark.result != "" {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
				ui.Text(t("处理结果", "Result")).Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.Muted))
				ui.Text(mark.result).Style(s.Width(s.Fill), s.Font(conversationFontFamily()), s.FontSize(12), s.FontWeight(400), s.LineHeight(1.45), s.TextColor(p.Muted), s.MaxLines(4), s.Ellipsis("…"))
			}
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
				if mark.countKnown {
					label, tint := stageTaskStatus(p, mark.status, mark.lifecycle)
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(tint))
						ui.Text(label).Style(s.FontSize(11), s.TextColor(tint))
					})
					ui.Text(fmt.Sprintf(t("%d 条回复", "%d replies"), mark.replies)).Style(s.FontSize(11), s.TextColor(p.Muted))
					ui.Text(fmt.Sprintf(t("%d 份成果", "%d artifacts"), mark.artifacts)).Style(s.FontSize(11), s.TextColor(p.Muted))
					if mark.files > 0 {
						ui.Text(fmt.Sprintf(t("%d 个文件", "%d files"), mark.files)).Style(s.FontSize(11), s.TextColor(p.Muted))
					}
					if mark.tests > 0 {
						ui.Text(fmt.Sprintf(t("%d 项测试", "%d tests"), mark.tests)).Style(s.FontSize(11), s.TextColor(p.Muted))
					}
				} else {
					ui.Text(t("历史消息 · 成果未读取", "History · artifacts not loaded")).Style(s.FontSize(11), s.TextColor(p.Muted))
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
				ui.Text(t("点击定位原消息", "Click to jump to original message")).Style(s.FontSize(11), s.TextColor(p.Faint))
				ui.Spacer()
				if icon := Chrome("arrow-right"); icon != nil {
					ui.Icon(icon).Style(s.Width(12), s.Height(12), s.TextColor(p.Faint))
				}
			})
		})
	})
}

func (a *App) stageRailHasOlder(n *channelStageNavigationState) bool {
	st := a.channels
	return n.nextBefore > 0 || (!n.rawDone && st.older[n.topicID] && len(n.prompts) < stageRailMaxCached)
}

// Read the existing stage projection asynchronously; no new server contract
// and no RPC during layout on short chats. Cursor pagination is explicit.
func (a *App) loadStageNavigation(n *channelStageNavigationState, more bool) {
	if n.loading || !a.channelStoreReady() {
		return
	}
	if more && n.nextBefore == 0 {
		a.loadEarlierStagePrompts(n)
		return
	}
	n.loading, n.metaStarted, n.err = true, true, ""
	n.metaRevision = a.channels.revision
	n.rev++
	before, id := int64(0), ""
	if more {
		before, id = n.nextBefore, n.nextID
	}
	gw := a.channelGW()
	go func() {
		var out deliverableList
		err := gw.rpc(protocol.MethodChannelsDeliverablesList, map[string]any{"channel_id": n.channelID, "topic_id": n.topicID, "limit": stageRailPageSize, "before": before, "before_id": id}, &out)
		a.post(func() {
			if a.channels == nil || a.channels.stageNavigation != n {
				return
			}
			n.loading = false
			n.metaAt = time.Now()
			if err != nil {
				n.err = err.Error()
			} else {
				n.mergeStages(out.Items)
				if !n.metaLoaded || more {
					n.nextBefore, n.nextID = out.NextBefore, out.NextID
				}
				n.metaLoaded = true
				if len(n.stages) >= stageRailMaxCached {
					n.nextBefore, n.nextID = 0, ""
				}
			}
			n.rev++
			a.notifyChannelsUI()
		})
	}()
}
