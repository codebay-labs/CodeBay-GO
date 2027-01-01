package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/htmlbundle"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type deliverableChange = protocol.DeliverableChange
type deliverableItem = protocol.Deliverable
type deliverableList = protocol.DeliverableList

type channelDeliverableState struct {
	channelID, topicID       string
	selected, loading, dirty bool
	loaded                   bool
	err                      string
	items                    []deliverableItem
	nextBefore               int64
	nextID                   string
	expanded                 map[string]bool
	detail                   *deliverableDetail
	stage                    *channelDeliverableStage
	focus                    *channelDeliverableFocus
	requests                 map[string]*deliverableRequestView
}

type channelDeliverableFocus struct {
	topicID        string
	rootID         int64
	task           string
	loading, dirty bool
	err            string
	item           *deliverableItem
}
type deliverableRequestView struct {
	expanded, loading, loaded bool
	text, err                 string
}
type channelDeliverableStage struct {
	id, topicID            string
	loading, loaded, dirty bool
	err                    string
	items                  []deliverableItem
	nextBefore             int64
	nextID                 string
}
type deliverableDetail struct {
	path, mode string
	loading    bool
	err        string
	text       string
	diff       *editor.DiffState
	source     *editor.State
}

func deliverableScope(ch channelScope, top channelTopic) string {
	if !ch.IsDM() && top.IsMain {
		return ""
	}
	return top.ID
}
func (a *App) toggleDeliverables(ch channelScope, top channelTopic, open bool) {
	d := &a.channels.dock
	d.knowledgeOpen = false
	if d.deliverables == nil || d.deliverables.channelID != ch.ID || d.deliverables.topicID != deliverableScope(ch, top) {
		d.deliverables = &channelDeliverableState{channelID: ch.ID, topicID: deliverableScope(ch, top), expanded: make(map[string]bool)}
	}
	state := d.deliverables
	state.selected = open
	if open {
		d.workOpen = false
		d.memberID = ""
		state.focus = nil
		a.loadChannelDeliverables(state, false)
	}
	a.notifyChannelsUI()
}
func (a *App) deliverablesSelected() bool {
	d := a.channels.dock.deliverables
	return d != nil && d.selected
}

func (a *App) loadChannelDeliverables(d *channelDeliverableState, appendPage bool) {
	if d.loading {
		d.dirty = d.dirty || !appendPage
		return
	}
	d.loading, d.err, d.dirty = true, "", false
	before, beforeID := int64(0), ""
	if appendPage {
		before, beforeID = d.nextBefore, d.nextID
	}
	gw := a.channelGW()
	a.notifyChannelsUI()
	go func() {
		var out deliverableList
		err := gw.rpc(protocol.MethodChannelsDeliverablesList, map[string]any{"channel_id": d.channelID, "topic_id": d.topicID, "before": before, "before_id": beforeID, "limit": 30}, &out)
		a.post(func() {
			if a.channels == nil || a.channels.dock.deliverables != d {
				return
			}
			d.loading = false
			if err != nil {
				d.err = err.Error()
			} else {
				d.loaded = true
				if !appendPage {
					d.items = nil
				}
				seen := make(map[string]bool, len(d.items))
				for _, item := range d.items {
					seen[item.ID] = true
				}
				for _, item := range out.Items {
					if !seen[item.ID] && item.ChannelID == d.channelID && (d.topicID == "" || item.TopicID == d.topicID) {
						d.items = append(d.items, item)
						seen[item.ID] = true
					}
				}
				d.nextBefore, d.nextID = out.NextBefore, out.NextID
				if d.stage != nil && !appendPage {
					a.loadDeliverableStage(d, d.stage, false)
				}
			}
			a.notifyChannelsUI()
			if d.dirty && d.selected {
				a.loadChannelDeliverables(d, false)
			}
		})
	}()
}

func (a *App) refreshVisibleDeliverables(channelID, topicID string) {
	if a.channels == nil {
		return
	}
	d := a.channels.dock.deliverables
	if d == nil || !d.selected || d.channelID != channelID || (d.topicID != "" && topicID != "" && d.topicID != topicID) {
		return
	}
	if d.focus != nil {
		if topicID != "" && topicID != d.focus.topicID {
			return
		}
		a.loadDeliverableFocus(d, d.focus)
	} else {
		a.loadChannelDeliverables(d, false)
	}
}

func deliverableStatus(p Palette, status string) (string, s.Color) {
	switch strings.ToLower(status) {
	case "published":
		return t("已发布", "Published"), p.Brand
	case "done", "completed", "complete", "passed", "success", "succeeded":
		return t("完成", "Done"), p.Green
	case "failed", "error":
		return t("失败", "Failed"), p.Red
	case "running", "streaming", "in_progress", "in-progress":
		return t("进行中", "Running"), p.Brand
	case "interrupted", "cancelled", "canceled":
		return t("中断", "Interrupted"), p.Amber
	case "pending", "planned":
		return t("待处理", "Pending"), p.Amber
	case "blocked":
		return t("阻塞", "Blocked"), p.Amber
	default:
		return t("状态未记录", "Status unrecorded"), p.Muted
	}
}

func (a *App) channelDeliverablesPanel(ch channelScope, top channelTopic) {
	d := a.channels.dock.deliverables
	if d == nil {
		return
	}
	p := a.palette
	channelRegion(a, func() string {
		return fmt.Sprintf("%t:%t:%s:%d:%d", d.loading, d.loaded, d.err, len(d.items), d.nextBefore)
	}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(12, 14, 6, 14), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(3), s.MinWidth(0)).Children(func() {
				ui.Text(t("成果中心", "Deliverables")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				label := t("当前话题 · 需求阶段", "This topic · request stages")
				if d.topicID == "" {
					label = t("全部话题 · 需求阶段", "All topics · request stages")
				}
				if ch.IsDM() {
					label = t("当前私聊 · 需求阶段", "This DM · request stages")
				}
				if d.focus != nil {
					label = fmt.Sprintf(t("当前阶段 · #%d", "Current stage · #%d"), d.focus.rootID)
				}
				ui.Text(label).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
			})
			uploadTopic := top.ID
			if d.focus != nil {
				uploadTopic = d.focus.topicID
			}
			if ch.Collaboration.SharedFilesEnabled() && uploadTopic != "" && !isDraftTopicID(uploadTopic) {
				a.workGhostAction("deliverables-upload", "plus", t("上传文件", "Share file"), t("上传到话题，作为独立共享记录", "Upload into the topic as a standalone shared record"), false, func() { a.pickTopicArtifact(uploadTopic) })
			}
			a.workGhostAction("deliverables-refresh", "refresh", t("刷新", "Refresh"), t("重新读取已有成果记录", "Reload recorded deliverables"), false, func() {
				if d.focus != nil {
					a.loadDeliverableFocus(d, d.focus)
				} else {
					a.loadChannelDeliverables(d, false)
				}
			})
		})
		scrollKey := "deliverables:" + ch.ID + ":" + top.ID
		if d.focus != nil {
			scrollKey += fmt.Sprintf(":focus:%d", d.focus.rootID)
		}
		ui.ScrollView().Key(scrollKey).TrackScroll(a.scrollState(scrollKey)).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(6, 14, 14, 14), s.Gap(10)).Children(func() {
			if d.focus != nil {
				a.channelFocusedDeliverable(ch, d)
				return
			}
			if d.err != "" {
				ui.Text(t("无法加载成果：", "Unable to load deliverables: ")+d.err).Style(s.FontSize(metaFont), s.TextColor(p.Red))
				if len(d.items) == 0 {
					return
				}
			}
			if d.loading && len(d.items) == 0 {
				ui.Text(t("正在读取成果…", "Loading deliverables…")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
				return
			}
			if len(d.items) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Gap(7), s.Padding(16), s.Background(p.Surface), s.Radius(10), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
					ui.Text(t("还没有成果记录", "No deliverables recorded")).Style(panelSection(p.Ink))
					ui.Text(t("每条需求消息及其协作接力形成一个阶段；旧会话没有可靠关联时不会强行归组。", "Each request and its collaboration form one stage. Older records without reliable links remain ungrouped.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
				})
				return
			}
			var stages, ungrouped []deliverableItem
			for _, item := range d.items {
				if item.Kind == "stage" {
					stages = append(stages, item)
				} else {
					ungrouped = append(ungrouped, item)
				}
			}
			if len(stages) > 0 {
				ui.Text(t("需求阶段", "Request stages")).Style(panelSection(p.Ink))
				for _, item := range stages {
					a.channelDeliverableStageCard(ch, d, item)
				}
			}
			if len(ungrouped) > 0 {
				ui.Text(t("其他记录", "Other records")).Style(panelSection(p.Ink))
				ui.Text(t("历史或手动共享内容，未关联到可靠的需求阶段。", "Historical or manually shared content with no reliable request link.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
				for _, item := range ungrouped {
					a.channelDeliverableCard(ch, d, item)
				}
			}
			if d.nextBefore != 0 {
				a.workGhostAction("deliverables-older", "chevron-down", t("加载更早成果", "Load older"), "", false, func() { a.loadChannelDeliverables(d, true) })
			}
		})
	})
	watchUI(func() *deliverableDetail { return d.detail }, func(detail *deliverableDetail) {
		if detail != nil {
			a.channelDeliverableDetail(d, detail)
		}
	})
}

