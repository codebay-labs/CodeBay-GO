package app

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) channelDockPalette() Palette {
	return a.palette
}

// The dock follows the active topic. Keep IDs only so a refresh or removal
// never leaves the detail page pointing at an old copy of a member.
type channelDockState struct {
	sorting           bool
	deliverables      *channelDeliverableState
	demo              *deliverableDemo
	topicID, memberID string
	workOpen          bool
	workErr           string
	workTab           int
	workScroll        [3]*ui.ScrollState
	workRelationsAll  bool
	workDetailRoot    int64
	work              channels.Workspace
	artifacts         []channels.Artifact
	worktrees         []channels.TopicWorktree
	knowledgeOpen     bool
	knowledgeView     *channelKnowledgeView
	query, result     string
	previewOpen       bool
	previewLoading    bool
	previewToken      *struct{ nonce byte }
	previewLink       *channelLinkedPreview
	previewTopic      string
	previewArtifact   channels.Artifact
	previewText       string
	previewTruncated  bool
	previewImageSrc   ui.ImageSource
	previewImageRaw   []byte
	previewImageW     int
	previewImageH     int
	previewBinary     bool
	previewErr        string
}

func (a *App) channelsDock() {
	a.ensureChannelsLoaded()
	st := a.channels
	type dockShellKey struct {
		activity      bool
		deliverables  bool
		knowledge     bool
		channelID     string
		topicID       string
		memberID      string
		ok            bool
		isDM          bool
		threadTopicID string
	}
	type dockKey struct {
		rev                             uint64
		member                          string
		sorting, compact, knowledgeOpen bool
	}
	readDockKey := func() dockKey {
		d := &st.dock
		return dockKey{st.revision, d.memberID, d.sorting, a.resolvedDockWidth() < 300, d.knowledgeOpen}
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
		watchUI(func() dockShellKey {
			ch, top, ok := a.activeTopic()
			d := &st.dock
			if d.topicID != top.ID {
				d.resetTopic(top.ID, ch.ID)
			}
			memberID := d.memberID
			if _, detail := ch.MemberByID(memberID); !detail {
				memberID = ""
				d.memberID = ""
			}
			threadID := st.threadTopicID
			if threadID != "" {
				if ch.IsDM() {
					threadID = ""
				} else if _, hasT := ch.TopicByID(threadID); !hasT {
					threadID = ""
				}
			}
			scopeTopic := top
			if threadID != "" {
				if threadTop, found := ch.TopicByID(threadID); found {
					scopeTopic = threadTop
				}
			}
			if d.deliverables != nil && (d.deliverables.channelID != ch.ID || d.deliverables.topicID != deliverableScope(ch, scopeTopic)) {
				d.deliverables = nil
			}
			return dockShellKey{
				activity:      d.workOpen,
				deliverables:  d.deliverables != nil && d.deliverables.selected,
				knowledge:     !ch.IsDM() && d.knowledgeOpen && d.knowledgeView != nil && d.knowledgeView.channelID == ch.ID,
				channelID:     ch.ID,
				topicID:       top.ID,
				memberID:      memberID,
				ok:            ok,
				isDM:          ch.IsDM(),
				threadTopicID: threadID,
			}
		}, func(sk dockShellKey) {
			ch, top, ok := a.activeTopic()
			d := &st.dock
			if ok && !ch.IsDM() && sk.threadTopicID != "" {
				if threadTop, hasT := ch.TopicByID(sk.threadTopicID); hasT {
					a.channelThreadDrawer(ch, threadTop)
					return
				}
			}
			if ok && sk.activity {
				a.channelActivityDock(top)
				return
			}
			if ok && ch.IsDM() {
				a.channelDMDock(ch, top)
				return
			}
			if !ok || d.memberID != "" {
				channelRegion(a, readDockKey, a.channelsDockContent)
				return
			}
			p := a.channelDockPalette()
			channelRegion(a, func() string {
				return fmt.Sprintf("%d:%t", st.revision, a.resolvedDockWidth() < 300)
			}, func() {
				cur, _, curOK := a.activeTopic()
				if curOK {
					a.channelDockMainHeader(cur)
				}
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
			if !isDraftTopicID(top.ID) && top.ID != "" {
				selected := 0
				if sk.deliverables {
					selected = 1
				}
				if sk.knowledge {
					selected = 2
				}
				a.channelDockTabs("topic", selected, []channelDockTab{{icon: "topic-detail", label: t("话题详情", "Topic details")}, {icon: "deliverable", label: t("阶段成果", "Deliverables")}, {icon: "knowledge-book", label: t("群聊知识", "Group knowledge")}}, func(idx int) {
					if idx == 2 {
						a.openKnowledgeView(ch)
						return
					}
					a.toggleDeliverables(ch, top, idx == 1)
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Separator))
				if sk.knowledge {
					a.channelKnowledgePanel(ch)
					return
				}
				if sk.deliverables {
					a.channelDeliverablesPanel(ch, top)
					return
				}
			}
			ui.ScrollView().TrackScroll(a.scrollState("ch-dock:"+ch.ID+":"+top.ID)).Key("ch-dock:"+ch.ID+":"+top.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(10, 14, 12, 14), s.Gap(10)).Children(func() {
				watchUI(readDockKey, func(dockKey) { a.channelsDockMainSections() })
			})
		})
	})
}

func (a *App) channelDockMainHeader(ch channels.Channel) {
	p := a.channelDockPalette()
	title := t("群聊详情", "Group details")
	if _, top, ok := a.activeTopic(); ok {
		if main, has := ch.MainTopic(); !has || main.ID != top.ID {
			title = t("话题详情", "Topic details")
		}
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(lightsRowHeight), s.Padding(0, 14), s.Align(s.Center), s.Gap(6)).DragWindow().Children(func() {
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(550), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Label("# " + ch.Name).Tooltip(ch.Name)
		a.desktopTopButton("x", t("收起右栏", "Collapse the dock"), false, func() { a.dockCollapsed = true })
	})
}

func (a *App) channelsDockMainSections() {
	a.ensureChannelsLoaded()
	p := a.channelDockPalette()
	ch, top, ok := a.activeTopic()
	if !ok {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		// Keep the roster menu mounted while background updates refresh adjacent controls.
		ui.DynamicOn(a.channelUIRev.Get, func(uint64) {
			a.channelDockTopic(ch, top)
			if main, has := ch.MainTopic(); has && main.ID == top.ID {
				ui.Row().Style(s.Height(30), s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text(t("话题", "Topics")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1))
					a.channelDockPlus(t("新建话题", "New topic"), t("新话题", "New"), func() { a.startNewTopicDraft(ch.ID) })
				})
			}
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(t("群聊成员", "Members")).Style(panelSection(p.Ink), s.SingleLine(true))
				enabledCount := 0
				for _, m := range ch.Members {
					if m.Enabled {
						enabledCount++
					}
				}
				countLabel := fmt.Sprintf(t("%d / %d 启用", "%d / %d enabled"), enabledCount, len(ch.Members))
				ui.Text(countLabel).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				a.channelRosterMenu(ch)
				a.channelDockAdd(t("添加成员", "Add member"), func() { a.openAddMemberModal(ch.ID) })
			})
			ui.DynamicOn(a.channelUIRev.Get, func(uint64) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					a.channelLeadSwitcher(ch)
					if len(ch.Members) == 0 {
						ui.Text(t("添加成员后，群聊内的所有话题都能使用。", "Members are shared across all topics in this group.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
					}
					a.channelRoster(ch, top)
				})
			})
		})
		ui.DynamicOn(a.channelUIRev.Get, func(uint64) {
			a.channelDockOverviewSections(ch, top)
		})
		a.channelDockDivider()
		ui.DynamicOn(a.channelUIRev.Get, func(uint64) { a.channelDockSettingsGrid(ch) })
	})
}

// Four direct shortcuts mirror the existing four settings pages; no extra navigation.
func (a *App) channelDockSettingsGrid(ch channels.Channel) {
	p := a.channelDockPalette()
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		settings := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 5), s.Gap(8), s.Radius(6), s.Align(s.Center), s.Hover(s.Background(p.Hover))).Label(t("群聊设置", "Group settings"))
		settings.Children(func() {
			ui.Icon(Chrome("gear")).Style(s.Width(16), s.Height(16), s.TextColor(p.Muted))
			ui.Text(t("群聊设置", "Group settings")).Style(s.FontSize(13), s.TextColor(p.Ink), s.Grow(1))
			ui.Icon(Chrome("chevron-right")).Style(s.Width(13), s.Height(13), s.TextColor(p.Faint))
		})
		settings.OnClick(func() { a.openEditChannelModal(ch) })
		for _, act := range []desktopAction{
			{icon: "clock", label: t("本群定时任务", "Scheduled tasks"), run: func() { a.openCronDashboard(ch.ID) }},
		} {
			act := act
			btn := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 5), s.Gap(8), s.Radius(6), s.Align(s.Center), s.Hover(s.Background(p.Hover))).Label(act.label)
			btn.Children(func() {
				ui.Icon(Chrome(act.icon)).Style(s.Width(16), s.Height(16), s.TextColor(p.Muted))
				ui.Text(act.label).Style(s.FontSize(13), s.TextColor(p.Ink), s.Grow(1))
				ui.Icon(Chrome("chevron-right")).Style(s.Width(13), s.Height(13), s.TextColor(p.Faint))
			})
			btn.OnClick(act.run)
		}
	})
}

