package app

import (
	"bytes"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

func (a *App) loadTopicWork(id string) {
	w, err := a.channels.store.Workspace(id)
	if err != nil {
		a.err = err.Error()
		return
	}
	if a.channels.dock.topicID != id {
		a.channels.dock = channelDockState{topicID: id}
	}
	a.channels.dock.work = w
	if a.channels.pendingByTopic == nil {
		a.channels.pendingByTopic = map[string]int{}
	}
	a.channels.pendingByTopic[id] = len(workspacePendingNotes(w))
	files, err := a.channels.store.Artifacts(id, false)
	if err != nil {
		a.err = err.Error()
		return
	}
	a.channels.dock.artifacts = files
	if wts, err := a.channels.store.ListTopicWorktrees(id); err == nil {
		a.channels.dock.worktrees = wts
	}
	if syncMap, _, latestMsgID, err := a.channels.store.ListTopicMemberSync(id); err == nil {
		if a.channels.memberSync == nil {
			a.channels.memberSync = map[string]map[string]channels.TopicMemberSync{}
		}
		if a.channels.topicPubLatest == nil {
			a.channels.topicPubLatest = map[string]int64{}
		}
		a.channels.memberSync[id] = syncMap
		a.channels.topicPubLatest[id] = latestMsgID
	}
	a.channels.revision++
	a.notifyChannelsUI()
}

func workLabel(v string) string {
	labels := map[string]string{
		"已回复": "Answered", "等待响应": "Awaiting response", "执行中": "Running", "进行中": "In progress", "失败": "Failed", "中断": "Interrupted",
		"成员不可用": "Member unavailable",
		"待决":    "Decision",
		"已处理":   "Handled",
		"完成":    "Complete",
		"阻塞":    "Blocked",
		"暂停":    "Paused",
		"重复":    "Duplicate",
		"上限":    "Hop limit",
		"只读":    "Read-only",
		"策略":    "Stop policy",
	}
	if s, ok := labels[v]; ok {
		return t(v, s)
	}
	return v
}

func workKindColor(kind string, p Palette) style.Color {
	switch kind {
	case "完成":
		return p.Green
	case "已回复":
		return p.Brand
	case "待决", "阻塞", "暂停", "上限":
		return p.Amber
	case "成员不可用":
		return p.Red
	default:
		return p.Muted
	}
}

func formatArtifactSize(n int) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// workCardSurface applies tactile elevation (lifted surface, hairline edge,
// soft shadow in light mode; rim highlight + deep shadow in dark mode).
func (a *App) workCardSurface(el ui.Element, radius float32) ui.Element {
	p := a.palette
	if p.Dark {
		return el.Style(style.Radius(radius), style.Background(p.DrawerSelected), style.BorderWidth(1), style.BorderColor(p.DrawerSelectedEdge), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: hexa(0xFFFFFF, 0.04), Inset: true}, style.BoxShadow{X: 0, Y: 2, Blur: 6, Spread: 0, Color: hexa(0x000000, 0.24)}))
	}
	return el.Style(style.Radius(radius), style.Background(p.Surface), style.BorderWidth(1), style.BorderColor(p.CardEdge), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.CardShadow}, style.BoxShadow{X: 0, Y: 2, Blur: 6, Spread: 0, Color: hexa(0x181B22, 0.03)}))
}

// workGhostAction renders a quiet inline action that stays subtle at rest
// and reveals a soft hover pill so cards stay uncluttered.
func (a *App) workGhostAction(key, icon, label, tooltip string, accent bool, onClick func()) {
	p := a.palette
	btn := ui.ButtonBase().Key(key).Style(style.Height(22), style.Padding(0, 6), style.Radius(6), style.NoShrink(true)).Label(label)
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}

	fg := p.Muted
	if accent {
		fg = p.Brand
		btn.Style(style.Background(hexaAlpha(p.Brand, 0.10)))
		btn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.18))))
	} else {
		btn.Style(style.Hover(style.Background(p.Hover)))
	}
	btn.Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
			if icon != "" {
				if svg := Chrome(icon); svg != nil {
					ui.Icon(svg).Style(style.Width(11), style.Height(11), style.TextColor(fg), style.NoShrink(true))
				}
			}
			ui.Text(label).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(fg), style.SingleLine(true))
		})
	})
	btn.OnClick(func() {
		onClick()
	})
}

func (a *App) workKindBadge(text string, tint style.Color) {
	ui.Row().Style(style.Height(19), style.Padding(0, 7), style.Radius(5), style.NoShrink(true), style.Align(style.Center), style.Gap(4), style.Background(hexaAlpha(tint, 0.11))).Children(func() {
		ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.NoShrink(true), style.Background(tint))
		ui.Text(text).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(tint), style.SingleLine(true))
	})
}

func (a *App) workRefTag(ref string) {
	p := a.palette
	ui.Row().Style(style.Height(18), style.Padding(0, 5), style.Radius(4), style.NoShrink(true), style.Align(style.Center), style.Background(p.Chip)).Children(func() {
		ui.Text(ref).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Muted), style.SingleLine(true))
	})
}

func (a *App) workRefJumpTag(key, topicID string, msgID int64) {
	if msgID <= 0 {
		return
	}
	p := a.palette
	ref := fmt.Sprintf("#%d", msgID)
	btn := ui.ButtonBase().Key(key).Style(style.Height(18), style.Padding(0, 5), style.Radius(4), style.NoShrink(true), style.Align(style.Center), style.Background(p.Chip)).Label(t("跳转到 ", "Jump to ") + ref).Tooltip(t("跳转到消息 ", "Jump to message ") + ref)
	btn.Style(style.Hover(style.Background(hexaAlpha(p.Brand, 0.16))))
	btn.Children(func() {
		ui.Text(ref).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Brand), style.SingleLine(true))
	})
	btn.OnClick(func() {
		a.jumpToChannelMessage(topicID, msgID)
	})
}

func formatTokenCount(n uint64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return fmt.Sprint(n)
	}
}