func (a *App) channelDeliverableCard(ch channelScope, d *channelDeliverableState, item deliverableItem) {
	p := a.palette
	state, color := deliverableStatus(p, item.Status)
	expanded := d.expanded[item.ID]
	ui.Column().Key("deliverable:"+item.ID).Style(s.Width(s.Fill), s.Padding(11), s.Gap(8), s.Background(p.Surface), s.Radius(10), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
			if m, ok := ch.MemberByID(item.MemberID); ok {
				a.memberMark(m, 24, p.Ink)
			} else {
				ui.Icon(Chrome("sparkles")).Style(s.Width(15), s.Height(15), s.TextColor(p.Brand))
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				author := item.Author
				if author == "" {
					author = t("作者未记录", "Author unrecorded")
				}
				ui.Text(author).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
				if item.CreatedAt > 0 {
					ui.Text(time.UnixMilli(item.CreatedAt).Local().Format("01-02 15:04")).Style(s.FontSize(10.5), s.TextColor(p.Muted))
				}
			})
			a.workKindBadge(state, color)
		})
		if d.topicID == "" && !(d.stage != nil && item.StageID == d.stage.id) {
			if top, ok := ch.TopicByID(item.TopicID); ok {
				ui.Text("# "+top.Title).Style(s.FontSize(10.5), s.TextColor(p.Brand), s.SingleLine(true), s.Ellipsis("…"))
			}
		}
		title := item.Title
		if title == "" || title == "Workspace changes" {
			title = t("本轮成果", "Turn deliverable")
		}
		if item.Kind == "reply" && title == "Historical reply" {
			title = t("历史回复", "Historical reply")
		}
		if item.Kind == "task_event" && title == "Task event" {
			title = t("任务事件", "Task event")
		}
		ui.Text(title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink), s.MaxLines(2))
		if item.Kind == "milestone" {
			a.workKindBadge(t("阶段里程碑", "Milestone"), p.Brand)
			ui.Text(fmt.Sprintf(t("关联 %d 项成果", "%d linked deliverables"), len(item.ResultIDs))).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
		}
		if item.Summary != "" && item.Summary != title {
			lines := int(3)
			if expanded {
				lines = 0
			}
			summary := item.Summary
			if item.Kind == "turn" && strings.HasSuffix(summary, " changed files observed") {
				summary = fmt.Sprintf(t("观测到 %d 个文件变更", "%d changed files observed"), len(item.Changes))
			}
			text := ui.Text(summary).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			if lines > 0 {
				text.Style(s.MaxLines(lines), s.Ellipsis("…"))
			}
		}
		var added, removed int
		for _, c := range item.Changes {
			added += c.Added
			removed += c.Removed
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			if len(item.Changes) > 0 {
				ui.Text(fmt.Sprintf(t("%d 个文件", "%d files"), len(item.Changes))).Style(s.FontSize(11.5), s.TextColor(p.Ink))
				ui.Text(fmt.Sprintf("+%d", added)).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Green))
				ui.Text(fmt.Sprintf("−%d", removed)).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Red))
			}
			if len(item.Artifacts) > 1 {
				ui.Text(fmt.Sprintf(t("%d 个交付文件", "%d delivered files"), len(item.Artifacts))).Style(s.FontSize(11.5), s.TextColor(p.Brand))
			}
			if len(item.Changes) == 0 && len(item.Artifacts) == 0 && item.Kind != "milestone" && item.Kind != "reply" && item.Kind != "task_event" {
				label := t("无文件快照记录", "No file snapshots recorded")
				if item.Coverage == "complete" {
					label = t("未观测到文件变更", "No file changes observed")
				}
				ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Muted))
			}

		})
		switch item.SyncState {
		case "partial":
			a.workKindBadge(t("部分内容暂不可读取", "Some content unavailable"), p.Amber)
		case "source_only":
			a.workKindBadge(t("部分内容需来源节点在线", "Some content requires origin online"), p.Amber)
		}

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Spacer()
			if (item.Kind == "turn" || item.Kind == "reply") && (item.Status == "error" || item.Status == "failed" || item.Status == "cancelled" || item.Status == "canceled") && item.MessageID > 0 {
				if m, ok := ch.MemberByID(item.MemberID); ok && m.Enabled {
					a.workGhostAction("deliv-resend:"+item.ID, "refresh", t("重试本轮", "Retry turn"), t("使用原始文本与图片重新发送", "Resend with original text and images"), false, func() {
						gw := a.channelGW()
						go func() {
							err := gw.ResendMessage(item.ChannelID, item.TopicID, item.MessageID)
							a.post(func() {
								if err != nil {
									a.err = err.Error()
									return
								}
								a.refreshChannelsCache(item.ChannelID, item.TopicID)
							})
						}()
					})
				}
			}
			if item.MessageID > 0 {
				a.deliverableJumpTag("deliv-jump:"+item.ID, item.ChannelID, item.TopicID, item.MessageID)
			}
			label, icon := t("查看详情", "Details"), "chevron-down"
			if expanded {
				label, icon = t("收起详情", "Collapse"), "chevron-up"
			}
			a.workGhostAction("deliv-detail:"+item.ID, icon, label, "", false, func() { d.expanded[item.ID] = !expanded; a.notifyChannelsUI() })
		})
		if expanded {
			a.channelDeliverableExpanded(d, item)
		}
	})
}