func (a *App) channelDockSectionHeader(title, count, actionLabel, a11yLabel, tip string, dotColor *s.Color, onAction func()) {
	p := a.channelDockPalette()
	ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Gap(6), s.Align(s.Center)).Children(func() {
		if dotColor != nil {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(*dotColor))
		}
		ui.Text(title).Style(panelSection(p.Ink), s.SingleLine(true))
		if count != "" {
			if dotColor != nil {
				ui.Row().Style(s.Height(20), s.Padding(0, 6), s.Radius(10), s.Align(s.Center), s.Background(hexaAlpha(*dotColor, 0.14))).Children(func() {
					ui.Text(count).Style(s.FontSize(badgeFont), s.FontWeight(600), s.TextColor(*dotColor), s.SingleLine(true))
				})
			} else {
				ui.Text(count).Style(s.FontSize(12), s.TextColor(p.Muted), s.SingleLine(true))
			}
		}
		ui.Spacer()
		if onAction != nil {
			btn := ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(2), s.Radius(6), s.Align(s.Center)).
				Label(a11yLabel).Tooltip(tip)
			btn.Style(s.Hover(s.Background(p.Hover)))
			btn.Children(func() {
				if actionLabel != "" {
					ui.Text(actionLabel).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.SingleLine(true))
				}
				ui.Icon(Chrome("chevron-right")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
			})
			btn.OnClick(onAction)
		}
	})
}

// Keep pending decisions visible as actionable alerts; tasks belong to Deliverables.
func (a *App) channelDockOverviewSections(ch channels.Channel, top channels.Topic) {
	p := a.channelDockPalette()
	st := &a.channels.dock

	var pending []channels.Note
	if st.topicID == top.ID {
		pending = workspacePendingNotes(st.work)
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		// 1. Needs your input (shown directly when unresolved decisions/blockers exist).
		if len(pending) > 0 {
			a.channelDockDivider()
			amber := p.Amber
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				a.channelDockSectionHeader(t("需要你处理", "Needs your input"), fmt.Sprint(len(pending)), "", "", "", &amber, nil)
				shown := min(len(pending), 3)
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					for i := 0; i < shown; i++ {
						note := pending[i]
						ui.Column().Key(fmt.Sprintf("dock-pending:%d:%d", note.Source, i)).
							Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(hexaAlpha(p.Amber, 0.08)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Amber, 0.22))).
							Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
									a.workKindBadge(workLabel(note.Kind), p.Amber)
									a.workRefJumpTag(fmt.Sprintf("dock-pending-src:%d:%d", note.Source, i), top.ID, note.Source)
									ui.Spacer()
									a.workGhostAction(fmt.Sprintf("dock-pending-done:%d:%d", note.Source, i), "check", t("已处理", "Done"),
										t("仅标记已处理，不会授权或启动任务", "Marks handled without authorizing work"), true, func() {
											if err := a.channelGW().CloseNote(top.ID, note); err != nil {
												a.err = err.Error()
											} else {
												a.loadTopicWork(top.ID)
											}
										})
								})
								ui.Text(note.Text).Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(p.Ink), s.MaxLines(2), s.Ellipsis("…")).Tooltip(note.Text)
							})
					}
				})
			})
		}

	})
}

func (a *App) channelsDockContent() {
	a.ensureChannelsLoaded()
	p := a.channelDockPalette()
	ch, top, ok := a.activeTopic()
	st := &a.channels.dock
	if st.topicID != top.ID {
		*st = channelDockState{topicID: top.ID}
	}
	member, detail := ch.MemberByID(st.memberID)
	if !detail {
		st.memberID = ""
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(lightsRowHeight), s.Padding(0, 14), s.Align(s.Center), s.Gap(6)).DragWindow().Children(func() {
		switch {
		case !ok:
			ui.Text(t("群聊详情", "Group details")).Style(panelSection(p.Ink), s.Grow(1))
		case detail:

			ui.Text(t("成员详情", "Member details")).Style(panelSection(p.Ink), s.Grow(1))

		default:
			titleSize := float32(14)
			if a.resolvedDockWidth() < 300 {
				titleSize = workspaceTitleFont
			}
			ui.Text("# "+ch.Name).Style(s.FontSize(titleSize), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(ch.Name + "\n" + t("所属项目：", "Project: ") + ch.ProjectKey)
			a.channelDockPlus(t("新建话题", "New topic"), t("新话题", "New"), func() { a.startNewTopicDraft(ch.ID) })
		}
		a.desktopTopButton("x", t("收起右栏", "Collapse the dock"), false, func() { a.dockCollapsed = true })
	})
	if !ok {
		ui.Text(t("选择或创建一个群聊后，在这里管理话题与共享成员。", "Select or create a group to manage topics and shared members.")).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.Padding(8, 14))
		return
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.Hairline))
	ui.ScrollView().TrackScroll(a.scrollState(fmt.Sprintf("ch-dock-content:%s:%s:%t", top.ID, st.memberID, st.workOpen))).Key(fmt.Sprintf("ch-dock:%s:%s:%t", top.ID, st.memberID, st.workOpen)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(10, 14, 12, 14), s.Gap(10)).Children(func() {
		if detail {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				a.headerButton("chevron-left", t("返回群聊", "Back to group"), false, func() { st.memberID = "" })
			})
			a.channelMemberDetails(ch, top, member)
			return
		}
		a.channelsDockMainSections()
	})
}

func (a *App) channelDockActionButton(key, icon, label string, color s.Color, emphasized bool, run func()) {
	p := a.channelDockPalette()
	btn := ui.ButtonBase().Key(key).Style(s.Height(28), s.Width(0), s.Grow(1), s.MinWidth(0), s.Padding(0, 4), s.Radius(6), s.Justify(s.Center), s.Align(s.Center)).Label(label).Tooltip(label)
	textColor := p.Ink
	if emphasized {
		textColor = color
		btn.Style(s.Background(hexaAlpha(color, 0.07)))
		btn.Style(s.Hover(s.Background(hexaAlpha(color, 0.15))))
	} else if color == p.Red {
		textColor = p.dangerInk()
		btn.Style(panelDangerStyle(p))
	} else {
		btn.Style(s.Background(s.Transparent), s.Hover(s.Background(p.Hover)))
	}
	btn.Children(func() {
		ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
			if svg := Chrome(icon); svg != nil {
				ui.Icon(svg).Style(s.Width(15), s.Height(15), s.TextColor(textColor), s.NoShrink(true))
			}
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(textColor), s.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		if run != nil {
			run()
		}
	})
}

func (a *App) channelDockDivider() {
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.NoShrink(true), s.Background(a.channelDockPalette().Hairline))
}

func (a *App) channelDockAdd(label string, run func()) {
	a.channelDockPlus(label, t("添加", "Add"), run)
}

func (a *App) channelDockPlus(label, caption string, run func()) {
	p := a.channelDockPalette()
	btn := ui.ButtonBase().Style(s.Height(toolButtonSize), s.Padding(0, 5), s.Radius(6)).Label(label).Tooltip(label)
	btn.Style(s.Hover(s.Background(p.Hover)))
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Icon(Chrome("plus")).Style(s.Width(15), s.Height(15), s.TextColor(p.Brand))
			ui.Text(caption).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Brand))
		})
	})
	btn.OnClick(func() {
		run()
	})
}

func (a *App) channelDockTopic(ch channels.Channel, top channels.Topic) {
	p := a.channelDockPalette()
	ui.Column().Key("ch-dock-topic:"+top.ID).Style(s.Width(s.Fill), s.Gap(9), s.Padding(6, 0, 8, 0)).Children(func() {
		if isDraftTopicID(top.ID) {
			ui.Text(t("新话题", "New topic")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
			ui.Text(t("首条回复后自动生成标题和分类。", "The first reply sets the title and category.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			return
		}
		relayLabel, relayIcon, relayColor, relay := a.channelTopicRelayAction(ch, top)
		_, finishIcon, finishColor, finish := a.channelTopicFinishAction(top)
		resolved := top.Status == channels.TopicResolved
		finishLabel := t("完成话题", "Resolve")
		if resolved {
			finishLabel = t("重新打开", "Reopen")
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			label, _ := topicKindMeta(top.Kind, p)
			kind := ui.Row().Style(s.Height(23), s.Align(s.Center), s.Gap(4), s.Padding(0, 7), s.Radius(6), s.Hover(s.Background(p.Hover))).Label(t("话题分类", "Topic category"))
			kind.Children(func() {
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Ink))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(11), s.Height(11), s.TextColor(p.Brand))
			})
			kind.PopoverMenuButton(func(menu *ui.Menu) {
				for _, k := range []channels.TopicKind{channels.TopicFeature, channels.TopicBug, channels.TopicInvestigate, channels.TopicGeneral} {
					name, _ := topicKindMeta(k, p)
					menu.Item(name).Checked(k == top.Kind).OnClick(func() {
						if k != top.Kind {
							top.Kind = k
							a.saveTopicQuickUpdate(top)
						}
					})
				}
			})
			status, dot := t("进行中", "Open"), p.Green
			switch {
			case resolved:
				status = t("已完成", "Resolved")
			case a.channelTopicPaused(top.ID):
				status, dot = t("接力已暂停", "Paused"), p.Amber
			}
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dot), s.NoShrink(true))
			ui.Text(status).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			a.headerButton("edit-topic", t("编辑当前话题", "Edit topic"), false, func() { a.openEditTopicModal(top) })
		})
		titleEl := ui.Text(top.Title).Style(s.Width(s.Fill), s.FontSize(14), s.FontWeight(550), s.TextColor(p.Ink), s.MaxLines(2)).Tooltip(top.Title)
		titleEl.ContextMenu(func(m *ui.Menu) {
			m.Item(t("编辑话题", "Edit topic")).OnClick(func() {
				a.openEditTopicModal(top)
			})
			m.Item(t("飞书同步…", "Feishu sync…")).OnClick(func() {
				a.openFeishuTopicModal(ch.ID, top.ID)
			})
			m.Item(t("清空消息记录", "Clear messages")).OnClick(func() {
				a.openConfirmArchiveClear(ch, top)
			})
			m.Item(t("删除话题", "Delete topic")).Danger().OnClick(func() {
				a.channels.confirmDeleteTopicID = top.ID
				a.channels.confirmDeleteTopicTitle = top.Title
			})
		})
		if top.Description != "" {
			ui.Text(top.Description).Style(s.Width(s.Fill), s.FontSize(actionFont), s.TextColor(p.Muted), s.MaxLines(3)).Tooltip(top.Description)
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if !resolved || a.channelTopicRunningCount(ch.ID, top.ID) > 0 {
				a.channelDockActionButton("ch-dock-relay", relayIcon, relayLabel, relayColor, relayColor != p.Muted, relay)
			}
			a.channelDockActionButton("ch-dock-finish", finishIcon, finishLabel, finishColor, true, finish)
		})
		a.channelDockDivider()
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			a.topicVerifyRow(ch, top)
		})
	})
}