func taskRelationStatusColor(status string, p Palette) style.Color {
	switch status {
	case "完成":
		return p.Green
	case "执行中", "进行中":
		return p.Brand
	case "失败":
		return p.Red
	case "中断", "待决", "阻塞", "等待响应":
		return p.Amber
	default:
		return p.Muted
	}
}

func workspaceTurnCount(w channels.Workspace) int {
	turns := 0
	for _, r := range w.Turns {
		if r.Action == "" {
			turns++
		}
	}
	return turns
}

func workspacePendingNotes(w channels.Workspace) []channels.Note {
	var pending []channels.Note
	for i := len(w.Notes) - 1; i >= 0; i-- {
		n := w.Notes[i]
		if n.Kind == "待决" || n.Kind == "阻塞" {
			pending = append(pending, n)
		}
	}
	return pending
}

type channelDockTab struct {
	icon, label         string
	count               int
	showCount, alertDot bool
}

func (a *App) channelWorkspaceTabs() {
	st := &a.channels.dock

	turns := workspaceTurnCount(st.work)
	pendingCount := len(workspacePendingNotes(st.work))
	a.channelDockTabs("work", st.workTab, []channelDockTab{
		{"sparkles", t("任务", "Tasks"), 0, false, pendingCount > 0},
		{"folder", t("文件", "Files"), len(st.artifacts), len(st.artifacts) > 0, false},
		{"list", t("历史", "History"), turns, turns > 0, false},
	}, func(idx int) { st.workTab = idx })
}

func (a *App) channelDockTabs(key string, selected int, tabs []channelDockTab, selectTab func(int)) {
	p := a.palette
	ui.Row().Key(key+"-tabs").Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(18), style.Padding(0, 14)).Children(func() {
		for i, item := range tabs {
			idx := i
			label := item.label
			active := selected == idx
			aria := label
			if item.showCount {
				aria = fmt.Sprintf("%s %d", label, item.count)
			}
			tab := ui.Column().Key(fmt.Sprintf("%s-tab:%d", key, idx)).Label(aria).Style(style.MinWidth(0), style.Height(38))
			color := p.Muted
			if active {
				color = p.Ink
			}
			tab.Children(func() {
				ui.Row().Style(style.Height(36), style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Icon(Chrome(item.icon)).Style(style.Width(14), style.Height(14), style.TextColor(color), style.NoShrink(true))
					ui.Text(label).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(color), style.SingleLine(true))
					if item.alertDot {
						ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.NoShrink(true), style.Background(p.Amber))
					}
					if item.showCount {
						ui.Text(fmt.Sprint(item.count)).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true))
					}
				})
				if active {
					ui.Box().Style(style.Width(style.Fill), style.Height(2), style.Radius(1), style.Background(p.Brand))
				}
			})
			tab.OnClick(func() {
				if !active {
					selectTab(idx)
				}
			})
		}
	})
}

func (a *App) channelWorkspace(top channels.Topic) {
	st := &a.channels.dock
	w := st.work
	pending := workspacePendingNotes(w)
	turns := workspaceTurnCount(w)

	switch st.workTab {
	case 1:
		a.channelWorkspaceFiles(top)
	case 2:
		a.channelWorkspaceHistory(top, turns)
	default:
		a.channelWorkspaceOverview(top, pending)
	}
}

func (a *App) workAuthorAvatar(memberID, author string) {
	p := a.palette
	if ch, ok := a.activeChannel(); ok {
		if m, found := ch.MemberByID(memberID); found {
			a.memberAgentAvatar(m.Avatar, m.AgentKind, 20, m.Enabled)
			return
		}
	}
	initial := "?"
	if r := []rune(strings.TrimSpace(author)); len(r) > 0 {
		initial = strings.ToUpper(string(r[0]))
	}
	ui.Box().Style(style.Width(20), style.Height(20), style.Radius(6), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Background(hexaAlpha(p.Brand, 0.12))).Children(func() {
		ui.Text(initial).Style(style.FontSize(10), style.FontWeight(700), style.TextColor(p.Brand))
	})
}

func (a *App) channelWorkspaceOverview(top channels.Topic, pending []channels.Note) {
	p := a.palette
	// Put decisions and blockers before the task list.
	if len(pending) > 0 {
		ui.Column().Key("work-pending").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.NoShrink(true), style.Background(p.Amber))
				ui.Text(t("待你处理", "Needs attention")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(9), style.Align(style.Center), style.Background(hexaAlpha(p.Amber, 0.14))).Children(func() {
					ui.Text(fmt.Sprint(len(pending))).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Amber))
				})
			})
			ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(hexaAlpha(p.Amber, 0.08)), style.BorderWidth(1), style.BorderColor(hexaAlpha(p.Amber, 0.22))).Children(func() {
				for i, n := range pending {
					note := n
					a.workCardSurface(ui.Row().Key(fmt.Sprintf("pending-item:%d:%d", note.Source, i)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(9)), 9).Children(func() {
						ui.Box().Style(style.Width(3), style.Height(style.Fill), style.Radius(2), style.NoShrink(true), style.Background(p.Amber))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
								a.workKindBadge(workLabel(note.Kind), p.Amber)
								a.workRefJumpTag(fmt.Sprintf("pending-source:%d:%d", note.Source, i), top.ID, note.Source)
								ui.Box().Style(style.Grow(1))
								a.workGhostAction(fmt.Sprintf("p-cite:%d:%d", note.Source, i), "", t("引用", "Cite"), "", false, func() {
									draft := a.channels.draftPtr(top.ID)
									*draft += fmt.Sprintf(" #%d ", note.Source)
									a.channels.refocus = true
								})
								a.workGhostAction(fmt.Sprintf("p-close:%d:%d", note.Source, i), "check", t("已处理", "Done"),
									t("仅标记已处理，不会授权或启动任务", "Marks handled without authorizing work"), true, func() {
										if err := a.channels.store.CloseNote(top.ID, note); err != nil {
											a.err = err.Error()
										} else {
											a.loadTopicWork(top.ID)
										}
									})
							})
							ui.Text(note.Text).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(p.Ink), style.MaxLines(4)).Tooltip(note.Text)
						})
					})
				}
			})
		})
	}

	a.channelWorkspaceTaskRelations(top, a.channels.dock.work)
}