func deliverableCoverage(v string) string {
	switch v {
	case "reply_only", "historical_reply_only":
		return t("历史回复 · 未采集文件差异", "Historical reply · file diff not captured")
	case "task_event":
		return t("任务事件记录", "Task event record")
	case "artifact_only":
		return t("仅共享文件记录", "Shared artifact only")
	case "selected_results":
		return t("已关联所选成果", "Selected deliverables linked")
	case "baseline_unavailable":
		return t("未获得修改前快照", "Baseline snapshot unavailable")
	case "complete", "full":
		return t("已记录完整快照", "Complete snapshot recorded")
	case "partial":
		return t("仅记录部分修改", "Partial changes recorded")
	case "unknown", "none", "unavailable", "legacy_artifact":
		return t("未记录完整快照", "Full snapshot not recorded")
	default:
		return t("覆盖情况未确认", "Coverage unconfirmed")
	}
}
func (a *App) channelDeliverableExpanded(d *channelDeliverableState, item deliverableItem) {
	p := a.palette
	if item.Kind != "artifact" && item.Coverage != "" {
		ui.Text(deliverableCoverage(item.Coverage)).Style(s.FontSize(10.5), s.TextColor(p.Muted)).Tooltip(item.Coverage)
	}
	if item.Kind == "milestone" {
		for _, id := range item.ResultIDs {
			id := id
			title := id
			for _, linked := range d.items {
				if linked.ID == id {
					title = linked.Title
					break
				}
			}
			ui.Text(title).Style(s.FontSize(11), s.TextColor(p.Brand), s.MaxLines(2)).Tooltip(id)
		}
	}
	if item.Workdir != "" {
		ui.Text(item.Workdir).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.MaxLines(2)).Tooltip(item.Workdir)
	}
	if len(item.Changes) > 0 {
		ui.Text(t("修改文件", "Changed files")).Style(panelSection(p.Ink))
	}
	for i, c := range item.Changes {
		i, c := i, c
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(7), s.Background(p.Raised), s.Radius(6)).Children(func() {
			ui.Text(c.Path).Style(s.FontSize(11), s.TextColor(p.Ink), s.FontWeight(500), s.MaxLines(2)).Tooltip(c.Path)
			if c.BeforeSourceOnly || c.AfterSourceOnly || c.PatchSourceOnly {
				var sizes []string
				if c.BeforeSourceOnly {
					sizes = append(sizes, t("修改前 ", "Before ")+formatArtifactSize(c.BeforeSize))
				}
				if c.AfterSourceOnly {
					sizes = append(sizes, t("修改后 ", "After ")+formatArtifactSize(c.AfterSize))
				}
				if c.PatchSourceOnly {
					sizes = append(sizes, "Diff "+formatArtifactSize(c.PatchSize))
				}
				ui.Text(t("仅源节点：", "Source-only: ")+strings.Join(sizes, " · ")).Style(s.FontSize(10.5), s.TextColor(p.Amber), s.MaxLines(2)).Tooltip(t("源节点在线时按需读取，不会自动复制。", "Read on demand when the source node is online; no automatic copying."))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(changeOperation(c.Operation)).Style(s.FontSize(10.5), s.TextColor(p.Muted))
				ui.Text(fmt.Sprintf("+%d −%d", c.Added, c.Removed)).Style(s.FontSize(10.5), s.TextColor(p.Muted))
				if c.Attribution != "" {
					label := t("归因未确认", "Unconfirmed attribution")
					if c.Attribution == "observed" {
						label = t("观测到变更", "Change observed")
					}
					ui.Text(label).Style(s.FontSize(10), s.TextColor(p.Muted)).Tooltip(t("变更归因", "Change attribution"))
				}
				if c.PatchBlob != "" {
					a.workGhostAction(fmt.Sprintf("deliv-diff:%s:%d", item.ID, i), "git", t("Diff", "Diff"), "", true, func() { a.openDeliverableBlob(d, item, c, "diff", c.PatchBlob) })
				}
				if c.BeforeBlob != "" {
					a.workGhostAction(fmt.Sprintf("deliv-before:%s:%d", item.ID, i), "", t("修改前", "Before"), "", false, func() { a.openDeliverableBlob(d, item, c, "before", c.BeforeBlob) })
				}
				if c.AfterBlob != "" && (strings.HasSuffix(strings.ToLower(c.Path), ".html") || strings.HasSuffix(strings.ToLower(c.Path), ".htm")) {
					a.workGhostAction(fmt.Sprintf("deliv-html-snapshot:%s:%d", item.ID, i), "external-link", t("预览 HTML", "Preview HTML"), t("仅预览保存的单个 HTML，未发布资源不可用", "Only the captured HTML is available; unpublished assets are unavailable"), true, func() {
						gw := a.channelGW()
						a.beginDeliverableDemo(c.Path, func() ([]byte, string, error) {
							data, err := gw.deliverableBlob(item, c.AfterBlob)
							return data, "text/html", err
						})
					})
				}
				if c.AfterBlob != "" {
					a.workGhostAction(fmt.Sprintf("deliv-after:%s:%d", item.ID, i), "", t("修改后", "After"), "", false, func() { a.openDeliverableBlob(d, item, c, "after", c.AfterBlob) })
				}
				if c.OmissionReason != "" {
					ui.Text(t("部分内容未捕获", "Some content was not captured")).Style(s.FontSize(10.5), s.TextColor(p.Amber)).Tooltip(c.OmissionReason)
				}
				if c.PatchBlob == "" && c.BeforeBlob == "" && c.AfterBlob == "" {
					ui.Text(t("内容未保留", "Content not retained")).Style(s.FontSize(10), s.TextColor(p.Amber))
				}
			})
		})
	}
	a.channelDeliverableArtifactRows(item, item.Artifacts, true)
	if len(item.Tests) > 0 {
		ui.Text(t("验证记录", "Verification records")).Style(panelSection(p.Ink))
		for _, test := range item.Tests {
			test := test
			label, tint := deliverableStatus(p, test.Status)
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(test.Name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(11), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
					a.workKindBadge(label, tint)
				})
				if test.Output != "" {
					ui.Text(test.Output).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.MaxLines(4)).Tooltip(test.Output)
				}
			})
		}
	}
}

// Stage preview references and paged raw evidence may overlap. Render each
// immutable file/version once, without losing the original publication link.
func stageArtifactRefs(item deliverableItem, children []deliverableItem) []protocol.DeliverableArtifact {
	refs := make([]protocol.DeliverableArtifact, 0, len(item.Artifacts))
	seen := make(map[[2]int64]bool)
	add := func(r protocol.DeliverableArtifact) {
		key := [2]int64{r.ID, int64(r.Version)}
		if !seen[key] {
			refs = append(refs, r)
			seen[key] = true
		}
	}
	for _, r := range item.Artifacts {
		add(r)
	}
	for _, child := range children {
		for _, r := range child.Artifacts {
			if r.MessageID == 0 && child.Kind == "artifact" {
				r.MessageID = child.MessageID
			}
			add(r)
		}
	}
	return refs
}