func (a *App) channelTopicLink(icon, title, summary, label, tip string, run func()) {
	p := a.channelDockPalette()
	row := ui.Row().Style(s.Width(s.Fill), s.Height(35), s.Padding(0, 2), s.Gap(9), s.Align(s.Center), s.Radius(6), s.Hover(s.Background(p.Hover))).Label(label).Tooltip(tip)
	row.Children(func() {
		ui.Icon(Chrome(icon)).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted), s.NoShrink(true))
		ui.Text(title).Style(s.FontSize(12.5), s.TextColor(p.Ink), s.NoShrink(true))
		ui.Text(summary).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End))
		ui.Icon(Chrome("chevron-right")).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted), s.NoShrink(true))
	})
	row.OnClick(run)
}

func (a *App) channelLeadSwitcher(ch channels.Channel) {
	p := a.channelDockPalette()
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(t("默认主理人", "Default lead")).Style(s.FontSize(12), s.TextColor(p.Muted), s.NoShrink(true))
		ui.Spacer()
		label := t("无（仅 @ 触发）", "None (@ only)")
		leadInk := p.Ink
		if m, ok := ch.MemberByID(ch.LeadMemberID); ok {
			label = "@" + m.Label()
			if !m.Enabled {
				label += t("（已停用）", " (disabled)")
				leadInk = p.Muted
			}
		}
		btn := ui.Row().Style(s.Height(toolButtonSize), s.MinWidth(0), s.MaxWidth(s.Percent(65)), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.Radius(6), s.Hover(s.Background(p.Raised))).Label(t("切换主理人", "Change lead")).Tooltip(label + " · " + t("仅沟通、分配任务与汇报进度，不执行具体任务", "Coordinates and reports; does not execute tasks"))
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.TextColor(leadInk), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
		})
		a.channelLeadMenu(btn, ch)
	})
}

func (a *App) channelDisclosure(icon, label, summary string, open *bool) {
	p := a.channelDockPalette()
	row := ui.Row().Key("ch-dock:"+icon).Style(s.Height(36), s.Width(s.Fill), s.Gap(8), s.Padding(0, 4), s.Radius(7), s.Align(s.Center)).Label(label)
	row.Style(s.Hover(s.Background(p.Hover)))
	row.Children(func() {
		ui.Icon(Chrome(icon)).Style(s.Width(15), s.Height(15), s.TextColor(p.Muted), s.NoShrink(true))
		weight := s.Weight(400)
		if icon == "settings-2" || icon == "sparkles" {
			weight = s.Bold
		}
		ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(weight), s.TextColor(p.Ink), s.NoShrink(true), s.SingleLine(true))
		ui.Text(summary).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End)).Tooltip(summary)
		chevron := "chevron-right"
		if *open {
			chevron = "chevron-down"
		}
		ui.Icon(Chrome(chevron)).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted), s.NoShrink(true))
	})
	row.OnClick(func() {
		*open = !*open
	})
}

func channelMemberHost(m channels.Member) string {
	if host := strings.TrimSpace(m.Remote); host != "" {
		return host
	}
	return t("本地", "Local")
}

func channelMemberEngine(m channels.Member) string {
	if ag, err := launch.Builtin(launch.Kind(m.AgentKind)); err == nil {
		return ag.Name
	}
	return m.AgentKind
}

// Member details and the editor retain the engine artwork used in chat.
func (a *App) memberAgentAvatar(avatar, kind string, size float32, enabled bool) {
	if avatar == "" {
		avatar = fmt.Sprintf("portrait:%d", 1+feishuStableHash(kind)%16)
	}
	box := ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	if !enabled {
		box.Style(ui.LiveOpacity(.52))
	}
	box.Children(func() {
		if !a.drawMemberPortraitCircle(avatar, size) {
			a.drawMemberPortraitCircle(defaultChannelAvatar, size)
		}
	})
}

// Read one snapshot without opening a connection during rendering.
func (a *App) channelRemoteStatus(host string) (label, detail string, color s.Color, action string) {
	p := a.channelDockPalette()
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if b := a.remotes[host]; b != nil && b.agent != nil {
		return t("已连接", "Connected"), "", p.Green, ""
	}
	if st := a.remoteStates[host]; st != nil {
		switch {
		case st.askPassword:
			return t("待输入密码", "Password required"), "", p.Amber, t("输入密码", "Enter password")
		case st.connecting:
			label = t("连接中", "Connecting")
			if st.frac > 0 {
				label += fmt.Sprintf(" %.0f%%", st.frac*100)
			}
			return label, st.hostProgressText(), p.Brand, ""
		case st.queued:
			return t("等待连接", "Waiting to connect"), "", p.Faint, t("立即连接", "Connect now")
		case st.err != "":
			return t("连接失败", "Connection failed"), st.hostFailureText(), p.Red, t("重新连接", "Reconnect")
		}
	}
	return t("离线", "Offline"), "", p.Faint, t("连接远程", "Connect")
}

type channelStatusLayer struct {
	Label  string
	Detail string
	Color  s.Color
	Action string
}

type channelMemberStatusView struct {
	Machine         channelStatusLayer
	Session         channelStatusLayer
	Task            channelStatusLayer
	PrimaryLabel    string
	PrimaryColor    s.Color
	Subline         string
	SublineColor    s.Color
	ActionLabel     string
	ActiveActivity  string
	ElapsedText     string
	StartedAt       time.Time
	Queued          int
	ToolCount       int
	SessionID       string
	LastReplyID     int64
	LastReplyAt     time.Time
	LastReplyDurMs  int64
	LastReplyStatus channels.MessageStatus
	LastError       string
	IsRunning       bool
	NeedsAction     bool
}

func channelElapsedCompact(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	min := sec / 60
	rem := sec % 60
	if min < 60 {
		return fmt.Sprintf("%dm%02ds", min, rem)
	}
	return fmt.Sprintf("%dh%02dm", min/60, min%60)
}