func (a *App) channelWorkspaceFiles(top channels.Topic) {
	c := ui.Current()
	st := &a.channels.dock
	p := a.palette
	ch, ok := a.activeChannel()
	enabled := ok && ch.Collaboration.SharedFilesEnabled()
	ui.Column().Key("work-files").Style(style.Width(style.Fill), style.Gap(9)).Children(func() {
		if !enabled {
			ui.Text(t("群聊已关闭文件共享。已存文件仍可由你另存为。", "Sharing is off. You can still save existing files.")).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
		}
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("共享文件与补丁", "Shared files and patches")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			if enabled && top.Status != channels.TopicResolved {
				ui.PrimaryButton(t("共享文件…", "Share file…")).Style(style.Height(26), style.FontSize(metaFont)).OnClick(func() {
					a.pickTopicArtifact(top.ID)
				})
			}
		})
		if len(st.artifacts) == 0 && !enabled {
			return
		}
		if len(st.artifacts) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16, 14), style.Radius(12), style.Gap(5), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
				ui.Text(t("还没有共享文件", "No shared files yet")).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink))
				ui.Text(t("仅本话题成员可通过 MCP 读取。每个文件最多 16 MiB，同名更新保留历史版本。", "Available via MCP to this topic. Up to 16 MiB per file. Reusing a name preserves previous versions.")).
					Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			for _, f := range st.artifacts {
				file := f
				ref := fmt.Sprintf("E%d v%d", file.ID, file.Version)
				pillText := t("文件", "File")
				pillTint := p.Brand
				if file.Kind == "patch" {
					pillText = t("补丁", "Patch")
					pillTint = p.Amber
				}
				a.workCardSurface(ui.Column().Key(fmt.Sprintf("artifact:%d", file.Message)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6)), 9).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workKindBadge(pillText, pillTint)
						ui.Text(file.Name).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(file.Name)
					})
					ui.Textf("%s · %s · %s", ref, file.Author, formatArtifactSize(file.Size)).
						Style(style.FontSize(metaFont), style.TextColor(p.Muted))
					ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
						a.workGhostAction(fmt.Sprintf("art-preview:%d", file.Message), "expand", t("预览", "Preview"), "", true, func() {
							a.openArtifactPreview(top.ID, file)
						})
						if enabled {
							a.workGhostAction(fmt.Sprintf("art-cite:%d", file.Message), "", t("引用", "Cite"), "", false, func() {
								draft := a.channels.draftPtr(top.ID)
								*draft += fmt.Sprintf(" #%d (%s) ", file.Message, ref)
								a.channels.refocus = true
							})
						}
						a.workGhostAction(fmt.Sprintf("art-save:%d", file.Message), "", t("另存为", "Save as"), "", false, func() {
							a.saveTopicArtifact(top.ID, file)
						})
						a.workGhostAction(fmt.Sprintf("art-sha:%d", file.Message), "copy", "SHA-256", file.Digest, false, func() {
							c.WriteClipboard(file.Digest)
							c.AddToast(ui.Toast{ID: "artifact-copy-sha", Title: t("SHA-256 已复制", "SHA-256 copied"), Type: "success"})
						})
					})
				})
			}
		})
		if !enabled {
			return
		}
		ui.Text(t("仅本话题成员可通过 MCP 读取，单文件上限 16 MiB。", "Accessible via MCP within this topic, up to 16 MiB per file.")).
			Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted))
		if len(st.worktrees) > 0 {
			ui.Column().Key("work-worktrees").Style(style.Width(style.Fill), style.Gap(6), style.Padding(8, 0, 0, 0)).Children(func() {
				ui.Text(t("隔离 Worktree", "Isolated worktrees")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
				for _, wt := range st.worktrees {
					item := wt
					a.workCardSurface(ui.Column().Key("wt:"+item.MemberID).Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(4)), 8).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
							a.workKindBadge(item.Branch, p.Brand)
							ui.Box().Style(style.Grow(1))
							a.workGhostAction("wt-rm:"+item.MemberID, "trash", t("清理", "Clean"), t("移除该隔离 worktree", "Remove isolated worktree"), false, func() {
								if err := a.channelRemoveWorktree(top.ID, item.MemberID, false); err != nil {
									a.err = err.Error()
								} else {
									a.loadTopicWork(top.ID)
								}
							})
						})
						ui.Text(item.WorktreePath).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(item.WorktreePath)
					})
				}
			})
		}
	})
}