func (a *App) channelDeliverableArtifactRows(item deliverableItem, refs []protocol.DeliverableArtifact, origins bool) {
	p := a.palette
	if len(refs) > 0 {
		ui.Text(t("交付文件", "Delivered files")).Style(panelSection(p.Ink))
	}
	for _, artifact := range refs {
		f := channelArtifact{ID: artifact.ID, Version: artifact.Version, Name: artifact.Name, Mime: artifact.Mime, Size: artifact.Size, Digest: artifact.Digest, Author: item.Author, Message: artifact.MessageID, SourceOnly: artifact.SourceOnly, SourceNode: artifact.SourceNode}
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(7), s.Background(p.Raised), s.Radius(6)).Children(func() {
			ui.Text(f.Name).Style(s.FontSize(11), s.TextColor(p.Ink), s.FontWeight(500), s.MaxLines(2)).Tooltip(f.Name)
			if artifact.SourceOnly {
				ui.Text(t("预览需来源节点在线", "Preview requires origin online")).Style(s.FontSize(10.5), s.TextColor(p.Amber)).Tooltip(t("源节点在线时按需读取；不会自动复制。", "Read on demand when source is online; no automatic copy."))
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
				if f.Version > 1 {
					a.workRefTag(fmt.Sprintf("v%d", f.Version))
				}
				ui.Text(formatArtifactSize(f.Size)).Style(s.FontSize(10.5), s.TextColor(p.Muted))
				ui.Spacer()
				if origins && f.Message > 0 {
					a.deliverableJumpTag(fmt.Sprintf("artifact-origin:%s:%d:%d", item.ID, f.ID, f.Version), item.ChannelID, item.TopicID, f.Message)
				}
				if isDeliverableHTML(f) {
					a.workGhostAction(fmt.Sprintf("deliv-html:%s:%d:%d", item.ID, f.ID, f.Version), "external-link", t("打开 Demo", "Open demo"), t("在隔离浏览器预览此不可变版本", "Preview immutable version in isolated browser"), true, func() { a.openDeliverableHTML(item.TopicID, f) })
				} else {
					a.workGhostAction(fmt.Sprintf("deliv-artifact:%s:%d:%d", item.ID, f.ID, f.Version), "folder", t("预览", "Preview"), t("预览此不可变版本", "Preview this immutable version"), false, func() { a.openDeliverableArtifact(item.TopicID, f) })
				}
			})
		})
	}
}

func changeOperation(v string) string {
	switch v {
	case "added", "add", "create", "created":
		return t("新增", "Added")
	case "deleted", "delete", "removed":
		return t("删除", "Deleted")
	case "modified", "modify", "changed":
		return t("修改", "Modified")
	case "renamed", "rename":
		return t("重命名", "Renamed")
	default:
		return t("变更", "Changed")
	}
}

const deliverablePreviewLimit = 4 * 1024 * 1024