func channelRelativeAgo(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return t("刚刚", "just now")
	case d < time.Hour:
		return fmt.Sprintf(t("%d 分钟前", "%dm ago"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(t("%d 小时前", "%dh ago"), int(d.Hours()))
	default:
		return fmt.Sprintf(t("%d 天前", "%dd ago"), int(d.Hours()/24))
	}
}

func (a *App) channelMemberStatusView(ch channels.Channel, top channels.Topic, m channels.Member, now time.Time) channelMemberStatusView {
	p := a.channelDockPalette()
	rt := a.channelMemberRuntime(ch.ID, top.ID, m.ID)
	snap := a.channelSessionSnapshot(ch.ID, top.ID, m.ID)
	sv := channelMemberStatusView{
		Queued:    rt.Queued,
		ToolCount: rt.ToolCount,
		SessionID: snap.SessionID,
	}

	// Layer 1: Machine connection.
	host := strings.TrimSpace(m.Remote)
	if host == "" {
		sv.Machine = channelStatusLayer{Label: t("本地", "Local"), Color: p.Green}
	} else {
		lbl, det, col, act := a.channelRemoteStatus(host)
		sv.Machine = channelStatusLayer{Label: lbl, Detail: det, Color: col, Action: act}
	}

	// Locate the member's latest non-streaming reply in this topic.
	var lastMsg channels.Message
	var hasLast bool
	if a.channels != nil && top.ID != "" {
		msgs := a.channels.messages[top.ID]
		for i := len(msgs) - 1; i >= 0; i-- {
			msg := msgs[i]
			if msg.SenderType != channels.SenderMember || msg.SenderID != m.ID || msg.Status == channels.MessageStreaming {
				continue
			}
			if !hasLast || (lastMsg.Source == "channel_mcp" && msg.Source != "channel_mcp") {
				lastMsg = msg
				hasLast = true
				if msg.Source != "channel_mcp" {
					break
				}
			}
		}
	}
	if hasLast {
		sv.LastReplyID = lastMsg.ID
		sv.LastReplyDurMs = lastMsg.DurationMs
		sv.LastReplyStatus = lastMsg.Status
		finishedAt := lastMsg.CreatedAt
		if lastMsg.DurationMs > 0 {
			finishedAt = finishedAt.Add(time.Duration(lastMsg.DurationMs) * time.Millisecond)
		}
		sv.LastReplyAt = finishedAt
	}

	// Layer 2: Agent session.
	if !m.Enabled {
		sv.Session = channelStatusLayer{Label: t("已停用", "Disabled"), Color: p.Faint}
	} else {
		switch snap.LastStatus {
		case acpservice.StatusStarting:
			sv.Session = channelStatusLayer{Label: t("启动中", "Starting"), Color: p.Brand}
		case acpservice.StatusReady, acpservice.StatusRunning, acpservice.StatusNeedsInput:
			sv.Session = channelStatusLayer{Label: t("就绪", "Ready"), Color: p.Green}
		case acpservice.StatusFailed:
			sv.Session = channelStatusLayer{Label: t("异常", "Error"), Detail: firstLineCompact(snap.LastError), Color: p.Red}
		case acpservice.StatusClosed, acpservice.StatusDormant:
			if snap.LastError != "" {
				sv.Session = channelStatusLayer{Label: t("异常", "Error"), Detail: firstLineCompact(snap.LastError), Color: p.Red}
			} else {
				sv.Session = channelStatusLayer{Label: t("未启动", "Not started"), Color: p.Faint}
			}
		default:
			if snap.Started {
				sv.Session = channelStatusLayer{Label: t("就绪", "Ready"), Color: p.Green}
			} else {
				sv.Session = channelStatusLayer{Label: t("未启动", "Not started"), Color: p.Faint}
			}
		}
	}

	// Layer 3: Current task.
	if !m.Enabled {
		sv.Task = channelStatusLayer{Label: t("已停用", "Disabled"), Color: p.Faint}
	} else {
		switch {
		case rt.State == channels.MemberNeedsInput || snap.HasApproval:
			sv.Task = channelStatusLayer{Label: t("待审批", "Approval"), Color: p.Amber}
			sv.IsRunning = true
		case rt.State == channels.MemberRunning:
			sv.Task = channelStatusLayer{Label: t("执行中", "Running"), Color: p.Brand}
			sv.IsRunning = true
		case rt.Queued > 0:
			sv.Task = channelStatusLayer{
				Label:  t("排队", "Queued"),
				Detail: fmt.Sprintf(t("%d 条待发", "%d queued"), rt.Queued),
				Color:  p.Amber,
			}
		case rt.State == channels.MemberQuota:
			detail := fmt.Sprintf(t("预计 %s 后可重试", "Retry after %s"), rt.UnavailableUntil.Local().Format("01-02 15:04"))
			sv.Task = channelStatusLayer{Label: t("额度不足", "Quota exhausted"), Detail: detail, Color: p.Amber}
		case rt.State == channels.MemberError:
			sv.Task = channelStatusLayer{Label: t("失败", "Failed"), Color: p.Red}
		case hasLast && lastMsg.Status == channels.MessageCancelled:
			sv.Task = channelStatusLayer{Label: t("中断", "Interrupted"), Color: p.Amber}
		case hasLast && lastMsg.Status == channels.MessageError:
			sv.Task = channelStatusLayer{Label: t("失败", "Failed"), Detail: firstLineCompact(lastMsg.Error), Color: p.Red}
		default:
			sv.Task = channelStatusLayer{Label: t("空闲", "Idle"), Color: p.Green}
		}
	}

	if sv.IsRunning {
		act := strings.TrimSpace(rt.ActiveTool)
		if act == "" {
			act = strings.TrimSpace(rt.ActiveTask)
		}
		if act == "" {
			if sv.Task.Label == t("待审批", "Approval") {
				act = t("等待权限确认", "Waiting for approval")
			} else {
				act = t("正在处理任务", "Working on task")
			}
		}
		sv.ActiveActivity = act
		if !rt.StartedAt.IsZero() {
			sv.StartedAt = rt.StartedAt
			sv.ElapsedText = channelElapsedCompact(now.Sub(rt.StartedAt))
		}
	}

	switch {
	case host != "" && sv.Machine.Color == p.Red && sv.Machine.Detail != "":
		sv.LastError = sv.Machine.Detail
	case rt.State == channels.MemberQuota:
		sv.LastError = firstLineCompact(rt.LastError)
	case snap.LastError != "":
		sv.LastError = firstLineCompact(snap.LastError)
	case hasLast && lastMsg.Status == channels.MessageError && lastMsg.Error != "":
		sv.LastError = firstLineCompact(lastMsg.Error)
	}

	// Single highest-priority primary status for the sidebar row.
	remoteFailed := host != "" && sv.Machine.Label == t("连接失败", "Connection failed")
	remotePassword := host != "" && sv.Machine.Label == t("待输入密码", "Password required")
	remoteConnecting := host != "" && strings.HasPrefix(sv.Machine.Label, t("连接中", "Connecting"))
	remoteOffline := host != "" && (sv.Machine.Label == t("离线", "Offline") || sv.Machine.Label == t("等待连接", "Waiting to connect"))
	switch {
	case !m.Enabled:
		sv.PrimaryLabel, sv.PrimaryColor = t("已停用", "Disabled"), p.Faint
	case rt.State == channels.MemberQuota:
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Amber
	case sv.Task.Label == t("待审批", "Approval"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Amber
	case sv.Task.Label == t("执行中", "Running"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Brand
	case sv.Task.Label == t("排队", "Queued"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Task.Label, p.Amber
	case remoteFailed || remotePassword || remoteConnecting:
		sv.PrimaryLabel, sv.PrimaryColor = sv.Machine.Label, sv.Machine.Color
	case sv.Session.Label == t("异常", "Error"):
		sv.PrimaryLabel, sv.PrimaryColor = t("会话异常", "Session error"), p.Red
	case sv.Session.Label == t("启动中", "Starting"):
		sv.PrimaryLabel, sv.PrimaryColor = sv.Session.Label, p.Brand
	case remoteOffline:
		sv.PrimaryLabel, sv.PrimaryColor = sv.Machine.Label, sv.Machine.Color
	case sv.Task.Label == t("失败", "Failed"):
		sv.PrimaryLabel, sv.PrimaryColor = t("执行失败", "Failed"), p.Red
	case sv.Task.Label == t("中断", "Interrupted"):
		sv.PrimaryLabel, sv.PrimaryColor = t("已中断", "Interrupted"), p.Amber
	default:
		sv.PrimaryLabel, sv.PrimaryColor = t("空闲", "Idle"), p.Green
	}

	// Contextual 3rd line for the sidebar row.
	if m.Enabled {
		switch {
		case sv.IsRunning:
			sv.Subline = sv.ActiveActivity
			if sv.ElapsedText != "" {
				sv.Subline += " · " + sv.ElapsedText
			}
			sv.SublineColor = sv.PrimaryColor
		case remoteFailed || remotePassword:
			sv.Subline = sv.Machine.Detail
			if sv.Subline == "" {
				if remotePassword {
					sv.Subline = t("需要输入 SSH 密码", "SSH password required")
				} else {
					sv.Subline = t("远程连接不可用", "Remote host unreachable")
				}
			}
			sv.SublineColor = sv.Machine.Color
			sv.ActionLabel = sv.Machine.Action
			sv.NeedsAction = sv.ActionLabel != ""
		case rt.State == channels.MemberQuota:
			sv.Subline = sv.Task.Detail
			sv.SublineColor = p.Amber
		case remoteConnecting && sv.Machine.Detail != "":
			sv.Subline = sv.Machine.Detail
			sv.SublineColor = p.Muted
		case sv.Session.Label == t("异常", "Error"):
			sv.Subline = sv.Session.Detail
			if sv.Subline == "" {
				sv.Subline = t("Agent 会话异常退出", "Agent session exited")
			}
			sv.SublineColor = p.Red
		case rt.Queued > 0:
			sv.Subline = fmt.Sprintf(t("队列中 %d 条待执行", "%d queued"), rt.Queued)
			sv.SublineColor = p.Amber
		case hasLast && !sv.LastReplyAt.IsZero():
			switch sv.LastReplyStatus {
			case channels.MessageError:
				sv.Subline = sv.LastError
				if sv.Subline == "" {
					sv.Subline = t("上次执行失败", "Last turn failed")
				}
				sv.SublineColor = p.Red
			case channels.MessageCancelled:
				sv.Subline = fmt.Sprintf(t("上次已中断 · %s", "Interrupted · %s"), channelRelativeAgo(sv.LastReplyAt, now))
				sv.SublineColor = p.Amber
			default:
				sv.Subline = fmt.Sprintf(t("上次响应 %s", "Last reply %s"), channelRelativeAgo(sv.LastReplyAt, now))
				sv.SublineColor = p.Muted
			}
		}
	}
	return sv
}

func channelMemberStatusTooltip(m channels.Member, sv channelMemberStatusView) string {
	lines := []string{m.Label()}
	if m.Handle != "" {
		lines = append(lines, "@"+m.Handle+" · "+channelMemberEngine(m))
	}
	lines = append(lines,
		fmt.Sprintf(t("机器连接：%s", "Machine: %s"), sv.Machine.Label),
		fmt.Sprintf(t("Agent 会话：%s", "Session: %s"), sv.Session.Label),
		fmt.Sprintf(t("当前任务：%s", "Task: %s"), sv.Task.Label),
	)
	if sv.Subline != "" {
		lines = append(lines, sv.Subline)
	}
	if m.WorkDir != "" {
		lines = append(lines, m.WorkDir)
	}
	return strings.Join(lines, "\n")
}

func (a *App) triggerChannelRemoteAction(host string) {
	if host == "" {
		return
	}
	if a.remotePasswordPrompt(host) {
		delete(a.pwModalAsked, host)
	} else {
		a.retryRemoteConnect(host)
	}
}

func (a *App) channelRosterAvatar(kind string) {
	p := a.channelDockPalette()
	bg, ink, icon := p.SelectedRow, p.Brand, ""
	switch strings.ToLower(kind) {
	case "deepseek":
		icon = "waves"
	case "claudecode", "claude":
		icon = "asterisk"
		bg, ink = hex(0xfff0e9), hex(0xce7151)
		if p.Dark {
			bg = hex(0x442f29)
		}
	default:
		bg = a.agentSoft(kind)
	}
	ui.Box().Style(s.Width(32), s.Height(32), s.Radius(9), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(bg)).Children(func() {
		if icon != "" {
			ui.Icon(Chrome(icon)).Style(s.Width(19), s.Height(19), s.TextColor(ink))
		} else {
			AgentMark(kind, 19, p.Ink)
		}
	})
}

// Refresh just the elapsed label, keeping the surrounding scroll view and menus mounted.
func channelActivityText(sv channelMemberStatusView, fallback string, attrs ...s.Attr) {
	if !sv.IsRunning || sv.StartedAt.IsZero() {
		ui.Text(fallback).Style(attrs...).Tooltip(fallback)
		return
	}
	c := ui.Current()
	timer := ui.NewSignal(sv.ElapsedText)
	var cancel func()
	var tick func()
	tick = func() {
		timer.Set(channelElapsedCompact(time.Since(sv.StartedAt)))
		cancel = c.After(time.Second, tick)
	}
	tick()
	ui.OnCleanup(func() { cancel() })
	ui.DynamicOn(timer.Get, func(elapsed string) {
		label := sv.ActiveActivity + " · " + elapsed
		ui.Text(label).Style(attrs...).Tooltip(label)
	})
}

func (a *App) channelMemberRow(ch channels.Channel, top channels.Topic, m channels.Member, detail bool) {
	p := a.channelDockPalette()
	sv := a.channelMemberStatusView(ch, top, m, time.Now())
	status, dot := sv.PrimaryLabel, sv.PrimaryColor
	sub := channelMemberHost(m) + " · " + channelMemberEngine(m)
	host := strings.TrimSpace(m.Remote)
	row := ui.Row().Key("ch-member:"+m.ID).Style(s.Width(s.Fill), s.Padding(5, 3), s.Gap(8), s.Align(s.Center), s.Radius(6))
	if detail {
		sub = "@" + m.Handle
		if sv.Queued > 0 && m.Enabled {
			status = fmt.Sprintf(t("%s · 队列 %d", "%s · queued %d"), status, sv.Queued)
		}
	} else {
		row.Label(t("查看成员 ", "View member ") + m.Label()).Tooltip(channelMemberStatusTooltip(m, sv))
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	stackStatus := a.resolvedDockWidth() < 300 || (detail && sv.Queued > 0)
	showStatus := func() {
		statusInk := p.Muted
		if dot == p.Red || dot == p.Amber || dot == p.Brand {
			statusInk = dot
		}
		ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dot))
			ui.Text(status).Style(s.FontSize(11), s.TextColor(statusInk))
		})
	}
	enabled := m.Enabled
	actionClicked := false
	nameInk := p.Ink
	if !m.Enabled {
		nameInk = p.Muted
	}
	row.Children(func() {
		if detail {
			a.memberAgentAvatar(desktopMemberPortraitKey(m), m.AgentKind, 46, m.Enabled)
		} else {
			a.memberAgentAvatar(desktopMemberPortraitKey(m), m.AgentKind, 30, m.Enabled)
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(m.Label()).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(nameInk), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0)).Tooltip(m.Label())
				if detail && ch.LeadMemberID == m.ID {
					ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 6), s.Radius(5), s.NoShrink(true), s.Align(s.Center), s.Background(hexaAlpha(p.Brand, 0.12))).Children(func() {
						ui.Text(t("主理", "Lead")).Style(s.FontSize(badgeFont), s.TextColor(p.Brand))
					})
				}
			})
			ui.Text(sub).Style(s.Width(s.Fill), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(11), s.TextColor(p.Muted)).Tooltip(sub)
			if !detail && sv.Subline != "" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					channelActivityText(sv, sv.Subline, s.FontSize(metaFont), s.TextColor(sv.SublineColor), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
					if sv.NeedsAction && host != "" {
						actBtn := ui.ButtonBase().Key("ch-member-act:"+m.ID).Style(s.Height(20), s.Padding(0, 6), s.Radius(5), s.NoShrink(true), s.Background(hexaAlpha(sv.PrimaryColor, 0.12)), s.BorderWidth(1), s.BorderColor(hexaAlpha(sv.PrimaryColor, 0.30))).Label(sv.ActionLabel).Tooltip(sv.ActionLabel)
						actBtn.Style(s.Hover(s.Background(hexaAlpha(sv.PrimaryColor, 0.22))))
						actBtn.Children(func() {
							ui.Text(sv.ActionLabel).Style(s.FontSize(metaFont), s.FontWeight(500), s.TextColor(sv.PrimaryColor), s.SingleLine(true))
						})
						actBtn.OnClick(func() {
							actionClicked = true
							a.triggerChannelRemoteAction(host)
						})
					}
				})
			}
			if stackStatus {
				showStatus()
			}
		})
		if !stackStatus {
			showStatus()
		}
		if !detail {
			sw := a.switchControl(&enabled).
				Label(t("切换成员启用状态 ", "Toggle member ") + m.Label()).
				Tooltip(t("开启或关闭该成员；关闭后不会被 @ 或分派任务", "Enable or disable member; disabled members won't be @mentioned or assigned tasks"))
			sw.OnChange(func() {
				actionClicked = true
				a.channelSetMemberEnabled(ch.ID, m, !m.Enabled)
			})
		}
	})
	if !detail {
		row.ContextMenu(func(menu *ui.Menu) {
			menu.Item(t("发起私聊", "Direct message")).OnClick(func() {
				a.openOrCreateDMFromMember(m)
			})
			menu.Item(t("查看成员详情", "Member details")).OnClick(func() {
				a.channels.dock.memberID = m.ID
			})
			menu.Item(t("编辑成员", "Edit member")).OnClick(func() {
				a.openEditMemberModal(m)
			})
		})
	}
	row.OnClick(func() {
		if !detail && !actionClicked {
			a.channels.dock.memberID = m.ID
		}
	})
}