func (a *App) channelWorkspaceHistory(top channels.Topic, turns int) {
	c := ui.Current()
	st := &a.channels.dock
	w := st.work
	p := a.palette

	// 1. Usage summary tray with elevated metric cards.
	ui.Column().Key("work-usage").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("调用与用量", "Calls and usage")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Radius(12), style.Gap(8), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				metric := func(val, label string) {
					a.workCardSurface(ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(8, 6), style.Align(style.Center), style.Gap(2)), 8).Children(func() {
						ui.Text(val).Style(style.FontSize(14), style.FontWeight(700), style.TextColor(p.Ink), style.SingleLine(true))
						ui.Text(label).Style(style.FontSize(badgeFont), style.TextColor(p.Muted), style.SingleLine(true))
					})
				}
				metric(fmt.Sprint(turns), t("成员调用", "Turns"))
				metric(fmt.Sprint(w.Tools), t("工具调用", "Tools"))
				metric(fmt.Sprintf("%.1fs", float64(w.Millis)/1000), t("累计耗时", "Duration"))
			})
			if w.Reported > 0 {
				ui.Textf(t("上下文增长 %d Token（%d 次上报）", "Context growth %d tokens (%d reports)"), w.Tokens, w.Reported).
					Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.Padding(0, 2))
			}
			var costs []string
			for currency, amount := range w.Costs {
				costs = append(costs, fmt.Sprintf("%.5f %s", amount, currency))
			}
			sort.Strings(costs)
			if len(costs) > 0 {
				ui.Text(t("已上报费用 · ", "Reported cost · ")+strings.Join(costs, " · ")).Style(style.FontSize(metaFont), style.TextColor(p.Ink), style.Padding(0, 2))
			}
		})
	})

	// 1b. Per-member context usage, compaction/reset count & sync cursor.
	a.channelWorkspaceContextPanel(top, w)

	// 2. Topic history search card.
	ui.Column().Key("work-search").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("查阅话题历史", "Search topic history")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Radius(12), style.Gap(7), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			runSearch := func() {
				q := strings.TrimSpace(st.query)
				if q == "" {
					return
				}
				v, err := a.channels.store.Search(top.ID, q)
				if err != nil {
					a.err = err.Error()
				} else {
					if v == "" {
						v = t("没有匹配记录", "No matches")
					}
					st.result = v
				}
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				inp := ui.TextInput(bindUI(&st.query))
				inp.Placeholder(t("关键词或 #编号", "Keyword or #ID")).Style(style.Grow(1), style.MinWidth(0))
				inp.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						runSearch()
						return true
					}
					return false
				})
				ui.Button(t("查找", "Search")).Style(style.Height(toolButtonSize)).OnClick(func() {
					runSearch()
				})
			})
			if st.result != "" {
				a.workCardSurface(ui.Column().Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(6)), 8).Children(func() {
					ui.Text(st.result).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(p.Ink))
					a.workGhostAction("copy-search", "copy", t("复制结果", "Copy results"), "", false, func() {
						c.WriteClipboard(st.result)
						c.AddToast(ui.Toast{ID: "channel-copy-search", Title: t("搜索结果已复制", "Results copied"), Type: "success"})
					})
				})
			}
		})
	})

	// 3. Task history timeline cards.
	ui.Column().Key("work-turns").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Text(t("任务记录", "Task history")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
		if len(w.Turns) == 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(12), style.Radius(11), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
				ui.Text(t("暂无任务记录", "No task history yet")).Style(style.FontSize(metaFont), style.TextColor(p.Muted))
			})
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			for i := len(w.Turns) - 1; i >= 0; i-- {
				r := w.Turns[i]
				if r.Action != "" {
					if len(r.Requests) > 0 || r.Action == "task_update" || r.Action == "task_complete" || r.Action == "verify_report" {
						a.workCardSurface(ui.Column().Key(fmt.Sprintf("turn-act:%d:%d", r.ID, i)).Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(4)), 8).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(r.Author).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink))
								a.workRefTag(fmt.Sprintf("#%d", r.ID))
								ui.Box().Style(style.Grow(1))
							})
							ui.Text(r.Summary).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(3)).Tooltip(r.Summary)
						})
					}
					continue
				}
				status := map[channels.MessageStatus]string{
					channels.MessageDone:      t("已回复", "Answered"),
					channels.MessageStreaming: t("执行中", "Running"),
					channels.MessageError:     t("失败", "Failed"),
					channels.MessageCancelled: t("取消", "Cancelled"),
				}[r.Status]
				statusTint := p.Muted
				switch r.Status {
				case channels.MessageDone:
					statusTint = p.Green
				case channels.MessageStreaming:
					statusTint = p.Brand
				case channels.MessageError:
					statusTint = p.Red
				}
				if r.Stop != "" {
					status = workLabel(r.Stop)
					statusTint = workKindColor(r.Stop, p)
				}
				if r.Skipped != "" {
					status += " · " + t("跳过", "Skipped ") + workLabel(r.Skipped)
				}
				a.workCardSurface(ui.Column().Key(fmt.Sprintf("turn:%d:%d", r.ID, i)).Style(style.Width(style.Fill), style.Padding(9, 10), style.Gap(5)), 8).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workAuthorAvatar(r.Member, r.Author)
						ui.Text(r.Author).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"))
						a.workRefTag(fmt.Sprintf("#%d", r.ID))
						ui.Box().Style(style.Grow(1))
						a.workKindBadge(status, statusTint)
					})
					if r.Task != "" {
						ui.Textf("↩ #%d  %s", r.Trigger, r.Task).Style(style.Width(style.Fill), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(r.Task)
					}
					if r.Millis > 0 {
						ui.Textf(t("%.1f 秒 · 工具 %d", "%.1fs · %d tools"), float64(r.Millis)/1000, r.Tools).
							Style(style.FontSize(badgeFont), style.TextColor(p.Faint))
					}
				})
			}
		})
	})
}

func cleanArtifactFilename(filename string) string {
	name := strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/")
	name = filepath.Base(name)
	name = strings.ReplaceAll(name, "\x00", "")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, ":", "_")
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

// defaultSavePath returns an absolute path in an existing writable directory.
// Passing a bare filename to mygo.Dialog.Save on macOS turns into directoryURL
// "." which can hang SavePanelService when the .app cwd is "/".
func defaultSavePath(filename string) string {
	name := cleanArtifactFilename(filename)
	dir := ""
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		downloads := filepath.Join(home, "Downloads")
		if info, err := os.Stat(downloads); err == nil && info.IsDir() {
			dir = downloads
		} else if info, err := os.Stat(home); err == nil && info.IsDir() {
			dir = home
		}
	}
	if dir == "" {
		dir = os.TempDir()
	}
	candidate := filepath.Join(dir, name)
	if info, err := os.Stat(candidate); err == nil && info.IsDir() {
		candidate += ".file"
	}
	return filepath.Clean(candidate)
}

func (a *App) pickTopicArtifact(topic string) {
	hub := a.channels.hub
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: t("共享给本话题的成员", "Share with members of this topic"), ButtonLabel: t("共享", "Share")})
		if err == nil && len(paths) > 0 {
			var f *os.File
			f, err = os.Open(paths[0])
			if err == nil {
				defer f.Close()
				var data []byte
				data, err = io.ReadAll(io.LimitReader(f, channelmcp.MaxFile+1))
				if err == nil && len(data) > channelmcp.MaxFile {
					err = fmt.Errorf("%s", t("文件超过 16 MiB", "File exceeds 16 MiB"))
				}
				if err == nil {
					err = hub.PublishFile(topic, filepath.Base(paths[0]), data)
				}
			}
		}
		if err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