func (g *channelGateway) deliverableBlob(item deliverableItem, hash string) ([]byte, error) {
	sourceOnly := false
	for _, c := range item.Changes {
		sourceOnly = sourceOnly || (c.BeforeBlob == hash && c.BeforeSourceOnly) || (c.AfterBlob == hash && c.AfterSourceOnly) || (c.PatchBlob == hash && c.PatchSourceOnly)
	}
	host, err := g.deliverableSourceHost(item.SourceNode, sourceOnly)
	if err != nil {
		return nil, err
	}
	var data []byte
	offset := 0
	for {
		var out struct {
			Hash       string `json:"hash"`
			Size       int    `json:"size"`
			Offset     int    `json:"offset"`
			Data       []byte `json:"data"`
			NextOffset int    `json:"next_offset"`
			Done       bool   `json:"done"`
		}
		params := map[string]any{"channel_id": item.ChannelID, "topic_id": item.TopicID, "deliverable_id": item.ID, "hash": hash, "offset": offset, "limit": 128 * 1024}
		if host != "" {
			params["host"] = host
		}
		err := g.rpc(protocol.MethodChannelsDeliverablesBlob, params, &out)
		if err != nil {
			return nil, err
		}
		if out.Hash != hash || out.Offset != offset || out.Size < 0 || out.Size > deliverablePreviewLimit || len(data)+len(out.Data) > out.Size {
			return nil, errors.New(t("内容超出预览上限或校验失败", "Content exceeds preview limit or failed verification"))
		}
		data = append(data, out.Data...)
		if out.Done {
			if len(data) != out.Size || !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(data)), hash) {
				return nil, errors.New(t("内容哈希不匹配", "Content digest mismatch"))
			}
			return data, nil
		}
		if out.NextOffset <= offset || out.NextOffset != len(data) {
			return nil, errors.New(t("内容分片无效", "Invalid content page"))
		}
		offset = out.NextOffset
	}
}
func (a *App) openDeliverableBlob(d *channelDeliverableState, item deliverableItem, c deliverableChange, mode, hash string) {
	detail := &deliverableDetail{path: c.Path, mode: mode, loading: true}
	d.detail = detail
	a.notifyChannelsUI()
	gw := a.channelGW()
	go func() {
		data, err := gw.deliverableBlob(item, hash)
		a.post(func() {
			if a.channels == nil || a.channels.dock.deliverables != d || d.detail != detail {
				return
			}
			detail.loading = false
			if err != nil {
				detail.err = deliverableReadError(err)
			} else {
				detail.text = string(data)
				if mode == "diff" {
					patch := protocol.ParseGitUnified(c.Path, detail.text)
					if len(patch.Hunks) > 0 || patch.Binary {
						state := &editor.DiffState{Layout: editor.DiffSplit, Theme: a.readOnlyEditorTheme(), Font: a.editorFont(), LineHeight: diffLineHeight, Indicators: editor.DiffBars, Inline: editor.DiffInlineWordAlt, ContextLines: 3}
						state.SetPatch(editorPatch(&patch))
						detail.diff = state
					}
				}
				if detail.diff == nil {
					detail.source = a.channelCodeEditor(c.Path, detail.text, nil)
				}
			}
			a.notifyChannelsUI()
		})
	}()
}
func (a *App) channelDeliverableDetail(d *channelDeliverableState, detail *deliverableDetail) {
	open := ui.NewSignal(true)
	panelDialog(open, func(panel ui.Element) {
		panel.Label(t("成果快照预览", "Deliverable snapshot preview")).Style(s.Width(dialogWidth(1040, 96)), s.Padding(14), s.MaxWidth(s.Percent(100))).Children(func() {
			p := a.palette
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(detail.path).Style(panelTitle(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
				ui.Text(t("不可变快照 · 只读", "Immutable snapshot · read only")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
				a.iconButton("x", t("关闭", "Close"), func() { open.Set(false) })
			})
			channelRegion(a, func() string { return fmt.Sprintf("%t:%s:%d", detail.loading, detail.err, len(detail.text)) }, func() {
				switch {
				case detail.loading:
					ui.Text(t("正在加载快照…", "Loading snapshot…")).Style(s.FontSize(12), s.TextColor(p.Muted))
				case detail.err != "":
					ui.Text(detail.err).Style(s.FontSize(12), s.TextColor(p.Red))
				case detail.diff != nil:
					editor.DiffView(detail.diff).Style(s.Width(s.Fill), s.Height(dialogHeight(620, 200)))
				case detail.source != nil:
					editor.View(detail.source).Style(s.Width(s.Fill), s.Height(dialogHeight(620, 200)))
				}
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown && d.detail == detail {
			d.detail = nil
			a.notifyChannelsUI()
		}
	})
}

func isDeliverableHTML(f channelArtifact) bool {
	name := strings.ToLower(f.Name)
	return f.Mime == htmlbundle.MIME || strings.HasPrefix(strings.ToLower(f.Mime), "text/html") || strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".htm")
}

type deliverableDemo struct {
	title   string
	loading bool
	err     string
	preview *htmlbundle.Preview
	web     *mygo.WebView
}

func (d *deliverableDemo) close() {
	if d.web != nil {
		d.web.Destroy()
		d.web = nil
	}
	if d.preview != nil {
		d.preview.Close()
		d.preview = nil
	}
}
func (a *App) openDeliverableHTML(topicID string, f channelArtifact) {
	gw := a.channelGW()
	channelID := a.deliverableChannelForTopic(topicID)
	a.beginDeliverableDemo(f.Name, func() ([]byte, string, error) {
		meta, data, err := gw.readDeliverableArtifact(channelID, topicID, f)
		if err == nil && (meta.ID != f.ID || (f.Version > 0 && meta.Version != f.Version) || (f.Digest != "" && meta.Digest != f.Digest)) {
			err = errors.New(t("成果版本校验失败", "Artifact version verification failed"))
		}
		mime := meta.Mime
		if mime != htmlbundle.MIME {
			mime = "text/html"
		}
		return data, mime, err
	})
}
func (a *App) beginDeliverableDemo(title string, load func() ([]byte, string, error)) {
	if a.channels == nil {
		return
	}
	dock := &a.channels.dock
	if dock.demo != nil {
		dock.demo.close()
	}
	demo := &deliverableDemo{title: title, loading: true}
	dock.demo = demo
	a.notifyChannelsUI()
	go func() {
		data, mime, err := load()
		var preview *htmlbundle.Preview
		if err == nil {
			preview, err = htmlbundle.StartPreview(data, mime)
		}
		a.post(func() {
			if a.channels == nil || a.channels.dock.demo != demo {
				if preview != nil {
					preview.Close()
				}
				return
			}
			demo.loading = false
			if err != nil {
				demo.err = deliverableReadError(err)
			} else {
				demo.preview = preview
				if a.win != nil {
					web, webErr := a.win.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{Untrusted: true, DevTools: mygo.DevToolsDisabled, Session: mygo.NewEphemeralSession()}})
					if webErr == nil {
						web.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
							if e.URL != preview.URL && !strings.HasPrefix(e.URL, preview.URL+"#") {
								e.PreventDefault()
							}
						})
						webErr = web.Page().LoadURL(preview.URL)
					}
					if webErr != nil {
						if web != nil {
							web.Destroy()
						}
						demo.err = webErr.Error()
					} else {
						demo.web = web
					}
				}
			}
			a.notifyChannelsUI()
		})
	}()
}
func (a *App) channelDeliverableDemoModal(demo *deliverableDemo) {
	if demo == nil {
		return
	}
	ui.OnCleanup(demo.close)
	open := ui.NewSignal(true)
	p := a.palette
	panelDialog(open, func(panel ui.Element) {
		panel.Label(t("隔离 Demo 预览", "Isolated demo preview")).Style(s.Width(dialogWidth(1180, 70)), s.Padding(12), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(demo.title).Style(panelTitle(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
				a.workKindBadge(t("隔离预览 · 无应用权限", "Isolated · No app access"), p.Green)
				a.iconButton("x", t("关闭", "Close"), func() { open.Set(false) })
			})
			ui.Text(t("仅预览已保存内容，外部或未发布资源不可用。", "Only saved content is rendered; external or unpublished assets are unavailable.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Padding(2, 0, 6, 0))
			channelRegion(a, func() string { return fmt.Sprintf("%t:%s:%p", demo.loading, demo.err, demo.web) }, func() {
				if demo.loading {
					ui.Text(t("正在加载不可变 Demo…", "Loading immutable demo…")).Style(s.TextColor(p.Muted))
					return
				}
				if demo.err != "" {
					ui.Text(t("内置预览无法打开：", "Could not open embedded preview: ")+demo.err).Style(s.FontSize(12), s.TextColor(p.Red))
					if demo.preview != nil {
						a.workGhostAction("demo-external", "external-link", t("在浏览器打开隔离预览", "Open isolated preview in browser"), "", false, func() {
							if err := mygo.Shell.OpenExternal(demo.preview.URL); err != nil {
								a.notifyToast(ui.Toast{Title: err.Error(), Type: "error"})
							}
						})
					}
					return
				}
				if demo.web != nil {
					ui.WebView(demo.web).Label(t("Demo 内容", "Demo content")).Style(s.Width(s.Fill), s.Height(dialogHeight(720, 160)), s.Radius(8), s.BorderWidth(1), s.BorderColor(p.Hairline))
					return
				}
				// The headless UI tester owns no native window.
				ui.Box().Style(s.Width(s.Fill), s.Height(dialogHeight(600, 160)), s.Radius(8), s.Background(p.Raised)).Children(func() {
					ui.Text(t("隔离预览已准备就绪", "Isolated preview ready")).Style(s.TextColor(p.Muted), s.Padding(12))
				})
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown {
			demo.close()
			if a.channels != nil && a.channels.dock.demo == demo {
				a.channels.dock.demo = nil
				a.notifyChannelsUI()
			}
		}
	})
}

func sourceNodeLabel(node int) string {
	if node > 0 {
		return fmt.Sprintf(t("源节点 #%d", "Origin node #%d"), node)
	}
	return t("源节点", "Origin node")
}
func deliverableReadError(err error) string {
	msg := err.Error()
	if strings.Contains(strings.ToLower(msg), "host_unavailable") || strings.Contains(strings.ToLower(msg), "source unavailable") || strings.Contains(strings.ToLower(msg), "source node") {
		return t("源节点当前不可用，请连接源节点后重试。", "Source node unavailable. Connect to the origin and retry.") + " " + msg
	}
	return msg
}

// Resolve a source by the fresh mesh slot, never by an old work directory or
// the member's execution host. Host-routed RPC still enforces authorization.
func (g *channelGateway) deliverableSourceHost(slot int, sourceOnly bool) (string, error) {
	if !sourceOnly || slot == 0 {
		return "", nil
	}
	var topology protocol.MeshTopology
	if err := g.rpc(protocol.MethodMeshTopology, map[string]any{}, &topology); err != nil {
		return "", errors.New(t("无法确认源节点，未读取内容。", "Could not verify the source node; content was not fetched."))
	}
	return sourceHostFromTopology(topology, slot)
}
func sourceHostFromTopology(topology protocol.MeshTopology, slot int) (string, error) {
	if slot == topology.LocalSlot {
		return "", nil
	}
	host := ""
	for _, node := range topology.Nodes {
		if node.Slot != slot || node.Retired || node.Local {
			continue
		}
		if node.Host == "" || host != "" {
			return "", errors.New(t("源节点地址未确认。", "Source node address is not verified."))
		}
		host = node.Host
	}
	if host == "" || !topology.Active {
		return "", errors.New(t("源节点当前不可用，请在源节点打开或重新连接。", "Source node unavailable. Open it on the origin or reconnect."))
	}
	return host, nil
}

func (a *App) deliverableChannelForTopic(topicID string) string {
	if a.channels != nil {
		for _, ch := range a.channels.list {
			if _, ok := ch.TopicByID(topicID); ok {
				return ch.ID
			}
		}
	}
	return ""
}
func (g *channelGateway) readDeliverableArtifact(channelID, topicID string, f channelArtifact) (channelArtifact, []byte, error) {
	if f.Version <= 0 || f.Digest == "" {
		if f.SourceOnly {
			return f, nil, errors.New(t("源文件缺少不可变版本标识", "Missing immutable source version identity"))
		}
		return g.Artifact(topicID, f.ID, f.Version)
	}
	if channelID == "" {
		return f, nil, errors.New(t("无法确认成果所属群聊", "Could not resolve the artifact channel"))
	}
	if f.Size < 0 || f.Size > htmlbundle.MaxArchive {
		return f, nil, errors.New(t("文件超过 16 MiB 预览上限", "Artifact exceeds 16 MiB preview limit"))
	}
	host, err := g.deliverableSourceHost(f.SourceNode, f.SourceOnly)
	if err != nil {
		return f, nil, err
	}
	var data []byte
	offset := 0
	for {
		var out protocol.DeliverableBlob
		params := map[string]any{"channel_id": channelID, "topic_id": topicID, "id": f.ID, "version": f.Version, "hash": f.Digest, "offset": offset, "limit": 128 * 1024}
		if host != "" {
			params["host"] = host
		}
		if err = g.rpc(protocol.MethodChannelsDeliverablesArtifactBlob, params, &out); err != nil {
			return f, nil, err
		}
		if out.Hash != f.Digest || out.Size != f.Size || out.Offset != offset || len(data)+len(out.Data) > out.Size {
			return f, nil, errors.New(t("文件版本校验失败", "Artifact version verification failed"))
		}
		data = append(data, out.Data...)
		if out.Done {
			if len(data) != f.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != f.Digest {
				return f, nil, errors.New(t("文件哈希不匹配", "Artifact digest mismatch"))
			}
			return f, data, nil
		}
		if out.NextOffset <= offset || out.NextOffset != len(data) {
			return f, nil, errors.New(t("文件分片无效", "Invalid artifact chunk"))
		}
		offset = out.NextOffset
	}
}

func (a *App) toggleDeliverableStage(d *channelDeliverableState, id, topicID string) {
	if id == "" || topicID == "" {
		return
	}
	if d.stage != nil && d.stage.id == id {
		d.stage = nil
		a.notifyChannelsUI()
		return
	}
	stage := &channelDeliverableStage{id: id, topicID: topicID}
	d.stage = stage
	a.loadDeliverableStage(d, stage, false)
}
func (a *App) loadDeliverableStage(d *channelDeliverableState, stage *channelDeliverableStage, appendPage bool) {
	if stage.loading {
		stage.dirty = stage.dirty || !appendPage
		return
	}
	stage.loading, stage.dirty, stage.err = true, false, ""
	before, beforeID := int64(0), ""
	if appendPage {
		before, beforeID = stage.nextBefore, stage.nextID
	}
	gw := a.channelGW()
	a.notifyChannelsUI()
	go func() {
		var out deliverableList
		err := gw.rpc(protocol.MethodChannelsDeliverablesList, map[string]any{"channel_id": d.channelID, "topic_id": stage.topicID, "stage_id": stage.id, "before": before, "before_id": beforeID, "limit": 30}, &out)
		a.post(func() {
			if a.channels == nil || a.channels.dock.deliverables != d || d.stage != stage {
				return
			}
			stage.loading = false
			if err != nil {
				stage.err = err.Error()
			} else {
				stage.loaded = true
				if !appendPage {
					stage.items = nil
				}
				seen := map[string]bool{}
				for _, item := range stage.items {
					seen[item.ID] = true
				}
				for _, item := range out.Items {
					if item.Kind != "stage" && item.StageID == stage.id && item.ChannelID == d.channelID && item.TopicID == stage.topicID && !seen[item.ID] {
						stage.items = append(stage.items, item)
						seen[item.ID] = true
						if _, configured := d.expanded[item.ID]; !configured && (len(item.Changes)+len(item.Artifacts)+len(item.Tests) > 0) {
							d.expanded[item.ID] = true
						}
					}
				}
				stage.nextBefore, stage.nextID = out.NextBefore, out.NextID
			}
			a.notifyChannelsUI()
			if stage.dirty {
				a.loadDeliverableStage(d, stage, false)
			}
		})
	}()
}
func (a *App) channelDeliverableStageCard(ch channelScope, d *channelDeliverableState, item deliverableItem) {
	p := a.palette
	expanded := d.stage != nil && d.stage.id == item.StageID
	label, tint := stageTaskStatus(p, item.TaskStatus, item.Status)
	ui.Column().Key("stage:"+item.StageID).Style(s.Width(s.Fill), s.Padding(11), s.Gap(8), s.Background(p.Surface), s.Radius(10), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Icon(Chrome("list")).Style(s.Width(15), s.Height(15), s.TextColor(p.Brand))
			timeLabel := t("需求阶段", "Request stage")
			if item.CreatedAt > 0 {
				timeLabel = time.UnixMilli(item.CreatedAt).Local().Format("01-02 15:04")
			}
			ui.Text(timeLabel).Style(s.Grow(1), s.MinWidth(0), s.FontSize(10.5), s.TextColor(p.Muted))
			a.workKindBadge(label, tint)
		})
		if d.topicID == "" {
			if topic, ok := ch.TopicByID(item.TopicID); ok {
				ui.Text("# "+topic.Title).Style(s.FontSize(10.5), s.TextColor(p.Brand), s.SingleLine(true), s.Ellipsis("…"))
			}
		}
		a.stageRequestView(d, item)
		result := strings.TrimSpace(item.TaskResult)
		if result == "" && item.Summary != item.Title {
			result = item.Summary
		}
		if result != "" {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				ui.Text(t("处理结果", "Result")).Style(s.FontSize(10.5), s.FontWeight(500), s.TextColor(p.Muted))
				ui.Text(result).Style(s.Width(s.Fill), s.FontSize(11.5), s.TextColor(p.Ink), s.MaxLines(3)).Tooltip(result)
			})
		}
		if len(item.Assignees) > 0 {
			ui.Text(t("负责人：", "Owners: ")+strings.Join(item.Assignees, " · ")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.MaxLines(2)).Tooltip(strings.Join(item.Assignees, " · "))
		}
		if len(item.Verifiers) > 0 || item.Verdict != "" {
			ui.Text(t("验收：", "Verification: ")+strings.Join(item.Verifiers, " · ")+stageVerdict(item.Verdict)).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.MaxLines(2))
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Center), s.Wrap(true)).Children(func() {
			a.deliverableStageMetric("robot", fmt.Sprintf(t("%d 轮协作", "%d turns"), item.TurnCount), p.Brand)
			if item.AuditCount > 0 && item.FileCount > 0 {
				a.deliverableStageMetric("file", fmt.Sprintf(t("%d 文件记录", "%d file records"), item.FileCount), p.Ink)
			} else if item.AuditCount == 0 && expanded {
				a.deliverableStageMetric("file", t("未采集文件差异", "File diff not captured"), p.Muted)
			}
			if item.TestCount > 0 {
				a.deliverableStageMetric("check", fmt.Sprintf(t("%d 验证记录", "%d checks"), item.TestCount), p.Ink)
			}
		})
		if len(item.Contributors) > 0 {
			ui.Text(t("协作成员：", "Members: ")+strings.Join(item.Contributors, " · ")).Style(s.Width(s.Fill), s.FontSize(10.5), s.TextColor(p.Muted), s.MaxLines(2)).Tooltip(strings.Join(item.Contributors, " · "))
		}
		if expanded && len(item.Hosts) > 0 {
			hosts := append([]string(nil), item.Hosts...)
			for i, h := range hosts {
				if h == "local" {
					hosts[i] = t("本机", "Local")
				}
			}
			ui.Text(t("执行来源：", "Execution hosts: ")+strings.Join(hosts, " · ")).Style(s.Width(s.Fill), s.FontSize(10.5), s.TextColor(p.Muted), s.MaxLines(2)).Tooltip(strings.Join(hosts, " · "))
		}
		switch item.SyncState {
		case "source_only":
			a.workKindBadge(t("部分成果仅源节点", "Source-only content"), p.Amber)
		case "partial":
			a.workKindBadge(t("部分成果待同步或未完成", "Partial evidence"), p.Amber)
		}
		var childItems []deliverableItem
		if expanded {
			childItems = d.stage.items
		}
		refs := stageArtifactRefs(item, childItems)
		if !expanded && len(refs) > 4 {
			refs = refs[:4]
		}
		a.channelDeliverableArtifactRows(item, refs, expanded)
		if remaining := item.ArtifactCount - len(refs); remaining > 0 {
			ui.Text(fmt.Sprintf(t("另有 %d 个交付文件", "%d more delivered files"), remaining)).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
		}

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Spacer()
			if item.LatestMessageID > 0 && item.LatestMessageID != item.RequestMessageID {
				a.deliverableJumpTag("stage-latest:"+item.StageID, item.ChannelID, item.TopicID, item.LatestMessageID)
			}
			if item.RequestMessageID > 0 {
				a.deliverableJumpTag("stage-request:"+item.StageID, item.ChannelID, item.TopicID, item.RequestMessageID)
			}
			action, icon := t("查看阶段", "Open stage"), "chevron-down"
			if expanded {
				action, icon = t("收起阶段", "Collapse stage"), "chevron-up"
			}
			a.workGhostAction("stage-open:"+item.StageID, icon, action, "", true, func() { a.toggleDeliverableStage(d, item.StageID, item.TopicID) })
		})
		if expanded {
			stage := d.stage
			a.stagePendingAndRuntime(item)
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
			ui.Text(t("协作成果 · 按执行轮次", "Collaboration evidence · by turn")).Style(panelSection(p.Ink))
			if stage.err != "" {
				ui.Text(stage.err).Style(s.FontSize(metaFont), s.TextColor(p.Red))
				a.workGhostAction("stage-retry:"+item.StageID, "refresh", t("重新读取", "Retry"), "", false, func() { a.loadDeliverableStage(d, stage, false) })
			}
			if stage.loading && len(stage.items) == 0 {
				ui.Text(t("正在读取阶段成果…", "Loading stage evidence…")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			if stage.loaded && len(stage.items) == 0 {
				ui.Text(t("尚无已保存的执行成果；协作仍可能进行中。", "No saved turn results yet; collaboration may still be running.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			if stage.nextBefore != 0 {
				a.workGhostAction("stage-older:"+item.StageID, "chevron-up", t("加载更早协作记录", "Load earlier turns"), "", false, func() { a.loadDeliverableStage(d, stage, true) })
			}
			for i := len(stage.items) - 1; i >= 0; i-- {
				child := stage.items[i]
				if child.Kind == "artifact" {
					continue
				}
				child.Artifacts = nil // files are already listed together above
				a.channelDeliverableCard(ch, d, child)
			}
		}
	})
}
func (a *App) deliverableStageMetric(icon, label string, color s.Color) {
	ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(color))
		}
		ui.Text(label).Style(s.FontSize(11), s.TextColor(color))
	})
}