func (a *App) channelMemberStatusCard(ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.channelDockPalette()
	now := time.Now()
	sv := a.channelMemberStatusView(ch, top, m, now)
	host := strings.TrimSpace(m.Remote)

	layerRow := func(label string, layer channelStatusLayer, extra string) {
		val := layer.Label
		if extra != "" {
			val += " · " + extra
		}
		ink := p.Ink
		if layer.Color == p.Red || layer.Color == p.Amber || layer.Color == p.Brand {
			ink = layer.Color
		} else if layer.Color == p.Faint {
			ink = p.Muted
		}
		tip := val
		if layer.Detail != "" {
			tip += "\n" + layer.Detail
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(label).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true))
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(5)).Tooltip(tip).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(layer.Color), s.NoShrink(true))
				ui.Text(val).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	}

	ui.Column().Key("ch-mem-status:"+m.ID).Style(s.Width(s.Fill), s.Gap(7), s.Padding(10, 10), panelCardStyle(p)).Children(func() {
		ui.Text(t("运行状态", "Runtime status")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
		layerRow(t("机器连接", "Machine"), sv.Machine, host)
		sessionExtra := ""
		if sv.SessionID != "" && len(sv.SessionID) > 8 {
			sessionExtra = sv.SessionID[:8]
		} else if sv.SessionID != "" {
			sessionExtra = sv.SessionID
		}
		layerRow(t("Agent 会话", "Agent session"), sv.Session, sessionExtra)
		taskExtra := sv.Task.Detail
		if sv.IsRunning && sv.Queued > 0 {
			taskExtra = fmt.Sprintf(t("队列 %d", "queued %d"), sv.Queued)
		}
		layerRow(t("当前任务", "Current task"), sv.Task, taskExtra)

		if sv.IsRunning && sv.ActiveActivity != "" {
			stepVal := sv.ActiveActivity
			if sv.ElapsedText != "" {
				stepVal += " · " + sv.ElapsedText
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("当前步骤", "Active step")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				channelActivityText(sv, stepVal, s.FontSize(metaFont), s.TextColor(p.Brand), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"))
			})
		}
		if sv.LastReplyID > 0 && !sv.LastReplyAt.IsZero() {
			replyVal := fmt.Sprintf("#%d · %s", sv.LastReplyID, channelRelativeAgo(sv.LastReplyAt, now))
			if sv.LastReplyDurMs > 0 {
				replyVal += fmt.Sprintf(t(" · 耗时 %s", " · %s"), agentDuration(sv.LastReplyDurMs))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("上次响应", "Last response")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Text(replyVal).Style(s.FontSize(metaFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…")).Tooltip(replyVal)
			})
		}
		snap := a.channelSessionSnapshot(ch.ID, top.ID, m.ID)
		if snap.UsageUsed > 0 {
			usageVal := formatTokenCount(snap.UsageUsed)
			usageInk := p.Ink
			if snap.UsageSize > 0 {
				pct := int(float64(snap.UsageUsed) * 100 / float64(snap.UsageSize))
				usageVal = fmt.Sprintf("%s / %s (%d%%)", formatTokenCount(snap.UsageUsed), formatTokenCount(snap.UsageSize), pct)
				if pct >= 90 {
					usageInk = p.Red
				} else if pct >= 75 {
					usageInk = p.Amber
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("客户端上下文", "Client context")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Text(usageVal).Style(s.FontSize(metaFont), s.TextColor(usageInk), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…")).Tooltip(usageVal)
			})
		}
		if snap.Compactions > 0 || snap.Resets > 0 {
			compVal := fmt.Sprintf(t("估算压缩 %d 次 · 重置 %d 次", "~%d compactions · %d resets"), snap.Compactions, snap.Resets)
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("压缩与重置", "Compaction")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Text(compVal).Style(s.FontSize(metaFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"))
			})
		}
		if a.channels != nil && top.ID != "" && !isDraftTopicID(top.ID) {
			if syncMap := a.channels.memberSync[top.ID]; syncMap != nil {
				if sy, ok := syncMap[m.ID]; ok && sy.LastSeenMsgID > 0 {
					syncVal := fmt.Sprintf(t("#%d · 已同步", "#%d · synced"), sy.LastSeenMsgID)
					syncInk := p.Green
					if sy.UnreadCount > 0 {
						syncVal = fmt.Sprintf(t("#%d · 未读 %d 条", "#%d · %d unread"), sy.LastSeenMsgID, sy.UnreadCount)
						syncInk = p.Amber
					}
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(t("同步位置", "Last synced")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.NoShrink(true))
						ui.Text(syncVal).Style(s.FontSize(metaFont), s.TextColor(syncInk), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"))
					})
				}
			}
		}
		if sv.LastError != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(7), s.Gap(6), s.Align(s.Center), s.Background(mixColor(p.Surface, p.Red, 0.10))).Children(func() {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Red), s.NoShrink(true))
				}
				ui.Text(sv.LastError).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Grow(1), s.MinWidth(0), s.MaxLines(2), s.Ellipsis("…")).Tooltip(sv.LastError)
			})
		}

		hasStop := sv.IsRunning && a.channels != nil
		hasRemoteAct := host != "" && sv.Machine.Action != ""
		hasReset := m.Enabled && top.ID != "" && !isDraftTopicID(top.ID) && a.channels != nil
		if hasStop || hasRemoteAct || hasReset {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				if hasStop {
					a.channelDockActionButton("ch-mem-stop:"+m.ID, "x", t("停止当前任务", "Stop task"), p.Red, true, func() {
						a.channelCancelMember(ch.ID, top.ID, m.ID)
					})
				}
				if hasRemoteAct {
					col := sv.Machine.Color
					if col == p.Faint {
						col = p.Brand
					}
					a.channelDockActionButton("ch-mem-remote:"+m.ID, "rotate-back", sv.Machine.Action, col, true, func() {
						a.triggerChannelRemoteAction(host)
					})
				}
				if hasReset {
					a.channelDockActionButton("ch-mem-reset:"+m.ID, "rotate-back", t("重置会话", "Reset session"), p.Muted, false, func() {
						a.channelResetTopicMember(ch.ID, top.ID, m.ID)
					})
				}
			})
		}
	})
}