func (a *App) saveTopicArtifact(topic string, f channels.Artifact) {
	if !a.artifactSaveBusy.CompareAndSwap(false, true) {
		return
	}
	store := a.channels.store
	defaultPath := defaultSavePath(f.Name)
	go func() {
		defer a.artifactSaveBusy.Store(false)
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:             t("另存为", "Save as"),
			DefaultPath:       defaultPath,
			ButtonLabel:       t("保存", "Save"),
			CreateDirectories: true,
		})
		if err == nil && dest != "" {
			var data []byte
			_, data, err = store.Artifact(topic, f.ID, f.Version)
			if err == nil {
				err = os.WriteFile(dest, data, 0o600)
			}
			if err == nil {
				a.post(func() { a.status = t("已保存到 ", "Saved to ") + dest })
				return
			}
		}
		if err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

func (a *App) openTopicArtifactExternal(topic string, f channels.Artifact) {
	store := a.channels.store
	go func() {
		_, data, err := store.Artifact(topic, f.ID, f.Version)
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		dir, err := os.MkdirTemp("", "codebay-artifact-*")
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		tmpPath := filepath.Join(dir, cleanArtifactFilename(f.Name))
		if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if err := mygo.Shell.OpenPath(tmpPath); err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

const maxArtifactPreviewBytes = 256 << 10

func isArtifactPatch(f channels.Artifact) bool {
	if f.Kind == "patch" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(f.Name))
	return ext == ".patch" || ext == ".diff"
}

func isArtifactImage(f channels.Artifact) bool {
	if strings.HasPrefix(strings.ToLower(f.Mime), "image/") {
		return true
	}
	_, ok := imageMime(f.Name)
	return ok
}

func isArtifactText(f channels.Artifact, data []byte) bool {
	if isArtifactPatch(f) {
		return true
	}
	mime := strings.ToLower(f.Mime)
	if strings.HasPrefix(mime, "text/") || strings.Contains(mime, "json") || strings.Contains(mime, "xml") || strings.Contains(mime, "javascript") || strings.Contains(mime, "yaml") {
		if !bytes.ContainsRune(data, 0) && utf8.Valid(data) {
			return true
		}
	}
	if len(data) == 0 {
		return true
	}
	return !bytes.ContainsRune(data, 0) && utf8.Valid(data)
}

func (a *App) openArtifactPreview(topicID string, f channels.Artifact) {
	if a.channels == nil {
		return
	}
	d := &a.channels.dock
	d.previewTopic = topicID
	d.previewArtifact = f
	d.previewText = ""
	d.previewTruncated = false
	d.previewImageSrc = nil
	d.previewImageRaw = nil
	d.previewImageW = 0
	d.previewImageH = 0
	d.previewBinary = false
	d.previewErr = ""
	d.previewOpen = true

	file, data, err := a.channels.store.Artifact(topicID, f.ID, f.Version)
	if err != nil {
		d.previewErr = err.Error()
		a.notifyChannelsUI()
		return
	}
	d.previewArtifact = file
	if isArtifactImage(file) {
		if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data)); cfgErr == nil {
			if src, srcErr := ui.DecodeImage(data); srcErr == nil {
				d.previewImageSrc = src
				d.previewImageRaw = data
				d.previewImageW = cfg.Width
				d.previewImageH = cfg.Height
				a.notifyChannelsUI()
				return
			}
		}
	}
	if isArtifactText(file, data) {
		if len(data) > maxArtifactPreviewBytes {
			cut := maxArtifactPreviewBytes
			for cut > 0 && !utf8.RuneStart(data[cut]) {
				cut--
			}
			d.previewText = string(data[:cut])
			d.previewTruncated = true
		} else {
			d.previewText = string(data)
		}
	} else {
		d.previewBinary = true
	}
	a.notifyChannelsUI()
}

func (a *App) closeArtifactPreview() {
	if a.channels == nil {
		return
	}
	d := &a.channels.dock
	d.previewOpen = false
	d.previewText = ""
	d.previewTruncated = false
	d.previewImageSrc = nil
	d.previewImageRaw = nil
	d.previewImageW = 0
	d.previewImageH = 0
	d.previewBinary = false
	d.previewErr = ""
	a.notifyChannelsUI()
}