// A task click selects its exact persisted request in the same deliverables tab.
// It must not depend on the first page, which can exclude older active tasks.
func (a *App) openDeliverableTask(ch channelScope, top channelTopic, rootID int64, task string) {
	dock := &a.channels.dock
	dock.knowledgeOpen = false
	scope := deliverableScope(ch, top)
	if dock.deliverables == nil || dock.deliverables.channelID != ch.ID || dock.deliverables.topicID != scope {
		dock.deliverables = &channelDeliverableState{channelID: ch.ID, topicID: scope, expanded: map[string]bool{}}
	}
	d := dock.deliverables
	d.selected = true
	dock.workOpen = false
	dock.memberID = ""
	a.dockCollapsed = false
	d.stage = nil
	d.focus = &channelDeliverableFocus{rootID: rootID, topicID: top.ID, task: task}
	a.loadDeliverableFocus(d, d.focus)
}
func (a *App) loadDeliverableFocus(d *channelDeliverableState, f *channelDeliverableFocus) {
	if f.loading {
		f.dirty = true
		return
	}
	f.loading, f.dirty, f.err = true, false, ""
	gw := a.channelGW()
	a.notifyChannelsUI()
	go func() {
		var out deliverableList
		err := gw.rpc(protocol.MethodChannelsDeliverablesList, map[string]any{"channel_id": d.channelID, "topic_id": f.topicID, "message_id": f.rootID, "limit": 10}, &out)
		a.post(func() {
			if a.channels == nil || a.channels.dock.deliverables != d || d.focus != f {
				return
			}
			f.loading = false
			if err != nil {
				f.err = err.Error()
			} else {
				f.item = nil
				for _, item := range out.Items {
					if item.Kind == "stage" && item.RequestMessageID == f.rootID && item.TopicID == f.topicID && item.ChannelID == d.channelID {
						copy := item
						f.item = &copy
						break
					}
				}
				if f.item != nil {
					if d.stage == nil || d.stage.id != f.item.StageID {
						d.stage = &channelDeliverableStage{id: f.item.StageID, topicID: f.topicID}
						a.loadDeliverableStage(d, d.stage, false)
					} else {
						a.loadDeliverableStage(d, d.stage, false)
					}
				}
			}
			a.notifyChannelsUI()
			if f.dirty {
				a.loadDeliverableFocus(d, f)
			}
		})
	}()
}
func (a *App) channelFocusedDeliverable(ch channelScope, d *channelDeliverableState) {
	f := d.focus
	p := a.palette
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
		a.workGhostAction("return-stage-list", "chevron-left", t("全部阶段", "All stages"), t("返回成果列表", "Return to deliverables list"), false, func() { d.focus = nil; d.stage = nil; a.loadChannelDeliverables(d, false) })
		ui.Spacer()
	})
	if f.err != "" {
		ui.Text(t("无法读取此阶段：", "Unable to load this stage: ")+f.err).Style(s.FontSize(metaFont), s.TextColor(p.Red))
	}
	if f.item != nil {
		a.channelDeliverableStageCard(ch, d, *f.item)
		return
	}
	if f.loading {
		ui.Text(t("正在定位需求阶段…", "Locating request stage…")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(6), s.Radius(8), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
		ui.Text(f.task).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink), s.MaxLines(3))
		ui.Text(t("这条历史任务尚无可靠的需求阶段关联。可查看原消息，未采集的文件差异不会被推测。", "This historical task has no verified request-stage link. Open the original message; uncaptured file changes are not inferred.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
		a.deliverableJumpTag("focus-source", d.channelID, f.topicID, f.rootID)
	})
}
func (a *App) deliverableJumpTag(key, channelID, topicID string, id int64) {
	if id <= 0 {
		return
	}
	a.workGhostAction(key, "", fmt.Sprintf("#%d", id), t("定位原消息", "Jump to original message"), false, func() { a.openChannelLink(fmt.Sprintf("%s%s/%s/%d", channelLinkPrefix, channelID, topicID, id)) })
}