func (a *App) channelMemberDetails(ch channels.Channel, top channels.Topic, m channels.Member) {
	p := a.palette
	a.channelMemberRow(ch, top, m, true)
	a.channelMemberStatusCard(ch, top, m)
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
		panelPrimaryButton(t("编辑成员", "Edit member")).Style(s.Height(toolButtonSize), s.Grow(1), s.FontSize(actionFont)).OnClick(func() {
			a.openEditMemberModal(m)
		})
		lead := ch.LeadMemberID == m.ID
		label := t("设为主理", "Make lead")
		if lead {
			label = t("取消主理", "Clear lead")
		}
		ui.Button(label).Style(s.Height(toolButtonSize), s.Grow(1), s.FontSize(actionFont)).Disabled(!m.Enabled && !lead).OnClick(func() {
			if lead {
				ch.LeadMemberID = ""
			} else {
				ch.LeadMemberID = m.ID
			}
			a.saveChannelQuickUpdate(ch)
		})
	})
	a.channelDockDivider()
	enabled := m.Enabled
	ui.Row().Key("ch-mem-detail-sw-row:"+m.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t("启用成员", "Enabled")).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Ink))
			ui.Text(t("关闭后不会再被 @ 或分派任务，相关任务会分给其他可用成员", "When off, won't be @mentioned or assigned tasks; work routes to other active members")).
				Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Width(s.Fill))
		})
		a.switchControl(&enabled).Label(t("启用成员", "Toggle member enabled")).OnChange(func() {
			a.channelSetMemberEnabled(ch.ID, m, !m.Enabled)
		})
	})
	longContextEnabled := m.BillionContext
	ui.Row().Key("ch-mem-detail-long-context:"+m.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t("超长上下文", "Long Context")).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Ink))
			subtitle := t("使用内置上下文引擎增量折叠历史", "Uses the built-in context engine for incremental folding")
			subColor := p.Muted
			if !m.BillionContext && m.ProfileOverrides["billion_context"] {
				subtitle = t("此群已单独关闭超长上下文，未跟随机器人档案", "This group overrides the profile and disables Long Context")
				subColor = p.Amber
			}
			ui.Text(subtitle).Style(s.FontSize(metaFont), s.TextColor(subColor), s.Width(s.Fill))
		})
		a.switchControl(&longContextEnabled).Label(t("切换超长上下文", "Toggle Long Context")).OnChange(func() {
			a.channelSetMemberBillionContext(ch.ID, m, !m.BillionContext)
		})
	})
	compactTitle := t("自动压缩上下文", "Auto-compact context")
	curCompact := channels.NormalizeCompactPercent(m.CompactPercent)
	compactDisplay := channelCompactPercentLabel(curCompact)
	compactSubtitle := t("超过阈值后自动执行 /compact", "Auto-run /compact above threshold")
	if m.BillionContext {
		compactDisplay = t("由内置上下文引擎接管", "Managed by built-in context engine")
		compactSubtitle = t("内置引擎折叠历史，容量不足时可使用 /compact 兜底", "Built-in folding with /compact fallback under pressure")
	}
	ui.Row().Key("ch-mem-detail-compact:"+m.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(compactTitle).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Ink))
			ui.Text(compactSubtitle).
				Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Width(s.Fill))
		})
		if m.BillionContext {
			ui.Row().
				Key("ch-mem-detail-compact-disabled:"+m.ID).
				Label(compactTitle).
				Tooltip(t("已开启超长上下文，自动压缩由上下文引擎接管，无法修改阈值", "Long context is enabled; auto-compaction is managed by the context engine and cannot be changed")).
				Style(s.Height(panelToolHeight), s.Padding(0, 8), s.Radius(panelControlRadius), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.NoShrink(true)).
				Children(func() {
					ui.Text(compactDisplay).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.SingleLine(true))
				})
		} else {
			compactBtn := ui.Row().
				Key("ch-mem-detail-compact-btn:"+m.ID).
				Label(compactTitle).
				Tooltip(compactDisplay).
				Style(s.Height(panelToolHeight), s.Padding(0, 8), s.Gap(4), s.Radius(panelControlRadius), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.NoShrink(true), s.Hover(s.Background(p.Hover)))
			compactBtn.Children(func() {
				ui.Text(compactDisplay).Style(s.FontSize(actionFont), s.TextColor(p.Ink), s.SingleLine(true))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted), s.NoShrink(true))
			})
			compactBtn.PopoverMenuButton(func(menu *ui.Menu) {
				for _, percent := range channelCompactPercentOptions {
					pct := percent
					menu.Item(channelCompactPercentLabel(pct)).Checked(curCompact == pct).OnClick(func() {
						a.channelSetMemberCompactPercent(ch.ID, m, pct)
					})
				}
			}, ui.PopoverMenuButtonOptions{
				Placement: ui.Placement{Side: ui.SideBottom, Align: s.End},
			})
		}
	})
	a.channelDockDivider()
	ui.Text(t("工作环境", "Environment")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
	field := func(label, value string) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Text(label).Style(s.FontSize(actionFont), s.TextColor(p.Muted), s.NoShrink(true))
			ui.Text(value).Style(s.FontSize(actionFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.MaxLines(3)).Tooltip(value)
		})
	}
	role := strings.TrimSpace(m.Role)
	if ch.IsCoordinator(m) {
		role = t("主理人 · 沟通、分派与进度汇报", "Coordinator · communication, dispatch and progress")
	} else if role == "" {
		role = m.RoleLabel()
	}
	if role != "" {
		field(t("职责", "Role"), role)
	}
	field(t("技能来源", "Skill source"), skillModeLabel(m.EffectiveSkillMode()))
	field(t("主机", "Host"), channelMemberHost(m))
	field(t("执行引擎", "Engine"), channelMemberEngine(m))
	if m.WorkDir != "" {
		field(t("项目目录", "Directory"), m.WorkDir)
	}
	a.channelDockDivider()
	ui.Text(t("适用规则", "Applicable rules")).Style(s.FontSize(sectionTitleFont), s.FontWeight(s.Bold), s.TextColor(p.Ink))
	rules := memberPolicies(ch, m)
	if len(rules) == 0 {
		ui.Text(t("没有适用的执行规则。", "No rules apply.")).Style(s.FontSize(actionFont), s.TextColor(p.Muted))
	}
	for _, rule := range rules {
		a.channelPolicyRow(ch, rule, false)
	}
}