func (a *App) channelArtifactPreviewModal() {
	if a.channels == nil || !a.channels.dock.previewOpen {
		return
	}
	c := ui.Current()
	p := a.palette
	d := &a.channels.dock
	f := d.previewArtifact
	topicID := d.previewTopic
	sz := c.Size().Peek()
	modalW := min(max(float32(360), sz.Width-96), float32(780))
	bodyH := min(max(float32(220), sz.Height-220), float32(520))

	open := ui.NewSignal(true)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Background(style.RGBA(15, 23, 42, 0.45)))
		panel.Label(t("共享文件预览弹窗", "Shared file preview dialog")).Style(
			style.Width(modalW),
			style.Padding(14),
			style.Radius(14),
			style.Background(p.Surface),
			style.BorderWidth(1),
			style.BorderColor(p.Edge),
			style.Shadow(style.BoxShadow{X: 0, Y: 18, Blur: 48, Spread: 0, Color: style.RGBA(0, 0, 0, 0.28)}),
			style.Overflow(style.Clip),
		)
		panel.Children(func() {
			pillText := t("文件", "File")
			pillTint := p.Brand
			if f.Kind == "patch" {
				pillText = t("补丁", "Patch")
				pillTint = p.Amber
			}
			ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				// Header bar.
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					a.workKindBadge(pillText, pillTint)
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Text(f.Name).Style(style.FontSize(13.5), style.FontWeight(600), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(f.Name)
						meta := fmt.Sprintf("E%d v%d · %s · %s", f.ID, f.Version, f.Author, formatArtifactSize(f.Size))
						if d.previewImageW > 0 && d.previewImageH > 0 {
							meta += fmt.Sprintf(" · %d × %d", d.previewImageW, d.previewImageH)
						}
						ui.Text(meta).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
					})
					if d.previewImageSrc != nil {
						a.workGhostAction("art-prev-copy-img", "copy", t("复制图片", "Copy image"), "", false, func() {
							a.copyPreviewImage(c, d.previewImageRaw)
						})
					} else if d.previewErr == "" && !d.previewBinary {
						a.workGhostAction("art-prev-copy-text", "copy", t("复制内容", "Copy"), "", false, func() {
							c.WriteClipboard(d.previewText)
							c.AddToast(ui.Toast{ID: "artifact-copy", Title: t("已复制内容", "Copied"), Type: "success"})
						})
					}
					if d.previewErr == "" {
						a.workGhostAction("art-prev-open", "folder-open", t("用系统打开", "Open externally"), "", false, func() {
							a.openTopicArtifactExternal(topicID, f)
						})
						a.workGhostAction("art-prev-save", "save", t("另存为", "Save as"), "", true, func() {
							a.saveTopicArtifact(topicID, f)
						})
					}
					a.iconButton("x", t("关闭", "Close"), func() { open.Set(false) })
				})
				ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))

				// Body content.
				switch {
				case d.previewErr != "":
					ui.Column().Style(style.Width(style.Fill), style.Padding(20), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Text(t("无法预览该文件", "Could not preview this file")).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Red))
						ui.Text(d.previewErr).Style(style.FontSize(12), style.TextColor(p.Muted))
					})
				case d.previewImageSrc != nil:
					drawW, drawH := imagePreviewSize(float32(d.previewImageW), float32(d.previewImageH), modalW, bodyH+120)
					ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Align(style.Center), style.Padding(8)).Children(func() {
						ui.Box().Style(style.Width(drawW), style.Height(drawH), style.Radius(8), style.BorderWidth(1), style.BorderColor(p.Hairline), style.Background(p.Raised), style.Overflow(style.Clip)).Children(func() {
							ui.Image(func() ui.ImageSource { return d.previewImageSrc }).Fit(ui.Contain).Label(t("预览图片", "Preview image")).Style(style.Width(style.Fill), style.Height(style.Fill))
						})
					})
				case d.previewBinary:
					ui.Column().Style(style.Width(style.Fill), style.Padding(18), style.Radius(10), style.Gap(8), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
						ui.Text(t("二进制文件，暂不支持直接预览。", "Binary file; inline preview is not available.")).Style(style.FontSize(13), style.FontWeight(600), style.TextColor(p.Ink))
						infoRow := func(k, v string) {
							if v == "" {
								return
							}
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Text(k).Style(style.Width(72), style.FontSize(11.5), style.TextColor(p.Muted), style.NoShrink(true))
								ui.Text(v).Style(style.Grow(1), style.MinWidth(0), style.Font(homeMonoFont), style.FontSize(11), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…")).Tooltip(v)
							})
						}
						infoRow(t("文件名", "Name"), f.Name)
						infoRow(t("MIME 类型", "MIME"), f.Mime)
						infoRow(t("文件大小", "Size"), formatArtifactSize(f.Size))
						infoRow("SHA-256", f.Digest)
						ui.Row().Style(style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
							ui.Button(t("用系统打开", "Open externally")).OnClick(func() { a.openTopicArtifactExternal(topicID, f) })
							ui.PrimaryButton(t("另存为", "Save as")).OnClick(func() { a.saveTopicArtifact(topicID, f) })
						})
					})
				default:
					if d.previewTruncated {
						ui.Row().Style(style.Width(style.Fill), style.Padding(6, 10), style.Radius(7), style.Background(hexaAlpha(p.Amber, 0.10)), style.Align(style.Center)).Children(func() {
							ui.Text(t("文件较大，仅展示前 256 KB 内容。可点击「另存为」或「用系统打开」查看完整文件。", "Large file; showing first 256 KB. Use Save as or Open externally for the full file.")).Style(style.FontSize(11.5), style.TextColor(p.Amber))
						})
					}
					patch := isArtifactPatch(f)
					lines := strings.Split(d.previewText, "\n")
					if d.previewText == "" {
						lines = []string{t("（空文件）", "(empty file)")}
					}
					ui.ScrollView().Key(fmt.Sprintf("art-prev-scroll:%d:%d", f.Message, f.Version)).Style(style.Width(style.Fill), style.Height(bodyH), style.Padding(10, 12), style.Radius(9), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge), style.Gap(1)).Children(func() {
						for _, ln := range lines {
							fg := p.Ink
							var bg style.Color
							hasBg := false
							if patch {
								switch {
								case strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---") || strings.HasPrefix(ln, "diff ") || strings.HasPrefix(ln, "index "):
									fg = p.Muted
								case strings.HasPrefix(ln, "@@"):
									fg = p.Brand
									bg = hexaAlpha(p.Brand, 0.08)
									hasBg = true
								case strings.HasPrefix(ln, "+"):
									fg = p.Green
									bg = hexaAlpha(p.Green, 0.10)
									hasBg = true
								case strings.HasPrefix(ln, "-"):
									fg = p.Red
									bg = hexaAlpha(p.Red, 0.10)
									hasBg = true
								}
							}
							row := ui.Row().Style(style.Width(style.Fill), style.Padding(0, 4), style.Radius(3))
							if hasBg {
								row.Style(style.Background(bg))
							}
							row.Children(func() {
								ui.Text(ln).Style(style.Font(homeMonoFont), style.FontSize(11.5), style.TextColor(fg), style.Width(style.Fill))
							})
						}
					})
				}
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if !shown {
			a.closeArtifactPreview()
		}
	})
}