func stageTaskStatus(p Palette, status, lifecycle string) (string, s.Color) {
	switch status {
	case "running", "in_progress":
		return t("执行中", "In progress"), p.Brand
	case "queued":
		return t("排队中", "Queued"), p.Amber
	case "pending":
		return t("待处理", "Pending"), p.Amber
	case "awaiting_approval", "needs_input", "needs-input":
		return t("待审批", "Awaiting approval"), p.Amber
	case "decision_needed":
		return t("待你处理", "Needs decision"), p.Amber
	case "blocked":
		return t("阻塞", "Blocked"), p.Amber
	case "awaiting_response":
		return t("等待响应", "Awaiting response"), p.Amber
	case "completed":
		return t("已完成", "Completed"), p.Green
	case "answered":
		return t("已回复", "Answered"), p.Green
	case "failed":
		return t("失败", "Failed"), p.Red
	case "cancelled":
		return t("已取消", "Cancelled"), p.Amber
	default:
		return deliverableStatus(p, lifecycle)
	}
}
func stageVerdict(verdict string) string {
	switch strings.ToLower(verdict) {
	case "pass":
		return t(" · 通过", " · Passed")
	case "fail":
		return t(" · 未通过", " · Failed")
	case "blocked":
		return t(" · 阻塞", " · Blocked")
	default:
		if verdict != "" {
			return " · " + verdict
		}
		return ""
	}
}
func (a *App) stageRequestView(d *channelDeliverableState, item deliverableItem) {
	p := a.palette
	title := strings.TrimSpace(item.RequestExcerpt)
	if title == "" {
		title = strings.TrimSpace(item.RequestText)
	}
	if title == "" {
		title = strings.TrimSpace(item.Title)
	}
	if title == "" || title == "User request" {
		title = t("需求阶段", "Request stage")
	}
	v := d.requests[item.StageID]
	expanded := v != nil && v.expanded
	content := title
	if expanded && v.loaded {
		content = v.text
		if strings.TrimSpace(content) == "" {
			content = t("图片或附件 · 查看原消息", "Image or attachment · open original message")
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Text(t("原始需求", "Original request")).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.FontWeight(500), s.Grow(1))
			if item.Initiator != "" {
				ui.Text(item.Initiator).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
			}
		})
		text := ui.Text(content).Style(s.Width(s.Fill), s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink)).Selectable()
		if !expanded || !v.loaded {
			text.Style(s.MaxLines(3), s.Ellipsis("…"))
		}
		if item.RequestMessageID > 0 && (expanded || len([]rune(title)) > 70 || strings.Count(title, "\n") >= 2 || item.RequestTextTruncated || item.RequestExcerpt == "") {
			if expanded && v.loading {
				ui.Text(t("正在读取原消息…", "Reading original message…")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			if expanded && v.err != "" {
				ui.Text(v.err).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.MaxLines(2))
			}
			label := t("展开原需求", "Expand original request")
			icon := "chevron-down"
			if expanded {
				label, icon = t("收起原需求", "Collapse request"), "chevron-up"
			}
			a.workGhostAction("request-expand:"+item.StageID, icon, label, "", false, func() {
				if expanded {
					delete(d.requests, item.StageID)
					a.notifyChannelsUI()
				} else {
					a.loadStageRequest(d, item)
				}
			})
		}
	})
}
func (a *App) loadStageRequest(d *channelDeliverableState, item deliverableItem) {
	if d.requests == nil {
		d.requests = map[string]*deliverableRequestView{}
	}
	v := &deliverableRequestView{expanded: true, loading: true}
	d.requests[item.StageID] = v
	gw := a.channelGW()
	a.notifyChannelsUI()
	go func() {
		msg, err := gw.TopicMessage(item.TopicID, item.RequestMessageID)
		a.post(func() {
			if a.channels == nil || a.channels.dock.deliverables != d || d.requests[item.StageID] != v {
				return
			}
			v.loading = false
			if err != nil {
				v.err = err.Error()
			} else if msg.ID != item.RequestMessageID || msg.ChannelID != item.ChannelID || msg.TopicID != item.TopicID || (string(msg.SenderType) != "user" && string(msg.SenderType) != "external") {
				v.err = t("原需求身份无法验证", "Original request identity could not be verified")
			} else {
				v.loaded = true
				v.text = msg.Text
			}
			a.notifyChannelsUI()
		})
	}()
}
func (a *App) stagePendingAndRuntime(item deliverableItem) {
	p := a.palette
	if len(item.PendingNotes) > 0 {
		ui.Text(t("待你处理", "Needs attention")).Style(panelSection(p.Ink))
		for _, note := range item.PendingNotes {
			note := note
			ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.Padding(8), s.Radius(7), s.Background(hexaAlpha(p.Amber, 0.08)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Amber, 0.2))).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
					a.workKindBadge(workLabel(note.Kind), p.Amber)
					ui.Spacer()
					a.deliverableJumpTag(fmt.Sprintf("stage-note:%d", note.Source), item.ChannelID, item.TopicID, note.Source)
					a.workGhostAction(fmt.Sprintf("stage-cite:%d", note.Source), "", t("引用", "Cite"), "", false, func() {
						if a.channels.activeTopicID != item.TopicID {
							a.selectTopic(item.ChannelID, item.TopicID)
						}
						draft := a.channels.draftPtr(item.TopicID)
						*draft += fmt.Sprintf(" #%d ", note.Source)
						a.channels.refocus = true
						a.notifyChannelsUI()
					})
					a.workGhostAction(fmt.Sprintf("stage-note-close:%d", note.Source), "check", t("已处理", "Done"), t("仅标记已处理，不会授权或启动任务", "Mark handled without authorizing or starting work"), true, func() {
						if err := a.channelGW().CloseNote(item.TopicID, channelNote{Kind: note.Kind, Text: note.Text, Source: note.Source}); err != nil {
							a.err = err.Error()
							return
						}
						a.refreshChannelsCache(item.ChannelID, item.TopicID)
						a.refreshVisibleDeliverables(item.ChannelID, item.TopicID)
					})
				})
				ui.Text(note.Text).Style(s.Width(s.Fill), s.FontSize(11.5), s.TextColor(p.Ink)).Selectable()
			})
		}
	}
	if len(item.RuntimeMembers) > 0 {
		ui.Text(t("当前进度", "Current progress")).Style(panelSection(p.Ink))
		for _, member := range item.RuntimeMembers {
			member := member
			ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(7), s.Radius(6), s.Background(p.Raised)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text(member.Name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
					status, color := stageTaskStatus(p, member.State, member.State)
					a.workKindBadge(status, color)
				})
				if member.Host != "" || member.AgentKind != "" {
					ui.Text(strings.Trim(strings.Join([]string{member.Host, member.AgentKind}, " · "), " ·")).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.MaxLines(2))
				}
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
					if member.MessageID > 0 {
						a.deliverableJumpTag("runtime-msg:"+member.MemberID, item.ChannelID, item.TopicID, member.MessageID)
					}
					if member.QueueID != "" {
						a.workGhostAction("runtime-promote:"+member.QueueID, "chevron-up", t("提前执行", "Promote"), "", false, func() { a.channelQueuePromote(item.ChannelID, item.TopicID, member.MemberID, member.QueueID) })
						a.workGhostAction("runtime-remove:"+member.QueueID, "x", t("移出队列", "Remove from queue"), "", false, func() { a.channelQueueRemove(item.ChannelID, item.TopicID, member.MemberID, member.QueueID) })
					} else if member.MessageID > 0 {
						a.workGhostAction("runtime-chat:"+member.MemberID, "external-link", t("查看运行与审批", "View run & approvals"), "", false, func() {
							a.openChannelLink(fmt.Sprintf("%s%s/%s/%d", channelLinkPrefix, item.ChannelID, item.TopicID, member.MessageID))
						})
					}
				})
			})
		}
	}
}