func channelModeLabel(mode string) string {
	switch mode {
	case "once":
		return t("只接力一轮", "One hop")
	case "direct":
		return t("仅直接响应", "Direct only")
	default:
		return t("自动分工", "Auto")
	}
}

type channelKnowledgeView struct {
	channelID       string
	query           string
	history         bool
	limit           int
	epoch           uint64
	loaded, loading bool
	err             string
	managed         string
	items           []channels.KnowledgeItem
}

// Topic-scoped controls reset while the selected group knowledge stays independent.
func (d *channelDockState) resetTopic(topicID, channelID string) {
	v, open := d.knowledgeView, d.knowledgeOpen
	*d = channelDockState{topicID: topicID}
	if v != nil && v.channelID == channelID {
		d.knowledgeView, d.knowledgeOpen = v, open
	}
}
func (a *App) channelKnowledgePanel(ch channels.Channel) {
	key := "ch-knowledge-scroll:" + ch.ID
	ui.ScrollView().Key(key).TrackScroll(a.scrollState(key)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(10, 14, 12, 14), s.Gap(10)).Children(func() {
		ui.DynamicOn(a.channelUIRev.Get, func(uint64) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(t("群聊知识库", "Group knowledge")).Style(panelSection(a.channelDockPalette().Ink))
				ui.Spacer()
				count := ch.KnowledgeCount
				for _, cur := range a.channels.list {
					if cur.ID == ch.ID {
						count = cur.KnowledgeCount
						break
					}
				}
				ui.Text(fmt.Sprintf(t("%d 条", "%d items"), count)).Style(s.FontSize(11), s.TextColor(a.channelDockPalette().Muted))
			})
			a.channelKnowledgeSection(ch)
		})
	})
}

func (a *App) openKnowledgeView(ch channels.Channel) {
	d := &a.channels.dock
	if ch.IsDM() {
		return
	}
	if d.deliverables != nil {
		d.deliverables.selected = false
	}
	d.memberID = ""
	d.workOpen = false
	if d.knowledgeView == nil || d.knowledgeView.channelID != ch.ID {
		d.knowledgeView = &channelKnowledgeView{channelID: ch.ID, limit: 30, items: a.channelGW().RenderKnowledge(ch)}
	}
	d.knowledgeOpen = true
	a.loadKnowledgeView(d.knowledgeView)
}
func (a *App) loadKnowledgeView(v *channelKnowledgeView) {
	if v == nil {
		return
	}
	v.epoch++
	epoch := v.epoch
	v.loading, v.err = true, ""
	query, limit, history := strings.TrimSpace(v.query), v.limit, v.history
	gw := a.channelGW()
	a.notifyChannelsUI()
	go func() {
		items, err := gw.SearchChannelKnowledge(v.channelID, query, limit, history)
		a.post(func() {
			if a.channels == nil || a.channels.dock.knowledgeView != v || v.epoch != epoch {
				return
			}
			v.loading = false
			if err != nil {
				v.err = err.Error()
			} else {
				v.loaded = true
				v.items = items
			}
			a.notifyChannelsUI()
		})
	}()
}
func (a *App) channelKnowledgeSection(ch channels.Channel) {
	p := a.channelDockPalette()
	v := a.channels.dock.knowledgeView
	if v == nil {
		return
	}
	ui.Column().Key("ch-knowledge-sec").Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
		ui.Text(t("可复用成果 · 自动沉淀", "Reusable results · automatic")).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink))
		ui.Text(t("跨话题复用已完成的结论和文件。", "Reuse completed results and files across topics.")).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.Width(s.Fill), s.MaxLines(2))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.TextInput(bindUI(&v.query)).Placeholder(t("搜索知识库…", "Search knowledge…")).Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.FontSize(11))
			a.workGhostAction("knowledge-search", "search", t("搜索", "Search"), "", false, func() { v.limit = 30; a.loadKnowledgeView(v) })
		})
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
			label := t("历史版本", "Older versions")
			if v.history {
				label = t("仅当前版本", "Current versions")
			}
			a.workGhostAction("knowledge-history", "list", label, "", false, func() { v.history = !v.history; v.limit = 30; a.loadKnowledgeView(v) })
			ui.Spacer()
			a.workGhostAction("knowledge-refresh", "refresh", t("刷新", "Refresh"), "", false, func() { a.loadKnowledgeView(v) })
		})
		if v.err != "" {
			ui.Text(t("知识库读取失败：", "Knowledge could not be loaded: ")+v.err).Style(s.FontSize(metaFont), s.TextColor(p.Red))
		}
		if len(v.items) == 0 {
			if v.loading {
				ui.Text(t("正在读取知识库…", "Loading knowledge…")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			} else if v.loaded && strings.TrimSpace(v.query) != "" {
				ui.Text(t("未找到匹配成果", "No matching results")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			} else {
				ui.Text(t("暂无可复用成果，阶段完成或共享 Demo 后将自动沉淀。", "No reusable results yet. Completed stages and shared demos will appear automatically.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Width(s.Fill), s.MaxLines(4))
			}
			return
		}
		var auto, manual, old []channels.KnowledgeItem
		for _, item := range v.items {
			if item.Status == channels.KnowledgeSuperseded {
				old = append(old, item)
			} else if item.Automatic {
				auto = append(auto, item)
			} else {
				manual = append(manual, item)
			}
		}
		for _, group := range []struct {
			title string
			items []channels.KnowledgeItem
		}{{t("自动沉淀", "Automatically collected"), auto}, {t("手动收藏", "Manually saved"), manual}, {t("已替代版本", "Superseded versions"), old}} {
			if len(group.items) == 0 {
				continue
			}
			ui.Text(group.title).Style(s.FontSize(metaFont), s.FontWeight(600), s.TextColor(p.Muted))
			for _, item := range group.items {
				a.channelKnowledgeResultCard(ch, v, item)
			}
		}
		if len(v.items) >= v.limit && v.limit < 100 {
			a.workGhostAction("knowledge-more", "chevron-down", t("加载更多", "Load more"), "", false, func() { v.limit = min(100, v.limit+30); a.loadKnowledgeView(v) })
		}
	})
}

var knowledgeArtifactMachineRef = regexp.MustCompile(` *\(kn-auto-artifact-[a-f0-9]+\)`)

func (a *App) channelKnowledgeResultCard(ch channels.Channel, v *channelKnowledgeView, item channels.KnowledgeItem) {
	p := a.palette
	ui.Column().Key("ch-kn:"+item.ID).Style(s.Width(s.Fill), s.Gap(5), s.Padding(7, 3), s.Radius(6)).Children(func() {
		title := item.Title
		icon := "knowledge-book"
		label := item.Kind.Label()
		if item.Automatic && item.Artifact == nil {
			label = t("阶段结论", "Stage conclusion")
		}
		if item.Artifact != nil {
			title = item.Artifact.Name
			icon = "file-text"
			label = t("文件", "File")
			if isDeliverableHTML(channelArtifact{Name: item.Artifact.Name, Mime: item.Artifact.Mime}) {
				label, icon = "Demo", "file-code"
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Icon(Chrome(icon)).Style(s.Width(16), s.Height(16), s.TextColor(p.Brand), s.NoShrink(true))
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.FontWeight(550), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(title)
			ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Muted), s.NoShrink(true))
		})
		if item.Pinned || item.Status == channels.KnowledgeSuperseded {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				if item.Pinned {
					deliverableListStatus(t("置顶", "Pinned"), p.Muted)
				}
				if item.Status == channels.KnowledgeSuperseded {
					deliverableListStatus(t("历史版本", "Older version"), p.Amber)
				}
			})
		}
		scope := item.SourceTopicTitle
		if scope == "" && item.TopicID != "" {
			if top, ok := ch.TopicByID(item.TopicID); ok {
				scope = top.Title
			}
		}
		if scope != "" {
			ui.Text(t("来源话题：", "Source topic: ")+scope).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
		}
		if item.Automatic && !item.SourceAvailable {
			a.workKindBadge(t("来源消息暂不可用", "Source message unavailable"), p.Amber)
		}

		if (item.Artifact == nil || !item.Automatic) && item.Content != "" && item.Content != title {
			content := item.Content
			if item.Automatic && item.Artifact == nil {
				content = knowledgeArtifactMachineRef.ReplaceAllString(content, "")
				if before, _, ok := strings.Cut(content, "已发布可复用成果"); ok {
					content = strings.TrimSpace(before)
				}
			}
			ui.Text(deliverablePlainExcerpt(content)).Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2), s.Ellipsis("…")).Tooltip(content)
		}
		if art := item.Artifact; art != nil {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
				ui.Text(fmt.Sprintf("v%d", art.Version)).Style(s.FontSize(11), s.TextColor(p.Muted))
				ui.Text(formatArtifactSize(art.Size)).Style(s.FontSize(11), s.TextColor(p.Muted))

			})
			if !art.LocalAvailable && art.SourceOnly && art.SourceNode > 0 {
				a.workKindBadge(t("源节点在线时可读取", "Available when origin online"), p.Amber)
			} else if !art.LocalAvailable {
				a.workKindBadge(t("文件副本暂不可用", "File copy unavailable"), p.Amber)
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
			if art := item.Artifact; art != nil && (art.LocalAvailable || art.SourceOnly && art.SourceNode > 0) {
				art := art
				f := channels.Artifact{ID: art.ID, Version: art.Version, Message: art.MessageID, Name: art.Name, Kind: art.Kind, Mime: art.Mime, Digest: art.Digest, Size: art.Size, SourceNode: art.SourceNode, SourceOnly: art.SourceOnly}
				label := t("预览文件", "Preview file")
				if isDeliverableHTML(f) {
					label = t("预览 Demo", "Preview demo")
				}
				a.workGhostAction("kn-prev:"+item.ID, "expand", label, "", false, func() {
					if isDeliverableHTML(f) {
						a.openDeliverableHTML(art.TopicID, f)
					} else {
						a.openDeliverableArtifact(art.TopicID, f)
					}
				})
			}
			a.workGhostAction("kn-reuse:"+item.ID, "copy", t("复用到当前话题", "Reuse in this topic"), t("仅生成引用草稿，不自动发送", "Prepare a draft; do not send automatically"), false, func() { a.reuseKnowledgeDraft(ch.ID, item) })
			if item.SourceAvailable && item.RequestMessageID > 0 && item.TopicID != "" {
				a.workGhostAction("kn-stage:"+item.ID, "external-link", t("来源阶段", "Source stage"), "", false, func() {
					if top, ok := ch.TopicByID(item.TopicID); ok {
						if a.channels.activeTopicID != top.ID {
							a.selectTopic(ch.ID, top.ID)
						}
						a.openDeliverableTask(ch, top, item.RequestMessageID, item.Title)
					}
				})
			} else if item.SourceAvailable && item.SourceMsgID > 0 && item.TopicID != "" {
				a.deliverableJumpTag("kn-msg:"+item.ID, ch.ID, item.TopicID, item.SourceMsgID)
			}
			a.workGhostAction("kn-manage:"+item.ID, "", t("管理", "Manage"), "", false, func() {
				if v.managed == item.ID {
					v.managed = ""
				} else {
					v.managed = item.ID
				}
				a.notifyChannelsUI()
			})
		})
		if v.managed == item.ID {
			a.channelKnowledgeManagement(ch, v, item)
		}
		a.channelDockDivider()
	})
}
func (a *App) channelKnowledgeManagement(ch channels.Channel, v *channelKnowledgeView, item channels.KnowledgeItem) {
	p := a.palette
	reload := func() { a.refreshChannelsCache(ch.ID, a.channels.activeTopicID); a.loadKnowledgeView(v) }
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(5)).Children(func() {
		pin := t("置顶", "Pin")
		if item.Pinned {
			pin = t("取消置顶", "Unpin")
		}
		ui.Button(pin).Style(s.Height(24), s.FontSize(11), panelPlainStyle(p)).OnClick(func() {
			next := item
			next.Pinned = !next.Pinned
			if _, err := a.channelGW().UpdateKnowledge(next); err != nil {
				a.err = err.Error()
			} else {
				reload()
			}
		})
		if !item.Automatic {
			status := t("标为替代", "Supersede")
			if item.Status == channels.KnowledgeSuperseded {
				status = t("恢复生效", "Activate")
			}
			ui.Button(status).Style(s.Height(24), s.FontSize(11), panelPlainStyle(p)).OnClick(func() {
				next := item
				if next.Status == channels.KnowledgeSuperseded {
					next.Status = channels.KnowledgeActive
				} else {
					next.Status = channels.KnowledgeSuperseded
				}
				if _, err := a.channelGW().UpdateKnowledge(next); err != nil {
					a.err = err.Error()
				} else {
					reload()
				}
			})
		}
		ui.Button(t("删除", "Delete")).Style(s.Height(24), s.FontSize(11), panelDangerStyle(p)).OnClick(func() {
			if err := a.channelGW().DeleteKnowledge(item.ID, ch.ID); err != nil {
				a.err = err.Error()
			} else {
				reload()
			}
		})
	})
}
func (a *App) reuseKnowledgeDraft(channelID string, item channels.KnowledgeItem) {
	ch, top, ok := a.activeTopic()
	if !ok || ch.ID != channelID || item.ChannelID != channelID {
		return
	}
	text := fmt.Sprintf(t("请查阅群聊知识库条目 %s，通过 channel_search(scope=\"channel\", knowledge_id=\"%s\") 检索阶段结论与引用。", "Consult group knowledge item %s using channel_search(scope=\"channel\", knowledge_id=\"%s\") to retrieve the conclusion and references."), item.ID, item.ID)
	if item.Artifact != nil {
		text = fmt.Sprintf(t("请复用群聊知识库条目 %s 的固定文件版本，调用 artifact_read(knowledge_id=\"%s\", action=\"download\", path=%q) 获取原文件；目标文件名可调整，请保留源文件。", "Reuse the fixed artifact version of group knowledge item %s via artifact_read(knowledge_id=\"%s\", action=\"download\", path=%q); adjust the destination filename if needed and keep the original file unchanged."), item.ID, item.ID, cleanArtifactFilename(item.Artifact.Name))
	}
	draft := a.channels.draftPtr(top.ID)
	if strings.TrimSpace(*draft) != "" {
		*draft += "\n"
	}
	*draft += text
	a.channels.refocus = true
	a.notifyChannelsUI()
}