func (a *App) channelWorkspaceTaskRelations(top channels.Topic, w channels.Workspace) {
	rels := w.TaskRelations()
	if len(rels) == 0 {
		ui.Text(t("暂无任务。向成员发送消息后，可在这里查看进度和结果。", "No tasks yet. Send a message to see progress and results here.")).Style(style.Width(style.Fill), style.FontSize(actionFont), style.TextColor(a.palette.Muted))
		return
	}
	// Keep work that needs attention ahead of answered requests.
	priority := func(status string) int {
		switch status {
		case "待决", "阻塞", "失败":
			return 0
		case "进行中", "执行中", "等待响应":
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(rels, func(i, j int) bool { return priority(rels[i].Status) < priority(rels[j].Status) })
	st := &a.channels.dock
	p := a.palette
	const initialRelLimit = 4
	limit := len(rels)
	if !st.workRelationsAll && limit > initialRelLimit {
		limit = initialRelLimit
	}
	ui.Column().Key("work-task-relations").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("当前任务", "Current tasks")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink))
			ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Radius(9), style.Align(style.Center), style.Background(p.Chip)).Children(func() {
				ui.Text(fmt.Sprint(len(rels))).Style(style.FontSize(badgeFont), style.FontWeight(600), style.TextColor(p.Muted))
			})
			ui.Box().Style(style.Grow(1))
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			for i := 0; i < limit; i++ {
				rel := rels[i]
				tint := taskRelationStatusColor(rel.Status, p)
				a.workCardSurface(ui.Column().Key(fmt.Sprintf("task-rel:%d:%d", rel.RootID, i)).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6)), 9).Children(func() {
					taskText := cleanChannelPreviewText(rel.Task)
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workRefJumpTag(fmt.Sprintf("rel-root:%d:%d", rel.RootID, i), top.ID, rel.RootID)
						ui.Text(taskText).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(taskText)
						a.workKindBadge(workLabel(rel.Status), tint)
					})
					var chain []string
					if len(rel.Assignees) > 0 {
						chain = append(chain, fmt.Sprintf(t("负责人 %s", "Owner %s"), strings.Join(rel.Assignees, "、")))
					}
					if len(rel.Verifiers) > 0 {
						verText := strings.Join(rel.Verifiers, "、")
						if rel.Verdict != "" {
							verText += " (" + rel.Verdict + ")"
						}
						chain = append(chain, fmt.Sprintf(t("验证 %s", "Verified %s"), verText))
					}
					open := st.workDetailRoot == rel.RootID
					ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {
						label := strings.Join(chain, " → ")
						ui.Text(label).Style(style.Grow(1), style.MinWidth(0), style.FontSize(metaFont), style.TextColor(p.Muted), style.MaxLines(2)).Tooltip(label)
						more := t("任务详情", "Task details")
						if open {
							more = t("收起详情", "Hide details")
						}
						a.workGhostAction(fmt.Sprintf("task-details:%d", rel.RootID), "", more, "", false, func() {
							if open {
								st.workDetailRoot = 0
							} else {
								st.workDetailRoot = rel.RootID
							}
						})
					})
					if rel.Result != "" {
						resultText := cleanChannelPreviewText(rel.Result)
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
							ui.Text(t("结果：", "Result: ")+resultText).Style(style.FontSize(metaFont), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.MaxLines(2), style.Ellipsis("…")).Tooltip(resultText)
							if rel.LatestID > 0 && rel.LatestID != rel.RootID {
								a.workRefJumpTag(fmt.Sprintf("rel-last:%d:%d", rel.LatestID, i), top.ID, rel.LatestID)
							}
						})
					}
					if open {
						a.channelTaskDetails(top, w, rel)
					}
				})
			}
		})
		if len(rels) > initialRelLimit {
			moreLabel := fmt.Sprintf(t("展开剩余 %d 个任务", "Show %d more tasks"), len(rels)-initialRelLimit)
			if st.workRelationsAll {
				moreLabel = t("收起任务", "Show fewer tasks")
			}
			moreBtn := ui.ButtonBase().Key("work-rels-more").Style(style.Width(style.Fill), style.Height(30), style.Radius(9), style.Align(style.Center), style.Justify(style.Center), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Label(moreLabel)
			moreBtn.Style(style.Hover(style.Background(p.Hover)))
			moreBtn.Children(func() {
				ui.Text(moreLabel).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Muted))
			})
			moreBtn.OnClick(func() {
				st.workRelationsAll = !st.workRelationsAll
			})
		}
	})
}

// Expand only the selected task, keeping the overview independent of history size.
func (a *App) channelTaskDetails(top channels.Topic, w channels.Workspace, rel channels.TaskRelation) {
	p := a.palette
	st := &a.channels.dock
	files := map[int64]channels.Artifact{}
	for _, file := range st.artifacts {
		files[file.Message] = file
	}
	type taskStep struct {
		turn      channels.WorkTurn
		line      string
		badge     string
		badgeTint style.Color
		file      channels.Artifact
		hasFile   bool
	}
	var steps []taskStep
	for _, turn := range w.Turns {
		if turn.Root != rel.RootID {
			continue
		}
		line := cleanChannelPreviewText(turn.Summary)
		badge := ""
		badgeTint := p.Muted
		switch turn.Status {
		case channels.MessageStreaming:
			line = t("执行中", "Running")
			badge = t("执行中", "Running")
			badgeTint = p.Brand
		case channels.MessageError:
			line = t("执行失败", "Failed")
			badge = t("失败", "Failed")
			badgeTint = p.Red
		case channels.MessageCancelled:
			line = t("已取消", "Cancelled")
			badge = t("已取消", "Cancelled")
			badgeTint = p.Amber
		default:
			switch {
			case turn.Action == "verify_report" && turn.Verdict == "pass":
				badge = t("验收通过", "Verified pass")
				badgeTint = p.Green
			case turn.Action == "verify_report" && turn.Verdict == "fail":
				badge = t("验收未通过", "Verification failed")
				badgeTint = p.Red
			case turn.Action == "verify_report" && turn.Verdict == "blocked":
				badge = t("验收阻塞", "Verification blocked")
				badgeTint = p.Amber
			case turn.Action == "verify_request":
				badge = t("等待验收", "Pending verify")
				badgeTint = p.Amber
			case turn.Action == "member_assign" || turn.Action == "member_ask":
				badge = t("派发", "Dispatch")
				badgeTint = p.Brand
			case turn.Action == "task_complete" || turn.Stop == "完成":
				badge = t("已完成", "Completed")
				badgeTint = p.Green
			case turn.Action == "task_block" || turn.Stop == "阻塞":
				badge = t("阻塞", "Blocked")
				badgeTint = p.Amber
			case turn.Action == "task_request_decision" || turn.Stop == "待决":
				badge = t("待决", "Decision")
				badgeTint = p.Amber
			}
		}
		file, hasFile := files[turn.ID]
		if hasFile {
			line = fmt.Sprintf("%s · v%d", file.Name, file.Version)
			if badge == "" {
				badge = t("交付物", "Artifact")
				badgeTint = p.Brand
			}
		}
		if line == "" {
			continue
		}
		steps = append(steps, taskStep{
			turn:      turn,
			line:      line,
			badge:     badge,
			badgeTint: badgeTint,
			file:      file,
			hasFile:   hasFile,
		})
	}
	if len(steps) == 0 {
		return
	}
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Hairline))
	for i, step := range steps {
		branch := "├─"
		if i == len(steps)-1 {
			branch = "└─"
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
			ui.Text(branch).Style(style.Font(homeMonoFont), style.FontSize(10), style.TextColor(p.Faint), style.NoShrink(true))
			a.workRefJumpTag(fmt.Sprintf("task-step:%d", step.turn.ID), top.ID, step.turn.ID)
			label := step.turn.Author + " · " + step.line
			ui.Text(label).Style(style.Grow(1), style.MinWidth(0), style.FontSize(metaFont), style.TextColor(p.Ink), style.MaxLines(3)).Tooltip(label)
			if step.badge != "" {
				a.workKindBadge(step.badge, step.badgeTint)
			}
			if step.hasFile {
				a.workGhostAction(fmt.Sprintf("task-file-prev:%d", step.turn.ID), "expand", t("预览", "Preview"), step.file.Name, true, func() { a.openArtifactPreview(top.ID, step.file) })
				a.workGhostAction(fmt.Sprintf("task-file:%d", step.turn.ID), "folder", t("另存为", "Save as"), step.file.Name, false, func() { a.saveTopicArtifact(top.ID, step.file) })
			}
		})
	}
}

func (a *App) channelWorkspaceContextPanel(top channels.Topic, w channels.Workspace) {
	ch, ok := a.activeChannel()
	if !ok || len(ch.Members) == 0 {
		return
	}
	p := a.palette
	var syncMap map[string]channels.TopicMemberSync
	var latestMsgID int64
	if a.channels != nil {
		syncMap = a.channels.memberSync[top.ID]
		latestMsgID = a.channels.topicPubLatest[top.ID]
	}
	ui.Column().Key("work-context-mgmt").Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(t("上下文管理", "Context management")).Style(style.FontSize(sectionTitleFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1))
			if latestMsgID > 0 {
				a.workRefTag(fmt.Sprintf(t("最新 #%d", "Latest #%d"), latestMsgID))
			}
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(12), style.Gap(6), style.Background(p.Raised), style.BorderWidth(1), style.BorderColor(p.CardEdge)).Children(func() {
			for _, m := range ch.Members {
				if !m.Enabled {
					continue
				}
				mem := m
				snap := a.channelSessionSnapshot(ch.ID, top.ID, mem.ID)
				sy, hasSync := syncMap[mem.ID]
				a.workCardSurface(ui.Column().Key("ctx-mem:"+mem.ID).Style(style.Width(style.Fill), style.Padding(10, 11), style.Gap(6)), 9).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						a.workAuthorAvatar(mem.ID, mem.Label())
						ui.Text(mem.Label()).Style(style.FontSize(listItemFont), style.FontWeight(600), style.TextColor(p.Ink), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
						switch {
						case !ch.Collaboration.SharedChatEnabled():
							a.workKindBadge(t("未共享", "Not shared"), p.Muted)
						case !hasSync || (sy.LastSeenMsgID == 0 && sy.UnreadCount == 0):
							a.workKindBadge(t("尚未同步", "Not synced"), p.Muted)
						case sy.UnreadCount > 0:
							a.workKindBadge(fmt.Sprintf(t("未读 %d", "%d unread"), sy.UnreadCount), p.Amber)
						default:
							a.workKindBadge(t("已同步", "Synced"), p.Green)
						}
					})
					var usageText string
					var pct float64
					usageTint := p.Brand
					switch {
					case snap.UsageUsed > 0 && snap.UsageSize > 0:
						pct = float64(snap.UsageUsed) / float64(snap.UsageSize)
						if pct > 1 {
							pct = 1
						}
						usageText = fmt.Sprintf("%s / %s (%.0f%%)", formatTokenCount(snap.UsageUsed), formatTokenCount(snap.UsageSize), pct*100)
						if pct >= 0.90 {
							usageTint = p.Red
						} else if pct >= 0.75 {
							usageTint = p.Amber
						}
					case snap.UsageUsed > 0:
						usageText = fmt.Sprintf("%s tokens", formatTokenCount(snap.UsageUsed))
					case w.MemberTokens[mem.ID] > 0:
						usageText = fmt.Sprintf(t("累计 +%s tokens", "+%s tokens"), formatTokenCount(w.MemberTokens[mem.ID]))
					default:
						usageText = t("未上报", "Unreported")
					}
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						ui.Text(t("上下文用量", "Context")).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.NoShrink(true))
						ui.Text(usageText).Style(style.FontSize(metaFont), style.FontWeight(500), style.TextColor(p.Ink), style.Grow(1), style.TextAlign(style.End), style.SingleLine(true), style.Ellipsis("…"))
					})
					if snap.UsageUsed > 0 && snap.UsageSize > 0 {
						ui.Box().Style(style.Width(style.Fill), style.Height(4), style.Radius(2), style.Background(p.Chip)).Children(func() {
							ui.Box().Style(style.Width(style.Percent(float32(pct*100))), style.Height(style.Fill), style.Radius(2), style.Background(usageTint))
						})
					}
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
						compText := fmt.Sprintf(t("估算压缩 %d 次", "~%d compactions"), snap.Compactions)
						if snap.Resets > 0 {
							compText += fmt.Sprintf(t(" · 重置 %d 次", " · %d resets"), snap.Resets)
						}
						ui.Text(compText).Style(style.FontSize(badgeFont), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
						if hasSync && sy.LastSeenMsgID > 0 {
							ui.Row().Style(style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
								ui.Text(t("同步至", "Synced")).Style(style.FontSize(badgeFont), style.TextColor(p.Muted))
								a.workRefJumpTag("ctx-sync:"+mem.ID, top.ID, sy.LastSeenMsgID)
							})
						}
					})
				})
			}
		})
	})
}