func (a *App) channelActivityDock(top channels.Topic) {
	st := a.channels
	d := &st.dock
	p := a.palette
	ui.Row().Style(s.Width(s.Fill), s.Height(lightsRowHeight), s.Padding(0, 14), s.Align(s.Center), s.Gap(6)).Children(func() {
		a.headerButton("chevron-left", t("返回详情", "Back to details"), false, func() { d.workOpen = false; a.notifyChannelsUI() })
		ui.Text(t("本话题活动", "Topic activity")).Style(panelSection(p.Ink), s.Grow(1))
		a.desktopTopButton("refresh", t("刷新活动", "Refresh activity"), false, func() { a.loadTopicWork(top.ID); a.notifyChannelsUI() })
		a.desktopTopButton("x", t("收起右栏", "Collapse the dock"), false, func() { a.dockCollapsed = true })
	})
	key := "ch-activity:" + top.ID
	ui.ScrollView().Key(key).TrackScroll(a.scrollState(key)).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(10, 14), s.Gap(12)).Children(func() {
		channelRegion(a, func() string {
			return fmt.Sprintf("%d:%d:%t:%s", st.revision, d.workDetailRoot, d.workRelationsAll, d.workErr)
		}, func() {
			if d.topicID != top.ID {
				return
			}
			if d.workErr != "" {
				ui.Text(d.workErr).Style(s.FontSize(metaFont), s.TextColor(p.Red))
				return
			}
			a.channelWorkspaceTaskRelations(top, d.work)
			ui.Text(t("输入回执", "Input receipts")).Style(panelSection(p.Ink))
			found := false
			msgs := st.messages[top.ID]
			for i := len(msgs) - 1; i >= 0; i-- {
				msg := msgs[i]
				for _, tool := range msg.Tools {
					if !channels.IsChannelInputTool(tool) {
						continue
					}
					found = true
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						a.workRefJumpTag(fmt.Sprintf("activity-input:%d", msg.ID), top.ID, msg.ID)
						sender := msg.SenderName
						if sender == "" {
							sender = t("未知", "Unknown")
						}
						ui.Text(sender).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
					})
					a.channelInputReceiptCards(msg)
					break
				}
			}
			if !found {
				ui.Text(t("已加载的消息中暂无回执", "No receipts in loaded messages")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			ui.Text(t("成果来源", "Deliverable sources")).Style(panelSection(p.Ink))
			if len(d.artifacts) == 0 {
				ui.Text(t("暂无共享成果", "No shared deliverables")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
			}
			for _, f := range d.artifacts {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					a.workRefJumpTag(fmt.Sprintf("activity-artifact:%d:%d", f.ID, f.Version), top.ID, f.Message)
					author := f.Author
					if author == "" {
						author = t("未知", "Unknown")
					}
					ui.Text(author+" · "+f.Name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(metaFont), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…")).Tooltip(f.Name)
				})
			}
			a.channelWorkspaceContextPanel(top, d.work)
			a.channelActivityTimeline(top, d.work)
		})
	})
}
